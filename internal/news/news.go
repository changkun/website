// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

// Package news serves the owner's own news at /news/: a finite list a day
// and one a week, each with a summary, from sources the owner chose. Anyone
// may read the lists, without the items of sources that the owner made
// private; everything else is the owner's.
//
// It is there to read without a platform deciding what is seen. Sources are
// read by date or by author, never by a site's own ranking. The score is
// made of the owner's settings and of what an item is, not of what the owner
// clicked, and every item left out is listed with the reason.
//
// Everything is a file under the data folder's news/: config.yaml, which may
// be edited by hand, the pool of recent items, and the editions.
package news

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"changkun.de/x/website/internal/owner"
)

// Prefix is where the pages are served.
const Prefix = "/news/"

// Service gathers the items, makes the editions, and serves the pages.
type Service struct {
	dir   string
	owner *owner.Owner
	log   *log.Logger
	web   *fetcher
	model *model // nil without LLM_API_KEY: the topics' words decide
	now   func() time.Time
	kick  chan struct{} // wakes the loop

	work sync.Mutex // held while sources are read or an edition is made

	mu     sync.Mutex // guards the fields below
	cfg    *Config
	cfgAt  time.Time // config.yaml's modification time
	cfgErr string    // why an edited config.yaml is not used
	cfgOK  bool      // cfg are the owner's settings, not what stands in for them
	items  map[string]*item
	states map[string]*sourceState
	marks  map[string]*mark
	asked  map[string]bool   // editions to make again
	doing  string            // what the loop does now, for the pages
	failed string            // the last failure of the model, "" since it answered
	fails  int               // how often it failed in a row
	hold   time.Time         // when to ask it again
	tries  map[string]int    // how often it was asked about an item without a label for it
	remade map[string]bool   // editions made again because the model was away
	noPic  map[string]bool   // items whose picture cannot be shown
	disk   map[string]string // files that could not be written, and why
	stuck  time.Time         // until when no edition is made, as the last one could not be written

	shownMu sync.Mutex // guards the two below
	shown   map[string]shown
	shownBy *Config // the settings that shown was made with

	pictures chan struct{} // a place for each picture being fetched
	decode   sync.Mutex    // held while a picture is decoded, which takes memory
}

// New configures the service from the environment and reads what it kept. It
// returns nil if nobody could log in to read it.
//
//	LIBRARY_DIR      its files are in news/ there, default /data
//	RSSHUB_URL       the owner's RSSHub, which reads sites without feeds
//	LLM_API_KEY ...  the models that rate and sum up, as the blog's editor
func New(l *log.Logger, o *owner.Owner) (*Service, error) {
	if os.Getenv("AUTH_ALLOWED_PRINCIPALS") == "" && !o.Dev {
		return nil, nil
	}
	dir := filepath.Join(cmp.Or(os.Getenv("LIBRARY_DIR"), "/data"), "news")
	hub := os.Getenv("RSSHUB_URL")
	if u, err := url.Parse(hub); hub != "" && (err != nil || u.Host == "") {
		return nil, fmt.Errorf("RSSHUB_URL: %q is not an address", hub)
	}
	s := &Service{dir: dir, owner: o, log: l, web: newFetcher(hub, false), model: newModel(l), now: time.Now}
	if err := s.load(); err != nil {
		// The rest of the site serves without the news.
		l.Printf("news: off: %v", err)
		return nil, nil
	}
	if s.model == nil {
		l.Println("news: LLM_API_KEY is unset, items are rated by the topics' words")
	}
	if hub == "" {
		l.Println("news: RSSHUB_URL is unset, sites without a feed are watched for links")
	}
	return s, nil
}

func (s *Service) load() error {
	s.kick, s.pictures = make(chan struct{}, 1), make(chan struct{}, 4)
	s.disk = map[string]string{}
	s.items, s.states, s.marks = map[string]*item{}, map[string]*sourceState{}, map[string]*mark{}
	s.asked, s.noPic, s.tries, s.remade = map[string]bool{}, map[string]bool{}, map[string]int{}, map[string]bool{}
	for _, d := range []string{"editions", "thumbs"} {
		if err := os.MkdirAll(s.path(d), 0o700); err != nil {
			return err
		}
	}
	if err := errors.Join(readJSON(s.path("items.json"), &s.items), readJSON(s.path("sources.json"), &s.states), readJSON(s.path("marks.json"), &s.marks)); err != nil {
		return err
	}
	if _, err := os.Stat(s.path("config.yaml")); errors.Is(err, fs.ErrNotExist) {
		return s.setConfig(defaultConfig())
	}
	// Until the file is read, there are no sources and topics to go by.
	s.cfg = defaultConfig()
	s.cfg.Topics, s.cfg.Sources = nil, nil
	s.config()
	if s.cfgErr != "" {
		s.log.Printf("news: config.yaml is not used: %s", s.cfgErr)
	}
	return nil
}

