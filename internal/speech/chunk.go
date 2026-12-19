// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// versionTag goes into every chunk's ID with the way its clip is made:
// raising the number has every clip spoken again, and the format is the
// encoder's, since clips of two formats cannot be joined into one stream.
const versionTag = "1 mp3 cbr 48k mono 24khz"

// The voice's pace, measured against the service on 2026-12-19: English
// at about 12.9 characters a second, Chinese at about 5.8 (775 and 350 a
// minute).
const (
	latinPace = 12.9
	hanPace   = 5.8
)

// Seconds is about how long text takes to say. Each Chinese character or
// Chinese punctuation mark is read at Chinese pace, everything else at
// English pace, so a text that mixes the two is timed by its parts.
func Seconds(text string) float64 {
	han, other := 0, 0
	for _, r := range text {
		if cjk(r) {
			han++
		} else {
			other++
		}
	}
	return float64(han)/hanPace + float64(other)/latinPace
}

// A chunk is spoken in one request to the model. Chunks are sized at
// 45 to 90 seconds of speech: about 600 to 1,150 English characters, or
// 260 to 520 Chinese. A chunk is that long so that the voice carries a
// whole thought, and no longer so that a chunk that has to be spoken
// again costs little and stays well under a response's output bound
// (4,096 tokens, about three and a half minutes at 20 audio tokens a
// second).
const (
	chunkMost   = 90.0 // seconds a chunk may be
	chunkEnough = 45.0 // seconds at which a chunk is closed
)

// A Chunk is a piece of a page's text that is spoken in one request, and
// kept as one clip.
type Chunk struct {
	ID    string // names the clip: see ChunkID
	Kind  Kind   // Title and Heading chunks hold the one block
	Break bool   // it begins after a rule or where the deep dive begins
	Text  string
}

// ChunkID names the clip of text spoken in lang by voice: the first 24
// hex digits of the SHA-256 of the version tag, the language, the voice
// and the text. The model is left out, so that a change of model keeps
// the clips already made.
func ChunkID(lang, voice, text string) string {
	sum := sha256.Sum256([]byte(versionTag + "\x00" + lang + "\x00" + voice + "\x00" + text))
	return hex.EncodeToString(sum[:12])
}

// Chunks cuts blocks into chunks. The title and each heading are a chunk
// of their own, so that a pause follows them; a rule and the start of
// the deep dive also end a chunk. Paragraphs are merged with the ones
// after them until a chunk is long enough, never past chunkMost; a
// paragraph too long for one chunk is cut at the ends of its sentences
// into pieces as even as they can be. A chunk closes as soon as it is
// long enough, so an edit to one paragraph changes the chunk that holds
// it and seldom more than the next.
func Chunks(blocks []Block, lang, voice string) []Chunk {
	var out []Chunk
	var cur []string
	var curBreak bool
	length := 0.0
	flush := func() {
		if len(cur) > 0 {
			text := strings.Join(cur, "\n")
			out = append(out, Chunk{ID: ChunkID(lang, voice, text), Kind: Text, Break: curBreak, Text: text})
		}
		cur, curBreak, length = nil, false, 0
	}
	for _, b := range blocks {
		if b.Kind != Text || b.Break {
			flush()
		}
		if b.Kind != Text {
			for i, piece := range split(b.Text) {
				out = append(out, Chunk{ID: ChunkID(lang, voice, piece), Kind: b.Kind, Break: b.Break && i == 0, Text: piece})
			}
			continue
		}
		for i, piece := range split(b.Text) {
			n := Seconds(piece)
			if len(cur) > 0 && length+n > chunkMost {
				flush()
			}
			if len(cur) == 0 {
				curBreak = b.Break && i == 0
			}
			cur = append(cur, piece)
			length += n
			if length >= chunkEnough {
				flush()
			}
		}
	}
	flush()
	return out
}

// split cuts text into pieces of at most chunkMost, at the ends of its
// sentences, as even in length as they can be. A text short enough is
// one piece.
func split(text string) []string {
	total := Seconds(text)
	if total <= chunkMost {
		return []string{text}
	}
	units := units(text)
	lengths := make([]float64, len(units))
	for i, u := range units {
		lengths[i] = Seconds(u)
	}
	for k := int(math.Ceil(total / chunkMost)); k <= len(units); k++ {
		cuts := evenCuts(lengths, total, k)
		if pieces, ok := cutAt(units, lengths, cuts); ok {
			return pieces
		}
	}
	return units
}

// evenCuts chooses k-1 places between units, each where the length so
// far comes closest to an even share of the total.
func evenCuts(lengths []float64, total float64, k int) []int {
	var cuts []int
	at, sum := 0, 0.0
	for j := 1; j < k; j++ {
		goal := total * float64(j) / float64(k)
		best, bestDist := -1, math.Inf(1)
		run := sum
		for i := at; i < len(lengths)-1; i++ {
			run += lengths[i]
			if d := math.Abs(run - goal); d < bestDist {
				best, bestDist = i+1, d
			} else if run > goal {
				break
			}
		}
		if best < 0 {
			break
		}
		for i := at; i < best; i++ {
			sum += lengths[i]
		}
		cuts = append(cuts, best)
		at = best
	}
	return cuts
}

