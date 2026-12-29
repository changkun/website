// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
)

// settingsPage is what the Settings page shows.
type settingsPage struct {
	*Config
	Version string // of the settings the form was filled from
	Days    []string
	Advice  []advice
	Model   bool
	Try     tryout
}

// advice is a change of a weight that the owner's votes suggest.
type advice struct {
	Kind, ID, Name string
	From, To       float64
	More, Less     int
}

// minVotes is how many more votes one way than the other it takes to
// suggest a change.
const minVotes = 3

// adviceOf adds up the votes that led to no change yet.
func adviceOf(c *Config, marks map[string]*mark) []advice {
	topics, sources := map[string]*advice{}, map[string]*advice{}
	count := func(m map[string]*advice, id string, vote int) {
		if m[id] == nil {
			m[id] = &advice{ID: id}
		}
		if vote > 0 {
			m[id].More++
		} else {
			m[id].Less++
		}
	}
	for _, m := range marks {
		if m.Vote == 0 || m.Used {
			continue
		}
		if l := m.Item.Label; l != nil && l.Topic != "" {
			count(topics, l.Topic, m.Vote)
		}
		if len(m.Item.Seen) > 0 {
			count(sources, m.Item.Seen[0].Source, m.Vote)
		}
	}
	var out []advice
	suggest := func(a *advice, kind, name string, now, by float64) {
		net := a.More - a.Less
		if net < minVotes && -net < minVotes {
			return
		}
		if net < 0 {
			by = -by
		}
		to := math.Round(10*min(1, max(0, now+by))) / 10
		if to != now {
			a.Kind, a.Name, a.From, a.To = kind, name, now, to
			out = append(out, *a)
		}
	}
	for _, t := range c.Topics {
		if a := topics[t.ID]; a != nil {
			suggest(a, "topic", t.Name, t.Weight, 0.2)
		}
	}
	for _, src := range c.Sources {
		if a := sources[src.ID]; a != nil {
			suggest(a, "source", src.Name, src.Trust, 0.1)
		}
	}
	return out
}

// useVotes applies a suggestion or drops it. Either way its votes are spent.
func (s *Service) useVotes(w http.ResponseWriter, r *http.Request) {
	kind, id := r.FormValue("kind"), r.FormValue("id")
	if r.FormValue("do") == "apply" {
		err := s.change(func(c *Config) error {
			to := number(r.FormValue("to"), -1)
			if t := c.topic(id); kind == "topic" && t != nil {
				t.Weight = to
				return nil
			}
			if src := c.source(id); kind == "source" && src != nil {
				src.Trust = to
				return nil
			}
			return errors.New("it is no longer in the settings")
		})
		if err != nil {
			s.message(w, http.StatusBadRequest, "Not changed", err.Error())
			return
		}
	}
	s.mu.Lock()
	for _, m := range s.marks {
		if kind == "topic" && m.Item.Label != nil && m.Item.Label.Topic == id || kind == "source" && len(m.Item.Seen) > 0 && m.Item.Seen[0].Source == id {
			m.Used = true
		}
	}
	s.save("marks.json", s.marks)
	s.mu.Unlock()
	http.Redirect(w, r, "/news/settings", http.StatusSeeOther)
}

var dayNames = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

func (s *Service) settings(w http.ResponseWriter, r *http.Request) {
	s.writeSettings(w, http.StatusOK, s.current(), "")
}

func (s *Service) writeSettings(w http.ResponseWriter, status int, c *Config, notice string) {
	s.mu.Lock()
	adv := adviceOf(s.cfg, s.marks)
	version := hash(string(s.cfg.encode()))
	s.mu.Unlock()
	s.render(w, status, "settings", view{Title: "Settings", Tab: "settings", Notice: notice, Data: settingsPage{
		Config: c, Version: version, Days: dayNames, Advice: adv, Model: s.model != nil, Try: s.tryout(c, false),
	}})
}

// readForm puts the Settings page's form into c. The sources are not on it.
func readForm(c *Config, f url.Values) {
	get := func(k string) string { return strings.TrimSpace(f.Get(k)) }
	c.Timezone, c.Language = get("timezone"), get("language")
	c.Weights = Weights{Relevance: number(get("w.relevance"), -1), Depth: number(get("w.depth"), -1), Trust: number(get("w.trust"), -1), Crowd: number(get("w.crowd"), -1)}
	c.Kinds = Kinds{number(get("k.article"), -1), number(get("k.video"), -1), number(get("k.audio"), -1), number(get("k.paper"), -1), number(get("k.pictures"), -1)}
	shape := func(e string) Edition {
		return Edition{Size: whole(get(e+".size"), 0), PerSource: whole(get(e+".per_source"), 0), Outside: whole(get(e+".outside"), -1), Media: whole(get(e+".media"), -1)}
	}
	c.Daily, c.Weekly = shape("daily"), shape("weekly")
	c.Daily.At, c.Weekly.Day = get("daily.at"), get("weekly.day")
	c.Block = nil
	for l := range strings.Lines(f.Get("block")) {
		if l = strings.TrimSpace(l); l != "" && !slices.Contains(c.Block, l) {
			c.Block = append(c.Block, l)
		}
	}
	at := func(k string, i int) string {
		if v := f[k]; i < len(v) {
			return strings.TrimSpace(v[i])
		}
		return ""
	}
	c.Topics = nil
	for i := range f["t.name"] {
		t := &Topic{ID: at("t.id", i), Name: at("t.name", i), About: strings.Join(strings.Fields(at("t.about", i)), " "), Weight: number(at("t.weight", i), 1)}
		if t.Name != "" { // an emptied name removes the topic
			c.Topics = append(c.Topics, t)
		}
	}
}