// Run reads the sources and makes the editions until ctx is done.
func (s *Service) Run(ctx context.Context) {
	if s == nil {
		return
	}
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			s.step(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-s.kick:
			}
		}
	}()
}

func (s *Service) wake() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// step does what is due.
func (s *Service) step(ctx context.Context) {
	s.work.Lock()
	defer s.work.Unlock()
	defer s.say("")
	defer func() {
		if p := recover(); p != nil {
			s.log.Printf("news: panic: %v\n%s", p, debug.Stack())
		}
	}()
	s.mu.Lock()
	c, ok := s.config(), s.cfgOK
	s.mu.Unlock()
	if !ok {
		return
	}
	now := s.now()
	due := s.dueEditions(c, now)
	c = s.refresh(ctx, c, len(due) > 0)
	for _, d := range due {
		if ctx.Err() != nil {
			return
		}
		s.build(ctx, c, d)
	}
}

func (s *Service) say(doing string) {
	s.mu.Lock()
	s.doing = doing
	s.mu.Unlock()
}

// refreshEvery is how often a source is read. An answer that did not change
// costs the source almost nothing.
const refreshEvery = time.Hour

// quiet is how long after its newest post a source is read only every
// quietEvery, besides when a list is made.
const (
	quiet      = 60 * 24 * time.Hour
	quietEvery = 12 * time.Hour
)

// refresh reads the sources that are due and rates what is new. all also
// reads those that are due soon, so an edition has the latest. It returns
// the settings, which change when a new source is worked out.
func (s *Service) refresh(ctx context.Context, c *Config, all bool) *Config {
	now := s.now()
	var due []*Source
	s.mu.Lock()
	for _, src := range c.Sources {
		st := s.states[src.ID]
		if src.Off {
			continue
		}
		if st == nil || !now.Before(st.Next) || all && st.Err == "" && now.Sub(st.OK) > 15*time.Minute {
			cp := *src // working it out changes it, while pages read the settings
			due = append(due, &cp)
		}
	}
	s.mu.Unlock()
	if len(due) > 0 {
		s.say(fmt.Sprintf("Reading %d sources", len(due)))
		s.fetch(ctx, due)
		s.mu.Lock()
		s.prune(now)
		s.save("items.json", s.items)
		s.save("sources.json", s.states)
		c = s.config()
		s.mu.Unlock()
	}
	s.judge(ctx, c)
	return c
}

// pauseOf is how long to wait between two sources of a site. arXiv asks for
// three seconds, which is right for a site that says nothing too. YouTube's
// feeds are small files, and the owner may follow a hundred channels.
func pauseOf(site string) time.Duration {
	if site == "www.youtube.com" {
		return time.Second
	}
	return 3 * time.Second
}

// fetch reads sources at the same time, but those of one site one after
// another with a pause.
func (s *Service) fetch(ctx context.Context, due []*Source) {
	sites := map[string][]*Source{}
	for _, src := range due {
		site := siteOf(src.URL)
		sites[site] = append(sites[site], src)
	}
	slots := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for site, group := range sites {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			for i, src := range group {
				if i > 0 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(pauseOf(site)):
					}
				}
				s.fetchOne(ctx, src)
			}
		})
	}
	wg.Wait()
}

// siteOf names the site that answers for addr. RSSHub's routes begin with it.
func siteOf(addr string) string {
	if route, ok := strings.CutPrefix(addr, hubScheme+"/"); ok {
		site, _, _ := strings.Cut(route, "/")
		return hubScheme + site
	}
	if u, err := url.Parse(addr); err == nil && u.Host != "" {
		return u.Host
	}
	return addr
}

