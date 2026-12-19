// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"unicode"
)

// A Synthesizer speaks text.
type Synthesizer interface {
	// Voice names the voice, for the manifest and the chunks' IDs.
	Voice() string
	// Open starts a session for one page in lang. A session speaks the
	// page's chunks in order and may hear each in the light of the one
	// before, so the voice carries on from one to the next.
	Open(ctx context.Context, lang string) (Session, error)
}

// A Session speaks the chunks of one page in one language, one at a time.
type Session interface {
	Say(ctx context.Context, text string) (Said, error)
	Close()
}

// Said is what a session made of a chunk.
type Said struct {
	PCM        []byte // samples at Rate
	Transcript string // what the voice says it said
	Usage      Usage
}

// Usage is what a synthesizer used, in tokens, as the service counts them.
// The cached tokens are part of the input tokens of their kind.
type Usage struct {
	InText, InCachedText   int
	InAudio, InCachedAudio int
	OutText, OutAudio      int
}

// Add is u and o together.
func (u Usage) Add(o Usage) Usage {
	return Usage{
		u.InText + o.InText, u.InCachedText + o.InCachedText,
		u.InAudio + o.InAudio, u.InCachedAudio + o.InCachedAudio,
		u.OutText + o.OutText, u.OutAudio + o.OutAudio,
	}
}

// errStop is in the errors that stop all speaking until later, since
// every request would fail alike: a key refused, no quota, a rate limit.
var errStop = errors.New("the speech service refuses to speak")

// What the voice says it said is compared with the chunk letter by
// letter (see compare), and its clip is kept only if it left out at most
// maxMissed and added at most maxAdded, both as fractions of the chunk's
// letters. In the calibration against the service on 2026-12-19,
// passages of 350 to 1,250 characters in English and Chinese came back
// with nothing left out; leaving out one sentence of a chunk of 800
// characters misses about 0.1 of it, a few words about 0.02. Added
// letters are allowed more, since a symbol is read out in words: "n ≥ 3f"
// as "n is at least 3f", "t/n − p" as "t over n minus p", "25%" as "25
// percent". A voice that runs on past its text adds a whole chunk or
// more.
const (
	maxMissed = 0.05
	maxAdded  = 0.25
)

// compare returns how much of text the voice left out of said, and how
// much it said beyond text, each in letters and digits over the letters
// and digits of text, with case, spaces and punctuation left out. A
// Chinese character is one letter, as is each letter of a word. What
// both have in common is their longest common subsequence: a letter of
// text said differently is one missed and one added.
func compare(text, said string) (missed, added float64) {
	a, b := letterRunes(text), letterRunes(said)
	if len(a) == 0 {
		if len(b) == 0 {
			return 0, 0
		}
		return 0, 1
	}
	common := lcs(a, b)
	return float64(len(a)-common) / float64(len(a)), float64(len(b)-common) / float64(len(a))
}

func letterRunes(s string) []rune {
	var out []rune
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, r)
		}
	}
	return out
}

// lcs is the length of the longest common subsequence of a and b.
func lcs(a, b []rune) int {
	row := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		prev := 0
		for j := 1; j <= len(b); j++ {
			up := row[j]
			if a[i-1] == b[j-1] {
				row[j] = prev + 1
			} else {
				row[j] = max(row[j], row[j-1])
			}
			prev = up
		}
	}
	return row[len(b)]
}

// StandIn is a synthesizer for tests and for trying the pipeline without
// a key: each chunk is a soft tone that pulses like syllables, as long as
// the chunk would take to say, and it says it said the chunk word for
// word. Its voice has a name of its own, so its clips are never taken for
// a real voice's.
type StandIn struct{}

func (StandIn) Voice() string { return "stand-in" }

func (StandIn) Open(ctx context.Context, lang string) (Session, error) {
	pitch := 220.0
	if lang == "zh" {
		pitch = 262
	}
	return &standInSession{pitch: pitch}, nil
}

type standInSession struct{ pitch float64 }

func (s *standInSession) Say(ctx context.Context, text string) (Said, error) {
	if err := ctx.Err(); err != nil {
		return Said{}, err
	}
	n := int(Seconds(text) * Rate)
	pcm := make([]byte, 2*n)
	for i := range n {
		t := float64(i) / Rate
		// Four pulses a second, each rising and falling.
		envelope := math.Max(0, math.Sin(2*math.Pi*4*t))
		v := 0.15 * envelope * math.Sin(2*math.Pi*s.pitch*t)
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16(v*math.MaxInt16)))
	}
	return Said{PCM: pcm, Transcript: text}, nil
}

func (s *standInSession) Close() {}