func (s *Service) saveSettings(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.message(w, http.StatusBadRequest, "Not saved", "The form could not be read.")
		return
	}
	draft := s.current().clone()
	readForm(draft, r.Form)
	err := s.change(func(c *Config) error {
		if r.FormValue("version") != hash(string(c.encode())) {
			return errors.New("the settings changed elsewhere since this page was opened; open it again")
		}
		readForm(c, r.Form)
		return nil
	})
	if err != nil {
		s.writeSettings(w, http.StatusBadRequest, draft, "Not saved: "+err.Error()+".")
		return
	}
	s.wake()
	http.Redirect(w, r, "/news/settings?saved", http.StatusSeeOther)
}

// tryout is the list that some settings would make now.
type tryout struct {
	Weekly bool
	Items  []tried
	Gone   []string // on the list with the settings in use, but not on this one
	Same   bool     // the settings in use make the same list
	Drafts []string // the new topics, matched by their words only
	Err    string
}

type tried struct {
	*scored
	Move string // where it is compared with the settings in use: "", "new", "+3" or "-2"
}

// tryout ranks the pool with draft, beside the settings in use.
func (s *Service) tryout(draft *Config, weekly bool) tryout {
	out := tryout{Weekly: weekly, Same: true}
	c, now := s.current(), s.now()
	daily, week := lastDue(c, now)
	j := job{id: dayID(daily), to: now}
	if weekly {
		j = job{id: weekID(week), weekly: true, to: now}
	}
	items, states := s.pool()
	r := s.ranking(c, j)
	before, _ := rank(r, items, states)
	r.cfg, r.shape = draft, draft.Daily
	if weekly {
		r.shape = draft.Weekly
	}
	if s.model != nil {
		for _, t := range draft.Topics {
			if old := c.topic(t.ID); t.ID == "" || old == nil || old.Name != t.Name || old.About != t.About {
				r.drafts = append(r.drafts, t)
				out.Drafts = append(out.Drafts, t.Name)
			}
		}
	}
	after, _ := rank(r, items, states)
	place := map[string]int{}
	for i, x := range before {
		place[x.Item.ID] = i + 1
	}
	kept := map[string]bool{}
	for i, x := range after {
		t := tried{scored: x}
		switch was := place[x.Item.ID]; {
		case was == 0:
			t.Move = "new"
		case was != i+1:
			t.Move = fmt.Sprintf("%+d", was-i-1)
		}
		out.Same = out.Same && t.Move == ""
		kept[x.Item.ID] = true
		out.Items = append(out.Items, t)
	}
	for _, x := range before {
		if !kept[x.Item.ID] {
			out.Gone = append(out.Gone, x.Item.Title)
			out.Same = false
		}
	}
	return out
}

// trySettings answers with the list the form's settings would make, and
// saves nothing.
func (s *Service) trySettings(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	draft := s.current().clone()
	readForm(draft, r.Form)
	var t tryout
	if err := draft.check(); err != nil {
		t.Err = err.Error()
	} else {
		t = s.tryout(draft, r.FormValue("try") == "weekly")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	if err := pages["settings"].ExecuteTemplate(w, "tryout", t); err != nil {
		s.log.Printf("news: render tryout: %v", err)
	}
}

// settingsFile shows config.yaml for editing.
func (s *Service) settingsFile(w http.ResponseWriter, r *http.Request) {
	raw, err := os.ReadFile(s.path("config.yaml"))
	if err != nil {
		s.message(w, http.StatusInternalServerError, "Not readable", err.Error())
		return
	}
	s.render(w, http.StatusOK, "file", view{Title: "config.yaml", Tab: "settings", Data: fileForm{string(raw), hash(string(raw))}})
}

// fileForm is the text being edited, and what the file was when it was
// opened, hashed.
type fileForm struct{ Text, Was string }

func (s *Service) saveFile(w http.ResponseWriter, r *http.Request) {
	raw := strings.ReplaceAll(r.FormValue("file"), "\r\n", "\n")
	was := r.FormValue("was")
	c, err := parseConfig([]byte(raw))
	if err == nil {
		s.mu.Lock()
		if disk, rerr := os.ReadFile(s.path("config.yaml")); rerr == nil && hash(string(disk)) != was {
			was = hash(string(disk))
			err = errors.New("the file changed after you opened this page, for example because a source was added. Save again to replace it with this text")
		} else {
			err = s.setConfig(c)
		}
		s.mu.Unlock()
	}
	if err != nil {
		s.render(w, http.StatusBadRequest, "file", view{Title: "config.yaml", Tab: "settings", Notice: "Not saved: " + err.Error(), Data: fileForm{raw, was}})
		return
	}
	s.wake()
	http.Redirect(w, r, "/news/settings/file?saved", http.StatusSeeOther)
}
