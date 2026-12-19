// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var quiet = log.New(io.Discard, "", 0)

// samplePage is a page in both languages, long enough for a few chunks.
func samplePage(path string) Page {
	var en, zh string
	for i := range 4 {
		en += "<p>" + sentences(8, fmt.Sprint("word", i)) + "</p>\n"
		zh += fmt.Sprintf("<p>第%d段。", i) + strings.Repeat("这是一个中文的句子，它有一些字。", 20) + "</p>\n"
	}
	return Page{
		Path: path, Title: "A page", TitleZh: "一页",
		Date:    time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		Content: `<div class="lang-en"><h2>Part</h2>` + en + `</div><div class="lang-zh"><h2>部分</h2>` + zh + `</div>`,
	}
}

// script is a stand-in voice whose sessions say what say makes of a text;
// it counts the sessions and the texts it was given.
type script struct {
	say func(text string, n int) (string, error)

	mu       sync.Mutex
	sessions int
	said     []string
}

func (s *script) Voice() string { return "stand-in" }

func (s *script) Open(ctx context.Context, lang string) (Session, error) {
	s.mu.Lock()
	s.sessions++
	s.mu.Unlock()
	return scriptSession{s}, nil
}

type scriptSession struct{ s *script }

func (ss scriptSession) Say(ctx context.Context, text string) (Said, error) {
	s := ss.s
	s.mu.Lock()
	s.said = append(s.said, text)
	n := len(s.said)
	s.mu.Unlock()
	// A tenth of the stand-in's audio is enough here.
	said := Said{PCM: make([]byte, 2*int(Seconds(text)*Rate/10)), Transcript: text, Usage: Usage{InText: 10, OutAudio: 20}}
	var err error
	if s.say != nil {
		said.Transcript, err = s.say(text, n)
	}
	return said, err
}

func (scriptSession) Close() {}

func TestMakeJoinsAPage(t *testing.T) {
	dir := t.TempDir()
	m := NewMaker(dir, &script{}, FakeEncoder{}, quiet)
	p := samplePage("/posts/x/")
	res, err := m.Make(context.Background(), p, "en", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Joined || res.Made != res.Chunks || res.Chunks < 4 {
		t.Fatalf("Make = %+v", res)
	}
	mf := m.store.manifest(p.Path, "en")
	if mf == nil || mf.Path != p.Path || mf.Lang != "en" || mf.Voice != "stand-in" || len(mf.Chunks) != res.Chunks {
		t.Fatalf("manifest %+v", mf)
	}
	if !regexp.MustCompile(`^posts--x\.en\.[0-9a-f]{12}\.mp3$`).MatchString(mf.Audio) {
		t.Errorf("the audio is named %s", mf.Audio)
	}
	data, err := os.ReadFile(filepath.Join(dir, mf.Audio))
	if err != nil {
		t.Fatal(err)
	}
	d, err := Duration(data)
	if err != nil || d-mf.Duration > 0.001 || mf.Duration-d > 0.001 {
		t.Errorf("the audio plays %v s, the manifest says %v (%v)", d, mf.Duration, err)
	}
	// The marks follow one another, a pause apart, and the title's is the
	// first, followed by the longest pause.
	chunks := m.Plan(p, "en")
	for i, c := range mf.Chunks {
		if c.Lead != Lead(chunks[i].Text) {
			t.Errorf("mark %d leads %q", i, c.Lead)
		}
		if i == 0 {
			continue
		}
		gap := c.Start - (mf.Chunks[i-1].Start + mf.Chunks[i-1].Duration)
		want := float64(pause(chunks[i-1], chunks[i])) / 1000
		if gap < want-0.03 || gap > want+0.03 {
			t.Errorf("mark %d begins %.3f s after the one before, want about %.3f", i, gap, want)
		}
	}

	// Nothing changed: nothing is made or joined.
	again, err := m.Make(context.Background(), p, "en", nil)
	if err != nil || again.Joined || again.Made != 0 {
		t.Errorf("Make again = %+v, %v", again, err)
	}
}

func TestAnEditRemakesItsChunksAndKeepsThePreviousAudio(t *testing.T) {
	dir := t.TempDir()
	voice := &script{}
	m := NewMaker(dir, voice, FakeEncoder{}, quiet)
	ctx := context.Background()
	p := samplePage("/posts/x/")
	var names []string
	for i := range 3 {
		res, err := m.Make(ctx, p, "en", nil)
		if err != nil {
			t.Fatal(err)
		}
		if i > 0 && (res.Made == 0 || res.Made > 2) {
			t.Errorf("edit %d made %d of %d chunks anew", i, res.Made, res.Chunks)
		}
		names = append(names, m.store.manifest(p.Path, "en").Audio)
		p.Content = strings.Replace(p.Content, "</p>", fmt.Sprintf(" Edit %d.</p>", i), 1)
	}
	var have []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".mp3") {
			have = append(have, e.Name())
		}
	}
	slices.Sort(have)
	want := []string{names[1], names[2]}
	slices.Sort(want)
	if !slices.Equal(have, want) {
		t.Errorf("the folder holds %q, want the last two, %q", have, want)
	}
}

func TestAChunkSaidWrongIsTriedAgainInAFreshSession(t *testing.T) {
	dir := t.TempDir()
	voice := &script{say: func(text string, n int) (string, error) {
		if n == 2 { // the second request strays once
			return "Sure! Here is a summary of the passage.", nil
		}
		return text, nil
	}}
	m := NewMaker(dir, voice, FakeEncoder{}, quiet)
	res, err := m.Make(context.Background(), samplePage("/posts/x/"), "en", nil)
	if err != nil || !res.Joined {
		t.Fatalf("Make = %+v, %v", res, err)
	}
	if voice.sessions != 2 || voice.said[1] != voice.said[2] {
		t.Errorf("%d sessions; the chunk said wrong was not asked for again", voice.sessions)
	}
}

