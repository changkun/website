// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"cmp"
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed assets
var assetsFS embed.FS

// assetVersion changes the assets' addresses whenever they change, so a
// cached copy is never used with newer pages.
var assetVersion = func() string {
	h := sha256.New()
	for _, name := range []string{"news.css", "news.js", "theme.js"} {
		b, err := assetsFS.ReadFile("assets/" + name)
		if err != nil {
			panic(err)
		}
		h.Write(b)
	}
	return fmt.Sprintf("%x", h.Sum(nil))[:8]
}()

var funcs = template.FuncMap{
	"assetVersion": func() string { return assetVersion },
	"add":          func(a, b int) int { return a + b },
	"host": func(u string) string {
		p, err := url.Parse(u)
		if err != nil {
			return ""
		}
		return strings.TrimPrefix(p.Hostname(), "www.")
	},
	"clock":   clockLength,
	"length":  lengthOf,
	"score":   func(v float64) string { return strconv.Itoa(int(math.Round(v))) },
	"percent": func(v float64) string { return strconv.Itoa(int(math.Round(v*100))) + "%" },
	"num":     func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) },
	"ago":     ago,
	"plural": func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return strconv.Itoa(n) + " " + many
	},
	"basis": func(l label) string {
		switch l.From {
		case fromPage:
			return "the model, from the page’s text"
		case fromFeed:
			return "the model, from the title and what the feed says"
		}
		return "the words of your topics; the summary is the feed’s own text"
	},
	// args names what a template inside another gets.
	"args": func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	},
	"newTopic": func() *Topic { return &Topic{Weight: 0.8} },
	"kinds":    func() []string { return []string{mediaArticle, mediaVideo, mediaAudio, mediaPaper, mediaPictures} },
	"kindName": func(k string) string {
		return map[string]string{mediaArticle: "Read", mediaVideo: "Watch", mediaAudio: "Listen", mediaPaper: "Papers", mediaPictures: "Pictures"}[k]
	},
	"pace": func(days float64) string {
		switch {
		case days <= 0:
			return ""
		case days < 0.75:
			return fmt.Sprintf("about %d a day", int(math.Round(1/days)))
		case days < 5:
			return fmt.Sprintf("about %d a week", int(math.Round(7/days)))
		}
		return fmt.Sprintf("about one in %d days", int(math.Round(days)))
	},
}

// clockLength writes a length as players do: 24:40 or 1:27:06.
func clockLength(secs int) string {
	if secs >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", secs/3600, secs/60%60, secs%60)
	}
	return fmt.Sprintf("%d:%02d", secs/60, secs%60)
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	switch d := time.Since(t); {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 36*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()+0.5))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24+0.5))
	}
	return t.Format("Jan 2006")
}

// pages are parsed once: layout.html plus one page each.
var pages = func() map[string]*template.Template {
	layout := template.Must(template.New("layout.html").Funcs(funcs).ParseFS(templatesFS, "templates/layout.html"))
	names, _ := fs.Glob(templatesFS, "templates/*.html")
	out := map[string]*template.Template{}
	for _, n := range names {
		if n == "templates/layout.html" {
			continue
		}
		out[strings.TrimSuffix(strings.TrimPrefix(n, "templates/"), ".html")] = template.Must(template.Must(layout.Clone()).ParseFS(templatesFS, n))
	}
	return out
}()

// view is what every page template gets.
type view struct {
	Title  string
	Tab    string // which link of the header is current
	Doing  string // what the server does now
	Notice string // something that needs the owner
	Data   any
	Loc    *time.Location
	Marks  map[string]mark
	Lists  string // the newest lists; the page is stale when they change
	Public bool   // for someone who is not logged in
	Here   string // Public: the page's address, to come back to after the login
}

// Day writes a date, in the settings' time zone.
func (v view) Day(t time.Time) string      { return t.In(v.Loc).Format("Monday, 2 January 2006") }
func (v view) Clock(t time.Time) string    { return t.In(v.Loc).Format("15:04") }
func (v view) Short(t time.Time) string    { return t.In(v.Loc).Format("2 January") }
func (v view) Saved(id string) bool        { return !v.Marks[id].Saved.IsZero() }
func (v view) Voted(id string, n int) bool { return v.Marks[id].Vote == n }