// cutAt joins the units between the cuts into pieces, and reports
// whether each is at most chunkMost.
func cutAt(units []string, lengths []float64, cuts []int) ([]string, bool) {
	var pieces []string
	from := 0
	for _, to := range append(cuts, len(units)) {
		n := 0.0
		for _, l := range lengths[from:to] {
			n += l
		}
		if n > chunkMost {
			return nil, false
		}
		pieces = append(pieces, strings.TrimSpace(strings.Join(units[from:to], "")))
		from = to
	}
	return pieces, true
}

// units cuts text at the ends of its sentences, and a sentence too long
// for a chunk at its clauses, then at its words, then anywhere. Joined,
// the units are the text again.
func units(text string) []string {
	var out []string
	for _, s := range cut(text, sentenceEnd) {
		if Seconds(s) <= chunkMost {
			out = append(out, s)
			continue
		}
		for _, c := range cut(s, clauseEnd) {
			if Seconds(c) <= chunkMost {
				out = append(out, c)
				continue
			}
			for _, w := range cut(c, wordEnd) {
				out = append(out, hard(w)...)
			}
		}
	}
	return out
}

// hard cuts a run without spaces or punctuation into pieces that fit.
func hard(s string) []string {
	var out []string
	rs := []rune(s)
	for len(rs) > 0 {
		n := 1
		for n < len(rs) && Seconds(string(rs[:n+1])) <= chunkMost {
			n++
		}
		out = append(out, string(rs[:n]))
		rs = rs[n:]
	}
	return out
}

// cut cuts s after each place where end says a piece ends, keeping every
// character.
func cut(s string, end func(rs []rune, i int) bool) []string {
	rs := []rune(s)
	var out []string
	from := 0
	for i := range rs {
		if end(rs, i) {
			out = append(out, string(rs[from:i+1]))
			from = i + 1
		}
	}
	if from < len(rs) {
		out = append(out, string(rs[from:]))
	}
	return out
}

// closers may follow the mark that ends a sentence and still belong to it.
const closers = `"'”’)]）」』》`

// abbreviations end with a period that ends no sentence.
var abbreviations = map[string]bool{
	"e.g": true, "i.e": true, "al": true, "vs": true, "cf": true, "etc": true, "dr": true, "mr": true,
	"mrs": true, "ms": true, "prof": true, "fig": true, "figs": true, "no": true, "st": true, "jr": true,
	"sr": true, "u.s": true, "eq": true, "vol": true, "pp": true, "p": true, "ch": true, "sec": true,
}

// sentenceEnd reports whether a sentence ends after rs[i]: at a Chinese
// full stop, question or exclamation mark, or at an English one followed
// by a space, unless the period ends an abbreviation or an initial. The
// space is the next piece's, and trimmed when pieces are joined.
func sentenceEnd(rs []rune, i int) bool {
	r := rs[i]
	if strings.ContainsRune(closers, r) {
		j := i - 1
		for j >= 0 && strings.ContainsRune(closers, rs[j]) {
			j--
		}
		if j < 0 || !sentenceMark(rs[j]) {
			return false
		}
		if i+1 < len(rs) && strings.ContainsRune(closers, rs[i+1]) {
			return false
		}
		return endsHere(rs, i)
	}
	if !sentenceMark(r) {
		return false
	}
	if i+1 < len(rs) && strings.ContainsRune(closers, rs[i+1]) {
		return false // the sentence ends after its closing quote
	}
	if r == '.' {
		w := i - 1
		for w >= 0 && (unicode.IsLetter(rs[w]) || rs[w] == '.') {
			w--
		}
		word := strings.ToLower(string(rs[w+1 : i]))
		if abbreviations[word] || utf8.RuneCountInString(word) == 1 && unicode.IsUpper(rs[i-1]) {
			return false
		}
	}
	return endsHere(rs, i)
}

// endsHere reports whether what follows rs[i] lets a sentence end there:
// the end of the text, a space, or Chinese.
func endsHere(rs []rune, i int) bool {
	if i+1 >= len(rs) {
		return true
	}
	next := rs[i+1]
	return unicode.IsSpace(next) || cjk(rs[i]) || cjk(next)
}

func sentenceMark(r rune) bool { return strings.ContainsRune(".!?。！？…", r) }

// clauseEnd reports whether a clause ends after rs[i]: at a comma,
// semicolon, colon or dash.
func clauseEnd(rs []rune, i int) bool {
	if !strings.ContainsRune(",;:，；：、—", rs[i]) {
		return false
	}
	return i+1 >= len(rs) || unicode.IsSpace(rs[i+1]) || cjk(rs[i])
}

// wordEnd reports whether a word ends after rs[i], at a space.
func wordEnd(rs []rune, i int) bool { return unicode.IsSpace(rs[i]) }
