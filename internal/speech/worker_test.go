// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// clock is a time that tests move by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// checkout stands in for a blog checkout: its pages and its state.
type checkout struct {
	mu    sync.Mutex
	state string
	pages []Page
}

func (c *checkout) State() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state, nil
}

func (c *checkout) Pages() ([]Page, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Page(nil), c.pages...), nil
}

func (c *checkout) edit(i int, add string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pages[i].Content = strings.Replace(c.pages[i].Content, "</p>", add+"</p>", 1)
	c.state += "+"
}

// requests is the number of passages voice has been asked to say.
func (s *script) requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.said)
}

// within waits until ok, at most a second.
func within(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s did not happen", what)
}

func TestWorkerFollowsTheCheckout(t *testing.T) {
	dir := t.TempDir()
	voice := &script{}
	m := NewMaker(dir, voice, FakeEncoder{}, quiet)
	co := &checkout{state: "a", pages: []Page{samplePage("/posts/new/"), samplePage("/ideas/old/")}}
	co.pages[1].Title = "An older page"
	w := NewWorker(m, co.State, co.Pages, quiet)
	w.every = 5 * time.Millisecond
	clk := &clock{t: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	w.now = clk.now
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	made := func(path, lang string) bool { return m.store.manifest(path, lang) != nil }
	within(t, "the first pass", func() bool {
		return made("/posts/new/", "en") && made("/posts/new/", "zh") && made("/ideas/old/", "en") && made("/ideas/old/", "zh")
	})
	n := voice.requests()
	voice.mu.Lock()
	if first := voice.said[0]; first != "A page" {
		t.Errorf("the worker began with %q, not the newest page's title", first)
	}
	voice.mu.Unlock()

	// While the checkout stays as it is, nothing is asked for.
	time.Sleep(50 * time.Millisecond)
	if voice.requests() != n {
		t.Errorf("%d requests with no change", voice.requests()-n)
	}

	// An edit remakes the chunk it is in, and joins the page again.
	before := m.store.manifest("/ideas/old/", "en").Audio
	co.edit(1, " An edit.")
	within(t, "the pass after the edit", func() bool {
		mf := m.store.manifest("/ideas/old/", "en")
		return mf != nil && mf.Audio != before
	})
	if extra := voice.requests() - n; extra != 1 {
		t.Errorf("an edit took %d requests", extra)
	}
	voice.mu.Lock()
	sent := Chars(func() (cs []Chunk) {
		for _, t := range voice.said {
			cs = append(cs, Chunk{Text: t})
		}
		return
	}())
	voice.mu.Unlock()
	if spent := DailyBudget - w.budget.Left(); spent != sent {
		t.Errorf("the budget has %d characters spent, the voice was sent %d", spent, sent)
	}
}

func TestWorkerTriesAFailedPageAnHourLater(t *testing.T) {
	voice := &script{say: func(text string, n int) (string, error) {
		if strings.HasPrefix(text, "Sentence 0") {
			return "Something else entirely.", nil
		}
		return text, nil
	}}
	m := NewMaker(t.TempDir(), voice, FakeEncoder{}, quiet)
	co := &checkout{state: "a", pages: []Page{samplePage("/posts/x/")}}
	w := NewWorker(m, co.State, co.Pages, quiet)
	w.every = 5 * time.Millisecond
	clk := &clock{t: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	w.now = clk.now
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()
	// The worker stops before the test's folder is removed.
	defer func() {
		cancel()
		<-done
	}()

	within(t, "the first pass", func() bool { return m.store.manifest("/posts/x/", "zh") != nil })
	time.Sleep(30 * time.Millisecond)
	n := voice.requests()
	time.Sleep(50 * time.Millisecond)
	if voice.requests() != n {
		t.Fatalf("a failed page was tried again at once")
	}
	clk.add(59 * time.Minute)
	time.Sleep(50 * time.Millisecond)
	if voice.requests() != n {
		t.Fatalf("a failed page was tried again within the hour")
	}
	clk.add(time.Minute)
	within(t, "the pass an hour later", func() bool { return voice.requests() > n })
}

func TestWorkerWaitsForTheNextDayWhenTheBudgetIsSpent(t *testing.T) {
	voice := &script{}
	m := NewMaker(t.TempDir(), voice, FakeEncoder{}, quiet)
	co := &checkout{state: "a", pages: []Page{samplePage("/posts/x/")}}
	w := NewWorker(m, co.State, co.Pages, quiet)
	w.every = 5 * time.Millisecond
	clk := &clock{t: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	w.now = clk.now
	// A budget that holds one language of the page and not the other.
	en := Chars(m.Plan(co.pages[0], "en"))
	w.budget = newBudget(filepath.Join(t.TempDir(), "budget.json"), en, clk.now)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	within(t, "the first pass", func() bool { return m.store.manifest("/posts/x/", "en") != nil })
	time.Sleep(30 * time.Millisecond)
	n := voice.requests()
	clk.add(2 * time.Hour)
	time.Sleep(50 * time.Millisecond)
	if voice.requests() != n || m.store.manifest("/posts/x/", "zh") != nil {
		t.Fatalf("the worker spoke again on a spent budget the same day")
	}
	clk.add(12 * time.Hour)
	within(t, "the pass of the next day", func() bool { return m.store.manifest("/posts/x/", "zh") != nil })
}

func TestBudgetIsKeptOverARestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "budget.json")
	clk := &clock{t: time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)}
	b := newBudget(file, 100, clk.now)
	if !b.Spend(60) || b.Spend(50) || b.Left() != 40 {
		t.Fatalf("Spend: %d left", b.Left())
	}
	b = newBudget(file, 100, clk.now)
	if b.Left() != 40 {
		t.Errorf("after a restart, %d left", b.Left())
	}
	clk.add(2 * time.Hour)
	if b.Left() != 100 || b.spent() != "0 of 100" {
		t.Errorf("the next day, %d left", b.Left())
	}
}