// fetchOne reads one source and records how that went.
func (s *Service) fetchOne(ctx context.Context, src *Source) {
	s.mu.Lock()
	st := sourceState{}
	if old := s.states[src.ID]; old != nil {
		st = *old
	}
	s.mu.Unlock()
	kind, l, p, err := s.read(ctx, src, &st)
	if ctx.Err() != nil {
		return
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		st.Err = err.Error()
		st.Fails++
		wait := min(refreshEvery<<min(st.Fails-1, 5), 24*time.Hour)
		var se *statusError
		if errors.As(err, &se) {
			if se.code >= 500 && !strings.HasPrefix(src.URL, hubScheme) { // the site has trouble, which passes
				wait = refreshEvery
			}
			wait = max(wait, se.wait)
		}
		st.Next = now.Add(wait)
		s.states[src.ID] = &st
		return
	}
	first := st.OK.IsZero()
	st.OK, st.Next, st.Err, st.Fails, st.ETag, st.Mod = now, now.Add(refreshEvery), "", 0, p.etag, p.mod
	if l != nil {
		es := l.entries
		slices.SortStableFunc(es, func(a, b entry) int { return b.Time.Compare(a.Time) })
		es = es[:min(len(es), 300)]
		st.Items, st.Listed = len(es), now
		st.Every, st.Last = pace(es, now)
		found := *src
		found.Kind = kind
		s.add(&found, es, first, now)
	}
	if !st.Last.IsZero() && now.Sub(st.Last) > quiet {
		st.Next = now.Add(quietEvery)
	}
	s.states[src.ID] = &st
}

// read gets a source's list. l is nil if nothing changed. A source written
// into config.yaml without a kind is worked out first.
func (s *Service) read(ctx context.Context, src *Source, st *sourceState) (kind string, l *listing, p *page, err error) {
	if src.Kind == "" {
		if err := s.settleSource(ctx, src); err != nil {
			return "", nil, nil, err
		}
	}
	p, err = s.web.get(ctx, src.URL, st.ETag, st.Mod)
	if err != nil {
		return src.Kind, nil, nil, err
	}
	if p.same {
		p.etag, p.mod = st.ETag, st.Mod
		return src.Kind, nil, p, nil
	}
	l, err = readers[src.Kind](p)
	return src.Kind, l, p, err
}

// settleSource finds out how to read a source that has only a url, and
// writes the answer to config.yaml. src is changed too.
func (s *Service) settleSource(ctx context.Context, src *Source) error {
	res := s.web.find(ctx, src.URL)
	if len(res.Options) == 0 {
		if len(res.Tried) > 0 {
			return errors.New(res.Tried[len(res.Tried)-1].Err)
		}
		return errors.New("no way to read this was found")
	}
	o := res.Options[0]
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.config().clone()
	if s.cfgErr != "" { // writing now would undo the owner's edit
		return errors.New("config.yaml cannot be used")
	}
	for i, x := range c.Sources {
		if x.URL == src.URL && x.Kind == "" {
			n := *x
			n.Kind, n.URL, n.Site, n.Name = o.Kind, o.URL, cmp.Or(x.Site, o.Site), cmp.Or(x.Name, o.Name)
			n.ID = sourceID(&n)
			if c.source(n.ID) != nil {
				return errors.New("it is the same as another source in the list")
			}
			c.Sources[i] = &n
			if err := s.setConfig(c); err != nil {
				return err
			}
			*src = n
			return nil
		}
	}
	return errors.New("the source is no longer in the list")
}

// pace is the median time between a source's posts, in days, and the time
// of its newest. Posts with a date and no time come many at once, so the mean
// is used for them; a feed of one date is taken to hold a day of them. A
// source that posted many at once and little since, as a conference does with
// its talks, posts rarely: what the newer half of its posts took up to now is
// the least it can be.
func pace(es []entry, now time.Time) (days float64, last time.Time) {
	var at []time.Time
	for _, e := range es {
		if !e.Time.IsZero() {
			at = append(at, e.Time)
		}
	}
	if len(at) == 0 {
		return 0, last
	}
	slices.SortFunc(at, func(a, b time.Time) int { return b.Compare(a) })
	n, oldest := len(at), at[len(at)-1]
	// What the newer half took, up to now.
	half := now.Sub(at[n/2]).Hours() / 24 / float64(n/2+1)
	at = at[:min(n, 40)]
	var gaps []float64
	for i := 1; i < len(at); i++ {
		gaps = append(gaps, at[i-1].Sub(at[i]).Hours()/24)
	}
	if len(gaps) == 0 {
		return 0, at[0]
	}
	slices.Sort(gaps)
	days = gaps[len(gaps)/2]
	if days == 0 {
		days = at[0].Sub(oldest).Hours() / 24 / float64(n-1)
	}
	if days == 0 {
		days = 1 / float64(n)
	}
	return max(days, half), at[0]
}

// Handler serves the pages. Without a service it says that there is none.
func Handler(s *Service) http.Handler {
	if s == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "the news is not configured", http.StatusServiceUnavailable)
		})
	}
	return s.routes()
}