// csp lets the pages load only their own files, the site's font, players of
// the three video sites, and audio and video files, which podcasts keep
// anywhere. What feeds say can then do nothing even if escaping failed.
var csp = strings.Join([]string{
	"default-src 'none'", "script-src 'self'", "style-src 'self' https://fonts.googleapis.com", "font-src https://fonts.gstatic.com",
	"img-src 'self' data:", "connect-src 'self'", "media-src https: http:", "frame-src " + strings.Join(embedHosts, " "),
	"form-action 'self'", "base-uri 'none'", "frame-ancestors 'none'",
}, "; ")

func (s *Service) routes() http.Handler {
	m := http.NewServeMux()
	assets, _ := fs.Sub(assetsFS, "assets")
	m.Handle("GET /news/assets/", http.StripPrefix("/news/assets/", http.FileServerFS(assets)))
	own := func(pattern string, h http.HandlerFunc) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case s.owner.Is(r):
				h(w, r)
			case r.Method == http.MethodGet:
				http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			default:
				http.Error(w, "forbidden", http.StatusForbidden)
			}
		})
	}
	// Anyone may read the lists. Whoever is not the owner gets another
	// handler, not the owner's with parts of it left out.
	both := func(pattern string, owner, public http.HandlerFunc) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if s.owner.Is(r) {
				owner(w, r)
			} else {
				public(w, r)
			}
		})
	}
	both("GET /news/{$}", s.latest(false), s.publicLatest(false))
	both("GET /news/week", s.latest(true), s.publicLatest(true))
	both("GET /news/e/{id}", s.showEdition, s.publicEdition)
	both("GET /news/past", s.past, s.publicPast)
	both("GET /news/thumb/{id}", s.thumb, s.publicThumb)
	both("GET /news/status", s.status, s.publicStatus)
	own("GET /news/e/{id}/left-out", s.leftOut)
	own("POST /news/e/{id}/again", s.again)
	own("GET /news/saved", s.savedItems)
	own("POST /news/mark/{id}", s.markItem)
	own("GET /news/sources", s.sources)
	own("POST /news/sources", s.addSource)
	own("GET /news/sources/find", s.findSources)
	own("POST /news/sources/{id}", s.editSource)
	own("GET /news/settings", s.settings)
	own("POST /news/settings", s.saveSettings)
	own("POST /news/settings/try", s.trySettings)
	own("POST /news/settings/votes", s.useVotes)
	own("GET /news/settings/file", s.settingsFile)
	own("POST /news/settings/file", s.saveFile)

	guarded := http.NewCrossOriginProtection().Handler(m)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Robots-Tag", "noindex")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", csp)
		guarded.ServeHTTP(w, r)
	})
}

func (s *Service) render(w http.ResponseWriter, status int, name string, v view) {
	s.mu.Lock()
	c := s.config()
	v.Doing, v.Loc, v.Lists = s.doing, c.location(), s.newest()
	switch {
	case v.Notice != "":
	case s.cfgErr != "" && !s.cfgOK:
		v.Notice = "config.yaml cannot be used, so nothing is read and no list is made until it is corrected: " + s.cfgErr
	case s.cfgErr != "":
		v.Notice = "config.yaml cannot be used, so the settings before it are: " + s.cfgErr
	case len(s.disk) > 0:
		v.Notice = "What is new cannot be kept: " + slices.Collect(maps.Values(s.disk))[0]
	case s.failed != "":
		v.Notice = "The model did not answer, so the words of your topics rate what it missed: " + cut(s.failed, 200)
	}
	v.Marks = make(map[string]mark, len(s.marks))
	for id, m := range s.marks {
		v.Marks[id] = *m
	}
	s.mu.Unlock()
	s.write(w, status, name, v)
}

// write answers with a page. No cache may keep it: at the same address the
// owner and others see different pages.
func (s *Service) write(w http.ResponseWriter, status int, name string, v view) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	if err := pages[name].ExecuteTemplate(w, "layout.html", v); err != nil {
		s.log.Printf("news: render %s: %v", name, err)
	}
}

func (s *Service) message(w http.ResponseWriter, status int, title, text string) {
	s.render(w, status, "message", view{Title: title, Data: text})
}

