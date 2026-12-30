// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// edition is a finished list, a day's or a week's. It keeps copies of its
// items, so it reads the same later.
type edition struct {
	ID      string    `json:"id"` // 2026-12-29, or 2026-W53
	Weekly  bool      `json:"weekly"`
	From    time.Time `json:"from"` // the oldest item considered
	To      time.Time `json:"to"`
	Made    time.Time `json:"made"`
	Config  string    `json:"config"` // the settings it was made with, hashed
	Brief   []point   `json:"brief"`
	ByWords bool      `json:"by_words,omitempty"` // no model wrote the summary
	Items   []*scored `json:"items"`
	Dropped []*scored `json:"dropped"`
	Sources int       `json:"sources"` // how many had something new
	Total   int       `json:"total"`   // how many items were considered
}

// job is an edition to make.
type job struct {
	id     string
	weekly bool
	to     time.Time
}

func dayID(t time.Time) string { return t.Format("2006-01-02") }

// weekID names the week that most of the seven days before t are in.
func weekID(t time.Time) string {
	y, w := t.Add(-84 * time.Hour).ISOWeek()
	return fmt.Sprintf("%d-W%02d", y, w)
}

// lastDue returns when the daily and the weekly edition were last due.
func lastDue(c *Config, now time.Time) (daily, weekly time.Time) {
	at, _ := time.Parse("15:04", c.Daily.At)
	now = now.In(c.location())
	daily = time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, now.Location())
	if daily.After(now) {
		daily = daily.AddDate(0, 0, -1)
	}
	weekly = daily
	for weekly.Weekday() != weekdays[c.Weekly.Day] {
		weekly = weekly.AddDate(0, 0, -1)
	}
	return daily, weekly
}

// dueEditions returns the editions to make now: those whose time has come
// and those the owner asked to make again. After a pause only the latest is
// made up for. When the time of the lists is moved, the one that was due by
// it may be older than the newest there is; then it is not made.
func (s *Service) dueEditions(c *Config, now time.Time) []job {
	daily, weekly := lastDue(c, now)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []job
	for _, j := range []job{{dayID(daily), false, now}, {weekID(weekly), true, now}} {
		have := s.editions(j.weekly)
		if len(have) > 0 && have[0] >= j.id {
			if j.id = have[0]; !s.asked[j.id] {
				continue
			}
		} else if now.Before(s.stuck) {
			continue
		}
		delete(s.asked, j.id)
		out = append(out, j)
	}
	return out
}

// ranking returns what the edition j is made from. Items of other editions
// of the same kind are not shown again.
func (s *Service) ranking(c *Config, j job) ranking {
	r := ranking{cfg: c, shape: c.Daily, from: j.to.Add(-30 * 24 * time.Hour), to: j.to, shown: map[string]string{}, daily: map[string]string{}, turns: map[string]time.Time{}}
	if j.weekly {
		r.shape, r.weekly, r.from = c.Weekly, true, j.to.Add(-7*24*time.Hour)
	}
	for _, weekly := range []bool{false, true} {
		ids := s.editions(weekly)
		for _, id := range ids[:min(len(ids), 40)] {
			e := s.edition(id)
			if e == nil || e.ID == j.id {
				continue
			}
			for _, x := range e.Items {
				if weekly == j.weekly {
					r.shown[x.Item.ID] = id
					for _, see := range x.Item.Seen {
						if x.Outside && e.To.After(r.turns[see.Source]) {
							r.turns[see.Source] = e.To
						}
					}
				} else if j.weekly {
					r.daily[x.Item.ID] = id
				}
			}
		}
	}
	return r
}

// pool returns copies of the items and what is known of the sources, so an
// edition can be made while the pages are served.
func (s *Service) pool() ([]*item, map[string]*sourceState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]*item, 0, len(s.items))
	for _, it := range s.items {
		cp := *it
		cp.Seen = slices.Clone(it.Seen)
		items = append(items, &cp)
	}
	states := make(map[string]*sourceState, len(s.states))
	for id, st := range s.states {
		cp := *st
		states[id] = &cp
	}
	return items, states
}

