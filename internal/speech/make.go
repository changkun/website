// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"
	"unicode/utf8"
)

// attempts is how many times a chunk is asked for, each in a fresh
// session, before its page is given up in that language.
const attempts = 3

// ErrBudget says that the day's budget for speech is spent; the rest
// waits for the next day.
var ErrBudget = errors.New("the day's budget for speech is spent")

// A Maker makes the audio of pages: the clips a page lacks in a
// language, then the page's joined audio and manifest.
type Maker struct {
	Synth    Synthesizer
	Log      *log.Logger
	DeepDive bool // read ideas' deep dives; see ReadDeepDive

	store *store
	now   func() time.Time
}

// NewMaker makes audio into dir with synth and enc.
func NewMaker(dir string, synth Synthesizer, enc Encoder, l *log.Logger) *Maker {
	return &Maker{Synth: synth, Log: l, DeepDive: ReadDeepDive, store: newStore(dir, enc), now: time.Now}
}

// Plan is the chunks of p in lang, in the order they are read.
func (m *Maker) Plan(p Page, lang string) []Chunk {
	return Chunks(Speakable(p, lang, m.DeepDive), lang, m.Synth.Voice())
}

// Missing is the chunks whose clips have not been made.
func (m *Maker) Missing(chunks []Chunk) []Chunk {
	var out []Chunk
	for _, c := range chunks {
		if !m.store.has(c.ID) {
			out = append(out, c)
		}
	}
	return out
}

// A Spender holds what may be spent on speech in a day, in characters.
type Spender interface {
	Left() int        // what is left today
	Limit() int       // a whole day's
	Spend(n int) bool // takes n, if they are left
}

// A Result is what making a page in a language did.
type Result struct {
	Chunks int   // of the page in the language
	Made   int   // clips made now
	Chars  int   // characters sent to the synthesizer, tries again included
	Usage  Usage // what the synthesizer used
	Joined bool  // the audio was joined anew
}

// Make makes the clips p lacks in lang, in order and in one session, and
// once every chunk has its clip joins them into the page's audio. A
// chunk the voice does not say as written is asked for again in a fresh
// session; if it never is, the page gets no new audio in lang and Make
// fails, so audio that says something else is never published. b, if
// not nil, bounds the characters sent: a page that does not fit in
// what is left of the day waits for the next, unless it is longer than
// a whole day's budget, which is then spent on it chunk by chunk.
func (m *Maker) Make(ctx context.Context, p Page, lang string, b Spender) (Result, error) {
	chunks := m.Plan(p, lang)
	res := Result{Chunks: len(chunks)}
	if len(chunks) == 0 {
		return res, nil
	}
	if missing := m.Missing(chunks); len(missing) > 0 {
		need := 0
		for _, c := range missing {
			need += utf8.RuneCountInString(c.Text)
		}
		if b != nil && need > b.Left() && b.Left() < b.Limit() {
			return res, ErrBudget
		}
		began := time.Now()
		err := m.speak(ctx, lang, missing, b, &res)
		m.Log.Printf("speech: %s %s: made %d of %d chunks, %d characters sent, in %v; %s",
			p.Path, lang, res.Made, len(missing), res.Chars, time.Since(began).Round(time.Second), res.Usage)
		if err != nil {
			return res, err
		}
	}
	joined, err := m.store.join(ctx, p.Path, lang, m.Synth.Voice(), chunks, m.now())
	if err != nil {
		return res, fmt.Errorf("joining: %w", err)
	}
	res.Joined = joined
	if joined {
		if mf := m.store.manifest(p.Path, lang); mf != nil {
			m.Log.Printf("speech: %s %s: joined %d chunks, %.1f minutes, into %s", p.Path, lang, len(chunks), mf.Duration/60, mf.Audio)
		}
	}
	return res, nil
}

// speak makes the clips of chunks.
func (m *Maker) speak(ctx context.Context, lang string, chunks []Chunk, b Spender, res *Result) error {
	var s Session
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	for i, c := range chunks {
		var why error
		done := false
		for try := 1; try <= attempts && !done; try++ {
			if s == nil {
				var err error
				if s, err = m.Synth.Open(ctx, lang); err != nil {
					if ctx.Err() != nil || errors.Is(err, errStop) {
						return err
					}
					why = err
					m.Log.Printf("speech: chunk %d of %d, try %d: no session: %v", i+1, len(chunks), try, err)
					continue
				}
			}
			n := utf8.RuneCountInString(c.Text)
			if b != nil && !b.Spend(n) {
				return ErrBudget
			}
			res.Chars += n
			said, err := s.Say(ctx, c.Text)
			res.Usage = res.Usage.Add(said.Usage)
			switch missed, added := compare(c.Text, said.Transcript); {
			case err != nil:
				if ctx.Err() != nil || errors.Is(err, errStop) {
					return err
				}
				why = err
			case len(said.PCM) == 0:
				why = errors.New("it made no audio")
			case said.Transcript == "":
				why = errors.New("it did not say what it said")
			case missed > maxMissed || added > maxAdded:
				why = fmt.Errorf("it said something else, %.3f of the chunk left out and %.3f added: %q", missed, added, Lead(said.Transcript))
			default:
				mp3, err := m.store.enc.Encode(ctx, said.PCM)
				if err != nil {
					return fmt.Errorf("encoding: %w", err)
				}
				if err := m.store.put(c.ID, mp3); err != nil {
					return err
				}
				res.Made++
				done = true
				continue
			}
			m.Log.Printf("speech: chunk %d of %d (%q), try %d: %v", i+1, len(chunks), Lead(c.Text), try, why)
			// A fresh session for the next try, without what went wrong
			// in its conversation.
			s.Close()
			s = nil
		}
		if !done {
			return fmt.Errorf("chunk %d of %d (%q) was not spoken as written in %d tries: %w", i+1, len(chunks), Lead(c.Text), attempts, why)
		}
	}
	return nil
}