// current returns the settings in use.
func (s *Service) current() *Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config()
}

// editionPage is an edition with its neighbours.
type editionPage struct {
	*edition
	Prev, Next string
	Newest     bool
	Stale      bool // the settings changed since it was made
	Kinds      map[string]int
	Sections   []section
	Brief      []point // the edition's, with the places that items have in Sections
}

func (s *Service) latest(weekly bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ids := s.editions(weekly)
		if len(ids) == 0 {
			s.render(w, http.StatusOK, "message", noListYet(weekly))
			return
		}
		s.writeEdition(w, ids[0])
	}
}

func noListYet(weekly bool) view {
	v := view{Title: "Today", Tab: "today", Data: "The first list is not made yet. It takes a few minutes: the sources are read, then the items are rated."}
	if weekly {
		v.Title, v.Tab = "This week", "week"
	}
	return v
}

func (s *Service) showEdition(w http.ResponseWriter, r *http.Request) {
	s.writeEdition(w, r.PathValue("id"))
}

func (s *Service) writeEdition(w http.ResponseWriter, id string) {
	e := s.edition(id)
	if e == nil {
		s.message(w, http.StatusNotFound, "Not found", "There is no list of this date.")
		return
	}
	p, v := s.pageOf(e)
	p.Stale = p.Newest && e.Config != hash(string(s.current().encode()))
	s.render(w, http.StatusOK, "edition", v)
}

// pageOf returns the page of an edition and the view that has it.
func (s *Service) pageOf(e *edition) (*editionPage, view) {
	p := &editionPage{edition: e, Kinds: map[string]int{}}
	p.Sections, p.Brief = s.current().sections(e.Items, e.Brief)
	ids := s.editions(e.Weekly)
	i := slices.Index(ids, e.ID)
	if i > 0 {
		p.Next = ids[i-1]
	}
	if i >= 0 && i+1 < len(ids) {
		p.Prev = ids[i+1]
	}
	p.Newest = i == 0
	for _, x := range e.Items {
		p.Kinds[x.Item.Media.Kind]++
	}
	v := view{Title: "Today", Tab: "today", Data: p}
	if e.Weekly {
		v.Title, v.Tab = "Week "+strings.TrimLeft(e.ID[6:], "0"), "week"
	} else if !p.Newest {
		v.Title = e.ID
	}
	return p, v
}

func (s *Service) leftOut(w http.ResponseWriter, r *http.Request) {
	e := s.edition(r.PathValue("id"))
	if e == nil {
		s.message(w, http.StatusNotFound, "Not found", "There is no list of this date.")
		return
	}
	v := view{Title: "Left out", Tab: "today", Data: e}
	if e.Weekly {
		v.Tab = "week"
	}
	s.render(w, http.StatusOK, "leftout", v)
}

// again makes the newest daily or weekly edition once more, with what the
// settings and the sources are now.
func (s *Service) again(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	e := s.edition(id)
	if e == nil || s.editions(e.Weekly)[0] != id {
		s.message(w, http.StatusConflict, "Not made again", "Only the newest list can be made again.")
		return
	}
	s.mu.Lock()
	s.asked[id] = true
	if s.doing == "" {
		s.doing = "Starting"
	}
	s.mu.Unlock()
	s.wake()
	http.Redirect(w, r, "/news/e/"+id, http.StatusSeeOther)
}

func (s *Service) past(w http.ResponseWriter, r *http.Request) {
	s.render(w, http.StatusOK, "past", s.pastView())
}

func (s *Service) pastView() view {
	return view{Title: "Past lists", Tab: "past", Data: map[string][]string{"Days": s.editions(false), "Weeks": s.editions(true)}}
}

func (s *Service) status(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	doing, lists := s.doing, s.newest()
	s.mu.Unlock()
	writeStatus(w, doing, lists)
}

// newest names the newest daily and weekly list, and when their files were
// written.
func (s *Service) newest() string {
	var out []string
	for _, weekly := range []bool{false, true} {
		if ids := s.editions(weekly); len(ids) > 0 {
			if fi, err := os.Stat(s.path("editions/" + ids[0] + ".json")); err == nil {
				out = append(out, fmt.Sprintf("%s@%d", ids[0], fi.ModTime().UnixMilli()))
			}
		}
	}
	return strings.Join(out, " ")
}

