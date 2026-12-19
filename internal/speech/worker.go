// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// DailyBudget is the most characters the worker sends to the voice in a
// day (UTC), tries again included: at the published prices about $13 of
// English or $26 of Chinese, about 8.5 or 19 hours of speech. A new post
// takes a small part of it; the first pass over the pages since Since
// takes about three days, newest first.
const DailyBudget = 400_000

// checkEvery is how often the worker looks at the checkout.
const checkEvery = time.Minute

// A Worker keeps the audio of the blog's pages in step with the checkout,
// in the server: when the checkout changes, it makes what is missing,
// page by page, newest first, one page and language at a time.
type Worker struct {
	Maker *Maker
	// State is a key that changes whenever the checkout does.
	State func() (string, error)
	// Pages are the pages that get audio, newest first: posts and ideas
	// that are not drafts, dated Since or later.
	Pages func() ([]Page, error)
	Log   *log.Logger

	budget *budget
	every  time.Duration
	now    func() time.Time
}

// NewWorker makes the audio of pages into the folder m makes it into,
// spending at most DailyBudget characters a day.
func NewWorker(m *Maker, state func() (string, error), pages func() ([]Page, error), l *log.Logger) *Worker {
	w := &Worker{Maker: m, State: state, Pages: pages, Log: l, every: checkEvery, now: time.Now}
	w.budget = newBudget(filepath.Join(m.store.dir, "budget.json"), DailyBudget, func() time.Time { return w.now() })
	return w
}

// Run works until ctx is done. It looks at the checkout once a minute and
// makes a pass when it has changed, or when the last pass left work and
// its time to try again has come: the next day when the day's budget ran
// out, an hour later when a page failed or the voice could not be
// reached. A passage the voice keeps getting wrong thus costs a few tries
// an hour at most, all of them within the day's budget.
func (w *Worker) Run(ctx context.Context) {
	var last string
	var again time.Time // when to make a pass with no change; zero for never
	t := time.NewTimer(w.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		state, err := w.State()
		now := w.now()
		switch {
		case err != nil:
			w.Log.Printf("speech: the checkout cannot be read: %v", err)
		case state != last || !again.IsZero() && !now.Before(again):
			last, again = state, time.Time{}
			switch w.pass(ctx) {
			case spent:
				y, m, d := now.UTC().Date()
				again = time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC)
			case left:
				again = now.Add(retryAfter)
			}
		}
		t.Reset(w.every)
	}
}

// retryAfter is how long the worker waits to try again after a page
// failed or the voice could not be reached.
const retryAfter = time.Hour

// How a pass ended.
type outcome int

const (
	finished outcome = iota // every page has its audio
	left                    // a page failed or the voice could not be reached
	spent                   // the day's budget ran out
)

// pass makes what the pages lack, and reports what it left.
func (w *Worker) pass(ctx context.Context) (end outcome) {
	pages, err := w.Pages()
	if err != nil {
		w.Log.Printf("speech: the pages cannot be read: %v", err)
		return left
	}
	made, failed := 0, 0
	defer func() {
		w.Log.Printf("speech: a pass over %d pages: %d made anew, %d failed; %s characters spent today",
			len(pages), made, failed, w.budget.spent())
	}()
	for _, p := range pages {
		for _, lang := range Langs {
			if ctx.Err() != nil {
				return left
			}
			res, err := w.Maker.Make(ctx, p, lang, w.budget)
			if res.Joined {
				made++
			}
			switch {
			case errors.Is(err, ErrBudget):
				w.Log.Printf("speech: the day's budget of %d characters is spent; the rest waits for tomorrow", w.budget.Limit())
				return spent
			case errors.Is(err, errStop):
				w.Log.Printf("speech: %s %s: %v; the rest waits an hour", p.Path, lang, err)
				return left
			case err != nil && ctx.Err() == nil:
				w.Log.Printf("speech: %s %s: no audio: %v", p.Path, lang, err)
				failed++
				end = left
			}
		}
	}
	return end
}

// budget is what may be spent on speech in a day, in characters sent to
// the synthesizer, kept in a file so that a restart does not start the
// day over.
type budget struct {
	path  string
	limit int
	now   func() time.Time

	mu    sync.Mutex
	Day   string `json:"day"`
	Chars int    `json:"chars"`
}

// newBudget reads the day's spending from file, if it is there.
func newBudget(file string, limit int, now func() time.Time) *budget {
	b := &budget{path: file, limit: limit, now: now}
	if data, err := os.ReadFile(file); err == nil {
		json.Unmarshal(data, b)
	}
	return b
}

func (b *budget) today() {
	if d := b.now().UTC().Format(time.DateOnly); d != b.Day {
		b.Day, b.Chars = d, 0
	}
}

// Left is what is left of the day's budget.
func (b *budget) Left() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.today()
	return max(0, b.limit-b.Chars)
}

// Limit is the whole day's budget.
func (b *budget) Limit() int { return b.limit }

// Spend takes n characters from the day's budget and reports whether
// they were left.
func (b *budget) Spend(n int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.today()
	if b.Chars+n > b.limit {
		return false
	}
	b.Chars += n
	if data, err := json.Marshal(b); err == nil {
		// If it cannot be kept, the count still holds until a restart.
		writeFile(b.path, data)
	}
	return true
}

// spent reports the day's spending, for the log.
func (b *budget) spent() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.today()
	return strconv.Itoa(b.Chars) + " of " + strconv.Itoa(b.limit)
}
