// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"latere.ai/x/pkg/atomicfile"
)

// keepFor is how long an item stays after it is found. Editions and saved
// items keep their own copies.
const keepFor = 35 * 24 * time.Hour

// item is one thing to read, watch or listen to, however many sources have
// it.
type item struct {
	ID    string     `json:"id"`
	Title string     `json:"title"`
	URL   string     `json:"url"`
	Text  string     `json:"text,omitempty"`
	Time  time.Time  `json:"time,omitzero"` // when it was published, if the source says
	Found time.Time  `json:"found"`
	Media media      `json:"media"`
	Seen  []sighting `json:"seen"`
	Label *label     `json:"label,omitempty"`

	Listed time.Time `json:"listed,omitzero"` // the last time a source had it
}

// sighting is a source that has the item.
type sighting struct {
	Source  string `json:"source"`
	Discuss string `json:"discuss,omitempty"`
	Points  int    `json:"points"`
}

// label is what the model, or failing it the topics' words, says about an
// item.
type label struct {
	Asked     string  `json:"asked"` // Config.asked when it was given
	Topic     string  `json:"topic"` // a topic's id, or "" if it belongs to none
	Relevance float64 `json:"relevance"`
	Depth     float64 `json:"depth"` // none if unknown
	Line      string  `json:"line"`  // the summary
	From      string  `json:"from"`  // what it is based on, see the from constants
}

const (
	fromWords = "words" // no model: the topics' words, and the text's first sentences
	fromFeed  = "feed"  // the model saw the title and what the feed says
	fromPage  = "page"  // the model read the page
)

// when is the time an item counts from.
func (it *item) when() time.Time {
	if it.Time.IsZero() {
		return it.Found
	}
	return it.Time
}

// sourceState is what is known about a source besides its settings.
type sourceState struct {
	OK    time.Time `json:"ok,omitzero"` // the last time it answered
	Next  time.Time `json:"next,omitzero"`
	Err   string    `json:"err,omitempty"`
	Fails int       `json:"fails,omitempty"`
	ETag  string    `json:"etag,omitempty"`
	Mod   string    `json:"mod,omitempty"`
	Every float64   `json:"every,omitempty"` // days between posts, the median
	Last  time.Time `json:"last,omitzero"`   // its newest item
	Items int       `json:"items,omitempty"` // how many it lists

	Listed time.Time `json:"listed,omitzero"` // the last time its list was not the same as before
}

// mark is what the owner said about an item.
type mark struct {
	Saved time.Time `json:"saved,omitzero"`
	Vote  int       `json:"vote,omitempty"` // 1 more like this, -1 less
	Voted time.Time `json:"voted,omitzero"`
	Used  bool      `json:"used,omitempty"` // the vote led to a change, or to none, on the Settings page
	Item  item      `json:"item"`
}

// add puts what a source lists into the pool, joining it with items that
// are already there. first says that the source was never read before.
func (s *Service) add(src *Source, entries []entry, first bool, now time.Time) (added int) {
	for i, e := range entries {
		if e.Time.After(now) {
			e.Time = now
		}
		if !e.Time.IsZero() && now.Sub(e.Time) > keepFor {
			continue
		}
		see := sighting{Source: src.ID, Discuss: e.Discuss, Points: e.Points}
		id := hash(canonical(e.URL))
		it := s.items[id]
		if it == nil {
			it = s.sameTitle(e, now)
		}
		if it == nil {
			it = &item{ID: id, Title: cut(e.Title, 300), URL: e.URL, Text: cut(e.Text, 1500), Time: e.Time, Found: now, Media: e.Media}
			if first && e.Time.IsZero() {
				// Everything on a page is new when it is first watched. Lists
				// have the newest on top, so each counts as a day older. The
				// oldest are kept as well, or they would be new next time.
				it.Found = now.Add(-time.Duration(i) * 24 * time.Hour)
			}
			s.items[id] = it
			added++
		}
		it.Listed = now
		if j := slices.IndexFunc(it.Seen, func(x sighting) bool { return x.Source == src.ID }); j >= 0 {
			it.Seen[j] = see
		} else {
			it.Seen = append(it.Seen, see)
		}
		if len(e.Text) > len(it.Text) {
			it.Text = cut(e.Text, 1500)
		}
		if it.Time.IsZero() {
			it.Time = e.Time
		}
		it.Media.fill(e.Media)
	}
	return added
}

// fill takes from o what m lacks.
func (m *media) fill(o media) {
	if m.Kind == mediaArticle && o.Kind != "" {
		m.Kind = o.Kind
	}
	m.Kind = cmp.Or(m.Kind, o.Kind)
	m.Image = cmp.Or(m.Image, o.Image)
	m.Audio = cmp.Or(m.Audio, o.Audio)
	m.Video = cmp.Or(m.Video, o.Video)
	m.Embed = cmp.Or(m.Embed, o.Embed)
	m.Seconds = cmp.Or(m.Seconds, o.Seconds)
	m.Pictures = cmp.Or(m.Pictures, o.Pictures)
	m.Minutes = cmp.Or(m.Minutes, o.Minutes)
}