func (s *Service) savedItems(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	var list []mark
	for _, m := range s.marks {
		if !m.Saved.IsZero() {
			list = append(list, *m)
		}
	}
	s.mu.Unlock()
	slices.SortFunc(list, func(a, b mark) int { return b.Saved.Compare(a.Saved) })
	c := s.current()
	var out []*scored
	for _, m := range list {
		x := &scored{Item: m.Item, Source: sourceName(c, &m.Item)}
		if l := m.Item.Label; l != nil {
			x.Label = *l
			if t := c.topic(l.Topic); t != nil {
				x.Topic = t.Name
			}
		}
		for _, see := range m.Item.Seen {
			if src := c.source(see.Source); src != nil && see.Discuss != "" {
				x.Also = append(x.Also, outlet{src.Name, see.Discuss, see.Points})
			}
		}
		out = append(out, x)
	}
	s.render(w, http.StatusOK, "saved", view{Title: "Saved", Tab: "saved", Data: out})
}

// markItem saves an item or takes a vote on it. Votes change nothing by
// themselves; the Settings page suggests what they add up to.
func (s *Service) markItem(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var it *item
	if e := s.edition(r.FormValue("e")); e != nil {
		for _, x := range slices.Concat(e.Items, e.Dropped) {
			if x.Item.ID == id {
				cp := x.Item
				cp.Label = &x.Label
				it = &cp
			}
		}
	}
	s.mu.Lock()
	m := s.marks[id]
	if m == nil {
		if it == nil && s.items[id] != nil {
			cp := *s.items[id]
			it = &cp
		}
		if it == nil {
			s.mu.Unlock()
			s.message(w, http.StatusNotFound, "Not found", "This item is no longer kept.")
			return
		}
		m = &mark{Item: *it}
		s.marks[id] = m
	}
	switch r.FormValue("do") {
	case "save":
		m.Saved = s.now()
	case "unsave":
		m.Saved = time.Time{}
	case "more", "less":
		n := map[string]int{"more": 1, "less": -1}[r.FormValue("do")]
		if m.Vote == n && !m.Used { // a second click takes it back
			n = 0
		}
		m.Vote, m.Voted, m.Used = n, s.now(), false
	}
	if m.Saved.IsZero() && m.Vote == 0 {
		delete(s.marks, id)
	}
	s.save("marks.json", s.marks)
	s.mu.Unlock()
	if r.Header.Get("Sec-Fetch-Mode") != "navigate" && r.Header.Get("X-Script") != "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	back := r.FormValue("back")
	if !strings.HasPrefix(back, Prefix) || strings.ContainsAny(back, "\\\r\n") {
		back = Prefix
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// sourceRow is a source on the Sources page.
type sourceRow struct {
	*Source
	State  sourceState
	Placed int // how many of its items the daily lists of 30 days had
	Half   float64
}

func (s *Service) sources(w http.ResponseWriter, r *http.Request) {
	placed := map[string]int{}
	ids := s.editions(false)
	for _, id := range ids[:min(30, len(ids))] {
		if e := s.edition(id); e != nil {
			for _, x := range e.Items {
				for _, see := range x.Item.Seen {
					placed[see.Source]++
				}
			}
		}
	}
	c := s.current()
	_, states := s.pool()
	var rows []sourceRow
	for _, src := range c.Sources {
		row := sourceRow{Source: src, Placed: placed[src.ID], Half: halfLife(src, states[src.ID])}
		if st := states[src.ID]; st != nil {
			row.State = *st
		}
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a, b sourceRow) int {
		return cmp.Or(cmp.Compare(btoi(a.Off), btoi(b.Off)), cmp.Compare(btoi(b.State.Err != ""), btoi(a.State.Err != "")), strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)))
	})
	s.render(w, http.StatusOK, "sources", view{Title: "Sources", Tab: "sources", Data: map[string]any{"Rows": rows, "Hub": s.web.hub != "", "Lists": min(30, len(ids))}})
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// maxFind is how many sources can be looked up at once.
const maxFind = 20

