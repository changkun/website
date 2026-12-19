// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// sentences is n sentences of English, each about 4 seconds long.
func sentences(n int, word string) string {
	var b strings.Builder
	for i := range n {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "Sentence %d says %s a few times over, %s and %s.", i, word, word, word)
	}
	return b.String()
}

func TestChunkSizes(t *testing.T) {
	blocks := []Block{{Kind: Title, Text: "The title"}, {Kind: Heading, Text: "A heading"}}
	for i := range 12 {
		blocks = append(blocks, Block{Kind: Text, Text: sentences(1+i%4, fmt.Sprint("p", i))})
	}
	blocks = append(blocks, Block{Kind: Text, Text: sentences(60, "long")}) // about four minutes
	blocks = append(blocks, Block{Kind: Text, Break: true, Text: "After a rule."})
	chunks := Chunks(blocks, "en", "marin")
	if chunks[0].Kind != Title || chunks[0].Text != "The title" || chunks[1].Kind != Heading || chunks[1].Text != "A heading" {
		t.Fatalf("the title and the heading are not chunks of their own: %+v", chunks[:2])
	}
	last := chunks[len(chunks)-1]
	if !last.Break || last.Text != "After a rule." {
		t.Errorf("the rule does not begin a chunk: %+v", last)
	}
	body := chunks[2 : len(chunks)-1]
	for i, c := range body {
		s := Seconds(c.Text)
		if s > chunkMost {
			t.Errorf("chunk %d is %.0f s, over %v", i, s, chunkMost)
		}
		// Only the chunk before the long paragraph may be short.
		if s < chunkEnough/2 && !strings.HasPrefix(body[i+1].Text, "Sentence 0 says long") {
			t.Errorf("chunk %d is only %.0f s: %q", i, s, Lead(c.Text))
		}
		if !strings.HasSuffix(c.Text, ".") {
			t.Errorf("chunk %d does not end at a sentence: %q", i, c.Text[max(0, len(c.Text)-30):])
		}
		if c.ID != ChunkID("en", "marin", c.Text) {
			t.Errorf("chunk %d has ID %s", i, c.ID)
		}
	}
	// No text is lost or added.
	var all []string
	for _, c := range chunks {
		all = append(all, strings.Fields(c.Text)...)
	}
	var want []string
	for _, b := range blocks {
		want = append(want, strings.Fields(b.Text)...)
	}
	if strings.Join(all, " ") != strings.Join(want, " ") {
		t.Error("the chunks do not hold the text of the blocks")
	}
}

func TestAnEditChangesOnlyTheChunksNearIt(t *testing.T) {
	var blocks []Block
	for i := range 30 {
		blocks = append(blocks, Block{Kind: Text, Text: sentences(2+i%3, fmt.Sprint("w", i))})
	}
	before := Chunks(blocks, "en", "marin")
	blocks[15].Text += " One more sentence."
	after := Chunks(blocks, "en", "marin")
	old := map[string]bool{}
	for _, c := range before {
		old[c.ID] = true
	}
	changed := 0
	for _, c := range after {
		if !old[c.ID] {
			changed++
		}
	}
	if changed == 0 || changed > 2 {
		t.Errorf("an edit to one paragraph changed %d of %d chunks", changed, len(after))
	}
}

func TestChunkIDs(t *testing.T) {
	a := ChunkID("en", "marin", "text")
	if len(a) != 24 {
		t.Errorf("ID %q is not 24 hex digits", a)
	}
	for _, b := range []string{ChunkID("zh", "marin", "text"), ChunkID("en", "cedar", "text"), ChunkID("en", "marin", "text.")} {
		if a == b {
			t.Errorf("two chunks share the ID %s", a)
		}
	}
}

func TestSplitCutsAtSentencesEvenly(t *testing.T) {
	zh := strings.Repeat("这是一个中文的句子，它有一些字。", 60) // about 160 seconds
	pieces := split(zh)
	if len(pieces) != 2 {
		t.Fatalf("%d pieces", len(pieces))
	}
	a, b := utf8.RuneCountInString(pieces[0]), utf8.RuneCountInString(pieces[1])
	if a != b || !strings.HasSuffix(pieces[0], "。") {
		t.Errorf("pieces of %d and %d characters, the first ending %q", a, b, pieces[0][len(pieces[0])-3:])
	}
	// Abbreviations and initials end no sentence.
	text := "Dr. Smith, e.g. in J. R. R. Tolkien et al. said so."
	cuts := cut(text, sentenceEnd)
	if len(cuts) != 1 {
		t.Errorf("cut at an abbreviation: %q", cuts)
	}
	// A text with no sentence end is cut at words.
	words := strings.Repeat("word ", 400)
	for _, p := range split(words) {
		if Seconds(p) > chunkMost || strings.HasPrefix(p, "ord") {
			t.Errorf("a piece of %.0f s: %q", Seconds(p), Lead(p))
		}
	}
}

func TestSeconds(t *testing.T) {
	if s := Seconds(strings.Repeat("a", 129)); s < 9.9 || s > 10.1 {
		t.Errorf("129 Latin characters are %.2f s", s)
	}
	if s := Seconds(strings.Repeat("中", 58)); s < 9.9 || s > 10.1 {
		t.Errorf("58 Chinese characters are %.2f s", s)
	}
}