func TestAChunkThatKeepsStrayingFailsThePage(t *testing.T) {
	dir := t.TempDir()
	voice := &script{say: func(text string, n int) (string, error) {
		if strings.HasPrefix(text, "Sentence 0") {
			return "Sentence zero. " + text[:len(text)/2], nil
		}
		return text, nil
	}}
	m := NewMaker(dir, voice, FakeEncoder{}, quiet)
	p := samplePage("/posts/x/")
	_, err := m.Make(context.Background(), p, "en", nil)
	if err == nil || !strings.Contains(err.Error(), "not spoken as written") {
		t.Fatalf("Make: %v", err)
	}
	// The first try is in the page's session, each try after in one of
	// its own.
	if voice.sessions != attempts {
		t.Errorf("%d sessions, want %d", voice.sessions, attempts)
	}
	if mf := m.store.manifest(p.Path, "en"); mf != nil {
		t.Errorf("a page with a chunk said wrong was joined: %+v", mf)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".mp3") {
			t.Errorf("audio %s was written", e.Name())
		}
	}
}

func TestARefusalStopsAtOnce(t *testing.T) {
	voice := &script{say: func(string, int) (string, error) { return "", fmt.Errorf("%w: invalid_api_key", errStop) }}
	m := NewMaker(t.TempDir(), voice, FakeEncoder{}, quiet)
	_, err := m.Make(context.Background(), samplePage("/posts/x/"), "zh", nil)
	if !errors.Is(err, errStop) || len(voice.said) != 1 {
		t.Errorf("Make: %v, after %d requests", err, len(voice.said))
	}
}

// allowance is a Spender of a fixed number of characters.
type allowance struct{ left, limit int }

func (a *allowance) Left() int  { return a.left }
func (a *allowance) Limit() int { return a.limit }
func (a *allowance) Spend(n int) bool {
	if n > a.left {
		return false
	}
	a.left -= n
	return true
}

func TestMakeKeepsToTheBudget(t *testing.T) {
	p := samplePage("/posts/x/")
	voice := &script{}
	m := NewMaker(t.TempDir(), voice, FakeEncoder{}, quiet)
	need := Chars(m.Plan(p, "en"))

	// A page that does not fit in what is left waits for the next day.
	a := &allowance{left: need - 1, limit: need * 10}
	if _, err := m.Make(context.Background(), p, "en", a); !errors.Is(err, ErrBudget) || len(voice.said) != 0 {
		t.Errorf("Make: %v, after %d requests", err, len(voice.said))
	}
	// A page longer than a day's budget is made chunk by chunk, a day at a
	// time.
	a = &allowance{left: need / 2, limit: need / 2}
	res, err := m.Make(context.Background(), p, "en", a)
	if !errors.Is(err, ErrBudget) || res.Made == 0 || res.Made == res.Chunks {
		t.Errorf("Make = %+v, %v", res, err)
	}
	for day := 2; ; day++ {
		a.left = a.limit
		res, err := m.Make(context.Background(), p, "en", a)
		if err == nil && res.Joined {
			break
		}
		if !errors.Is(err, ErrBudget) || day > 4 {
			t.Fatalf("Make on day %d = %+v, %v", day, res, err)
		}
	}
	if len(voice.said) != len(m.Plan(p, "en")) {
		t.Errorf("%d requests for %d chunks", len(voice.said), len(m.Plan(p, "en")))
	}
}

func TestCompare(t *testing.T) {
	keep := func(text, said string) bool {
		missed, added := compare(text, said)
		return missed <= maxMissed && added <= maxAdded
	}
	for _, c := range []struct{ text, said string }{
		{"Hello, world.", "hello world"},
		{"你好，世界。", "你好世界"},
		{"It costs $5, she said.", "It costs $5 she said"},
		// Symbols read out in words, as the voice did on 2026-12-19, in a
		// chunk of the shortest length, 600 characters.
		{sentences(9, "word") + " Each round commits with probability at least t_b/n − p_t. When n ≥ 3f, the leader is honest.",
			sentences(9, "word") + " Each round commits with probability at least t_b over n minus p_t. When n is at least 3f, the leader is honest."},
		{sentences(9, "word") + " Accuracy rose from 25% to over 55% as documents grew from 10¹ to 10⁴.",
			sentences(9, "word") + " Accuracy rose from 25 percent to over 55 percent as documents grew from 10 to the 1 to 10 to the 4."},
		{sentences(4, "word"), "Sure! " + sentences(4, "word")},
	} {
		if !keep(c.text, c.said) {
			missed, added := compare(c.text, c.said)
			t.Errorf("compare(%q, %q) = %v left out, %v added; want it kept", c.text, c.said, missed, added)
		}
	}
	for _, c := range []struct{ what, text, said string }{
		{"half left out", sentences(4, "word"), sentences(2, "word")},
		{"a sentence left out", sentences(8, "word"), sentences(7, "word")},
		{"ran on past its text", sentences(4, "word"), sentences(4, "word") + sentences(4, "more")},
		{"something else", sentences(4, "word"), sentences(4, "other")},
		{"nothing to say", "", "hello"},
	} {
		if keep(c.text, c.said) {
			missed, added := compare(c.text, c.said)
			t.Errorf("%s: %v left out, %v added; want it refused", c.what, missed, added)
		}
	}
}