func (s *Service) findSources(w http.ResponseWriter, r *http.Request) {
	var in []string
	for l := range strings.Lines(r.FormValue("q")) {
		if l = strings.TrimSpace(l); l != "" && len(l) < 2000 && !slices.Contains(in, l) && len(in) < maxFind {
			in = append(in, l)
		}
	}
	if len(in) == 0 {
		http.Redirect(w, r, "/news/sources", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), findAllTimeout)
	defer cancel()
	out := make([]*found, len(in))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 5)
	for i, q := range in {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			out[i] = s.web.find(ctx, q)
		})
	}
	wg.Wait()
	have := map[string]bool{}
	for _, src := range s.current().Sources {
		have[src.ID] = true
	}
	s.render(w, http.StatusOK, "found", view{Title: "Add a source", Tab: "sources", Data: map[string]any{"Found": out, "Have": have, "Q": strings.Join(in, "\n"), "Hub": s.web.hub != ""}})
}

func (s *Service) addSource(w http.ResponseWriter, r *http.Request) {
	src := &Source{Name: cut(strings.TrimSpace(r.FormValue("name")), 80), URL: r.FormValue("url"), Kind: r.FormValue("kind"), Site: absolute(nil, r.FormValue("site")), Trust: number(r.FormValue("trust"), defaultTrust), Private: r.FormValue("private") != "", Discover: r.FormValue("discover") != ""}
	if readers[src.Kind] == nil || !strings.HasPrefix(src.URL, hubScheme+"/") && absolute(nil, src.URL) == "" {
		s.message(w, http.StatusBadRequest, "Not added", "This is not a source that can be read.")
		return
	}
	src.ID = sourceID(src)
	err := s.change(func(c *Config) error {
		if c.source(src.ID) != nil {
			return errors.New("it is in the list already")
		}
		c.Sources = append(c.Sources, src)
		return nil
	})
	if err != nil {
		s.message(w, http.StatusBadRequest, "Not added", err.Error())
		return
	}
	s.wake()
	if r.Header.Get("X-Script") != "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/news/sources#s-"+src.ID, http.StatusSeeOther)
}

// change applies f to a copy of the settings, and uses and writes the copy
// if it is valid.
func (s *Service) change(f func(*Config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.config(); s.cfgErr != "" {
		return errors.New("config.yaml was edited and cannot be used; correct it first: " + s.cfgErr)
	}
	c := s.cfg.clone()
	if err := f(c); err != nil {
		return err
	}
	return s.setConfig(c)
}

func number(v string, or float64) float64 {
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return or
	}
	return f
}

func whole(v string, or int) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return or
	}
	return n
}

func (s *Service) editSource(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	do := r.FormValue("do")
	if do == "read" {
		s.mu.Lock()
		if st := s.states[id]; st != nil {
			st.Next, st.ETag, st.Mod = time.Time{}, "", ""
		}
		s.mu.Unlock()
		s.wake()
		http.Redirect(w, r, "/news/sources#s-"+id, http.StatusSeeOther)
		return
	}
	err := s.change(func(c *Config) error {
		src := c.source(id)
		if src == nil {
			return errors.New("the source is no longer in the list")
		}
		if do == "remove" {
			c.Sources = slices.DeleteFunc(c.Sources, func(x *Source) bool { return x.ID == id })
			return nil
		}
		if v := strings.TrimSpace(r.FormValue("name")); v != "" {
			src.Name = cut(v, 80)
		}
		src.Trust = number(r.FormValue("trust"), src.Trust)
		if r.Form.Has("half_life") {
			src.HalfLife = whole(r.FormValue("half_life"), 0)
		}
		if r.Form.Has("edit") { // the box is not sent when it is empty
			src.Always = r.Form.Has("always")
			src.Private = r.Form.Has("private")
			src.Discover = r.Form.Has("discover")
		}
		switch do {
		case "off":
			src.Off = true
		case "on":
			src.Off = false
		}
		return nil
	})
	if err != nil {
		s.message(w, http.StatusBadRequest, "Not changed", err.Error())
		return
	}
	s.wake()
	if r.Header.Get("X-Script") != "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/news/sources#s-"+id, http.StatusSeeOther)
}