// build makes an edition: it ranks the items, reads the pages of those that
// may be in it, ranks again with what was learned, and writes the summary.
func (s *Service) build(ctx context.Context, c *Config, j job) {
	name := "today's list"
	if j.weekly {
		name = "the week's list"
	}
	j.to = s.now() // after the sources were read, so their news is in
	items, states := s.pool()
	if len(items) == 0 {
		return // no source has answered yet
	}
	r := s.ranking(c, j)
	picked, dropped := rank(r, items, states)
	// The next ones after the last place are read too, since reading may
	// move them up.
	read := slices.Clone(picked)
	for _, x := range dropped {
		if x.Reason == "below the last place" && len(read) < len(picked)+r.shape.Size/3 {
			read = append(read, x)
		}
	}
	s.say(fmt.Sprintf("Reading %d pages for %s", len(read), name))
	s.readPages(ctx, c, read)
	if ctx.Err() != nil {
		return
	}
	items, states = s.pool()
	picked, dropped = rank(r, items, states)

	e := &edition{ID: j.id, Weekly: j.weekly, From: r.from, To: r.to, Made: s.now(), Config: hash(string(c.encode())), Items: picked, Dropped: dropped}
	from, chosen := map[string]bool{}, map[string]bool{}
	for _, x := range picked {
		chosen[x.Item.ID] = true
	}
	for _, it := range items {
		if at := it.when(); chosen[it.ID] || !at.Before(r.from) && (j.weekly || it.Found.After(j.to.Add(-24*time.Hour))) {
			e.Total++
			for _, see := range it.Seen {
				from[see.Source] = true
			}
		}
	}
	e.Sources = len(from)
	for _, x := range picked {
		x.Earlier = r.daily[x.Item.ID]
	}
	if s.model != nil && len(picked) > 0 {
		s.say("Writing the summary of " + name)
		b, err := s.model.brief(ctx, c, j.weekly, picked)
		if errors.Is(err, errReply) {
			b, err = s.model.brief(ctx, c, j.weekly, picked)
		}
		s.answered(err)
		e.Brief = b
	}
	if len(e.Brief) == 0 {
		e.Brief, e.ByWords = briefByWords(c, picked), true
	}
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	err := s.save("editions/"+e.ID+".json", e)
	if err != nil {
		s.stuck = s.now().Add(time.Hour) // each try costs a summary
	}
	s.mu.Unlock()
	if err != nil {
		return
	}
	s.log.Printf("news: made %s: %d of %d items", e.ID, len(e.Items), e.Total)
	s.say("Fetching pictures")
	s.fetchThumbs(ctx, picked)
	s.pruneThumbs()
}

// readPages opens the pages of items and adds what they show: the length,
// the picture, the date and, with a model, a better label.
func (s *Service) readPages(ctx context.Context, c *Config, list []*scored) {
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		texts = map[string]string{}
		looks = map[string]look{}
		slots = make(chan struct{}, 8)
	)
	for _, x := range list {
		if x.Label.From == fromPage {
			continue
		}
		it := x.Item
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			l, ok := s.lookAtItem(ctx, &it)
			if !ok {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			looks[it.ID] = l
			if width(l.text) > max(300, width(it.Text)) {
				texts[it.ID] = l.text
			}
		})
	}
	wg.Wait()
	var ask []*item
	s.mu.Lock()
	for _, x := range list {
		it := s.items[x.Item.ID]
		l, ok := looks[x.Item.ID]
		if it == nil || !ok {
			continue
		}
		if it.Media.Kind == mediaPaper {
			l.image = "" // the archive's logo
		}
		it.Media.fill(media{Image: l.image, Seconds: l.seconds})
		if it.Media.Kind == mediaArticle {
			it.Media.Minutes = l.minutes
		}
		if t := parseTime(l.published); it.Time.IsZero() && !t.IsZero() && t.Before(s.now()) {
			it.Time = t
		}
		if texts[it.ID] != "" {
			cp := *it
			ask = append(ask, &cp)
			if it.Text == "" {
				it.Text = cut(texts[it.ID], 1500)
			}
		}
	}
	s.mu.Unlock()
	if s.model == nil || len(ask) == 0 {
		return
	}
	labels, err := s.model.rateItems(ctx, c, ask, texts)
	s.keepLabels(labels, err)
}

// lookAtItem opens an item's page. Bilibili's pages say little without a
// browser, so its videos are asked about elsewhere.
func (s *Service) lookAtItem(ctx context.Context, it *item) (look, bool) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if v, ok := strings.CutPrefix(it.Media.Embed, embedHosts[1]+"/player.html?bvid="); ok {
		id, _, _ := strings.Cut(v, "&")
		_, secs, err := s.web.bilibili(ctx, id)
		return look{seconds: secs}, err == nil
	}
	addr := it.URL
	if m := arxivPaper.FindStringSubmatch(strings.TrimPrefix(canonical(addr), "arxiv.org")); m != nil && it.Media.Kind == mediaPaper {
		addr = "https://arxiv.org/abs/" + m[1] // its abstract, not the PDF
	}
	p, err := s.web.get(ctx, addr, "", "")
	if err != nil || !strings.Contains(p.kind, "html") {
		return look{}, false
	}
	return lookAt(p, pageText), true
}

// briefByWords sums up an edition without a model: what each topic has, and
// its first item.
func briefByWords(c *Config, items []*scored) []point {
	var out []point
	add := func(name string, in func(*scored) bool) {
		var p point
		first := ""
		for i, x := range items {
			if in(x) {
				p.Items = append(p.Items, i+1)
				first = cmp.Or(first, x.Item.Title)
			}
		}
		if len(p.Items) > 0 {
			p.Text = fmt.Sprintf("%s (%d): %s", name, len(p.Items), first)
			out = append(out, p)
		}
	}
	for _, t := range c.Topics {
		add(t.Name, func(x *scored) bool { return !x.Outside && x.Label.Topic == t.ID })
	}
	add(discovery, func(x *scored) bool { return x.Outside })
	slices.SortStableFunc(out, func(a, b point) int { return cmp.Compare(a.Items[0], b.Items[0]) })
	return out
}