// sameTitle finds an item that says the same as e under another address,
// such as a post that several sites copied.
func (s *Service) sameTitle(e entry, now time.Time) *item {
	want := titleTokens(e.Title)
	if len(want) < 5 { // too short to tell
		return nil
	}
	at := e.Time
	if at.IsZero() {
		at = now
	}
	for _, it := range s.items {
		if d := it.when().Sub(at).Abs(); d > 4*24*time.Hour {
			continue
		}
		have := titleTokens(it.Title)
		both := 0
		for t := range want {
			if have[t] {
				both++
			}
		}
		if float64(both) >= 0.8*float64(len(want)+len(have)-both) {
			return it
		}
	}
	return nil
}

// titleTokens are the words of a title. Chinese has no spaces between
// words, so there it is each pair of characters.
func titleTokens(s string) map[string]bool {
	out := map[string]bool{}
	var word []rune
	flush := func() {
		if len(word) > 1 {
			out[string(word)] = true
		}
		word = word[:0]
	}
	var last rune
	for _, r := range strings.ToLower(s) {
		switch {
		case isHan(r):
			flush()
			if last != 0 {
				out[string([]rune{last, r})] = true
			}
			last = r
			continue
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			word = append(word, r)
		default:
			flush()
		}
		last = 0
	}
	flush()
	return out
}

// prune forgets items past keepFor, but not those without a date that a
// source still lists: they would come back as new.
func (s *Service) prune(now time.Time) {
	listed := func(it *item) bool {
		return it.Time.IsZero() && slices.ContainsFunc(it.Seen, func(x sighting) bool {
			st := s.states[x.Source]
			return st != nil && !it.Listed.Before(st.Listed) && s.cfg.source(x.Source) != nil
		})
	}
	for id, it := range s.items {
		if now.Sub(it.Found) > keepFor && now.Sub(it.when()) > keepFor && !listed(it) {
			delete(s.items, id)
		}
	}
}

func (s *Service) path(name string) string { return filepath.Join(s.dir, filepath.FromSlash(name)) }

// readJSON fills v from a file, and leaves it alone if there is none.
func readJSON(name string, v any) error {
	raw, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// save writes name under the service's folder. A failure is logged and shown
// on the pages: what is in memory still serves. s.mu must be held.
func (s *Service) save(name string, v any) error {
	kind, _, _ := strings.Cut(name, "/")
	err := atomicfile.WriteJSON(s.path(name), v, 0o600)
	if err != nil {
		s.disk[kind] = err.Error()
		s.log.Printf("news: %v", err)
	} else {
		delete(s.disk, kind)
	}
	return err
}

// config returns the settings, reading config.yaml again if it was edited.
// A file that cannot be used leaves the last good settings in place, and
// the Settings page says why. s.mu must be held.
func (s *Service) config() *Config {
	fi, err := os.Stat(s.path("config.yaml"))
	if err != nil || fi.ModTime().Equal(s.cfgAt) {
		return s.cfg
	}
	s.cfgAt = fi.ModTime()
	raw, err := os.ReadFile(s.path("config.yaml"))
	if err != nil {
		s.cfgErr = err.Error()
		return s.cfg
	}
	c, err := parseConfig(raw)
	if err != nil {
		s.cfgErr = err.Error()
		return s.cfg
	}
	s.cfg, s.cfgErr, s.cfgOK = c, "", true
	return c
}

// setConfig checks c, writes it and uses it. s.mu must be held.
func (s *Service) setConfig(c *Config) error {
	if err := c.check(); err != nil {
		return err
	}
	if err := atomicfile.WriteSync(s.path("config.yaml"), c.encode(), 0o600); err != nil {
		return err
	}
	s.cfg, s.cfgErr, s.cfgOK = c, "", true
	if fi, err := os.Stat(s.path("config.yaml")); err == nil {
		s.cfgAt = fi.ModTime()
	}
	return nil
}

var editionID = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}|\d{4}-W\d{2})$`)

// edition reads an edition. It returns nil if there is none of that id.
func (s *Service) edition(id string) *edition {
	if !editionID.MatchString(id) {
		return nil
	}
	e := new(edition)
	if err := readJSON(s.path("editions/"+id+".json"), e); err != nil {
		s.log.Printf("news: %v", err)
		return nil
	}
	if e.ID == "" {
		return nil
	}
	return e
}

// editions returns the ids of the daily or weekly editions, the newest
// first.
func (s *Service) editions(weekly bool) []string {
	names, _ := filepath.Glob(s.path("editions/*.json"))
	var out []string
	for _, n := range names {
		id := strings.TrimSuffix(filepath.Base(n), ".json")
		if editionID.MatchString(id) && strings.Contains(id, "W") == weekly {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	slices.Reverse(out)
	return out
}
