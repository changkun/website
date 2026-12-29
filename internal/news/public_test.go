// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// openPages are the pages that anyone may read.
var openPages = []string{"", "week", "e/2026-12-29", "e/2026-W52", "past"}

// publicService has a list from two sources, a and b. All that comes from a
// has "secret" in it: its name, its items' titles, addresses and summaries,
// and the summary of the list. Both have the item "Golang maps".
func publicService(t *testing.T) *Service {
	web := newsWeb()
	web.pages["a.example/feed"] = rss("A", "Golang secret notes | https://a.example/secret1 | 3", "Golang maps of all the worlds | https://b.example/maps | 20")
	web.pages["a.example/secret1"] = web.pages["a.example/1"]
	web.pages["b.example/feed"] = rss("B", "Golang maps of all the worlds | https://b.example/maps | 20", `Golang talk | https://b.example/2 | 6 | <enclosure url="https://b.example/2.mp3" type="audio/mpeg"/>`, "Golang pictured | https://b.example/3 | 7")
	web.pages["b.example/3"] = `<meta property="og:image" content="https://a.example/1.png"><p>x</p>`
	c := rankConfig()
	c.Sources[0].Name = "Secret letters"
	c.Daily.PerSource = 3 // the item that both have counts for whichever was read first
	s := testService(t, web, c)
	s.model = (&fakeModel{
		brief: `{"points":[{"text":"A secret came out.","items":[1]},{"text":"It says nothing of the item it rests on.","items":[2]}]}`,
		rate: func(q question) string {
			line := "An open line."
			if strings.Contains(q.Title, "secret") {
				line = "The secret line."
			}
			return rated(q, "go", 0.8, 0.7, line)
		},
	}).model(t, s)
	s.step(t.Context())
	if e := s.edition("2026-12-29"); e == nil || len(e.Items) != 4 || e.ByWords {
		t.Fatalf("the list: %+v", e)
	}
	return s
}

func openPage(t *testing.T, s *Service, page string, owner bool) string {
	t.Helper()
	w := visit(Handler(s), "GET", "/news/"+page, nil, owner)
	if w.Code != http.StatusOK {
		t.Fatalf("/news/%s: %d", page, w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("/news/%s may be kept by a cache: %s", page, got)
	}
	return w.Body.String()
}

func thumbs(body string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`src="(/news/thumb/[^"]+)"`).FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestPublicList checks what someone who is not logged in reads, and that
// none of it is about the owner.
func TestPublicList(t *testing.T) {
	s := publicService(t)
	s.marks[s.edition("2026-12-29").Items[0].Item.ID] = &mark{Saved: testNow}
	s.mu.Lock()
	s.doing, s.failed = "Reading Secret things", "a secret failure"
	s.mu.Unlock()
	body := openPage(t, s, "", false)
	for _, want := range []string{"Golang secret notes", "Golang talk", "Secret letters", "An open line.", "A secret came out.", "4 items, made at", `href="/login?next=%2fnews%2f"`, `src="https://b.example/2.mp3"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page has no %s", want)
		}
	}
	for _, page := range openPages {
		body := openPage(t, s, page, false)
		for _, bad := range []string{"<form", "left-out", "/news/saved", "/news/sources", "/news/settings", "is-saved", "Why ", "progress", "your topics", "golang, compiler", "Rated by", "Reading Secret things", "secret failure"} {
			if strings.Contains(body, bad) {
				t.Errorf("/news/%s has %s", page, bad)
			}
		}
	}
	if w := visit(Handler(s), "GET", "/news/status", nil, false); strings.Contains(w.Body.String(), "ecret") || !strings.Contains(w.Body.String(), "2026-12-29@") {
		t.Errorf("the status: %s", w.Body)
	}
	pics := thumbs(body)
	if len(pics) != 2 {
		t.Fatalf("pictures: %v", pics)
	}
	for _, p := range pics {
		if w := visit(Handler(s), "GET", p, nil, false); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	for _, page := range []string{"e/2026-01-01", "e/..%2fconfig", "e/x"} {
		if w := visit(Handler(s), "GET", "/news/"+page, nil, false); w.Code != http.StatusNotFound {
			t.Errorf("/news/%s: %d", page, w.Code)
		}
	}
}

// TestPrivateSource checks that nothing of a private source is on a public
// page, from the moment it is made private, and all of it on the owner's.
func TestPrivateSource(t *testing.T) {
	s := publicService(t)
	h := Handler(s)
	src := s.cfg.Sources[0].ID
	secret := thumbs(openPage(t, s, "", false))
	secret = slices.DeleteFunc(secret, func(p string) bool { return !strings.Contains(p, hash("a.example/secret1")) })
	if len(secret) != 1 {
		t.Fatalf("its picture is not public before: %v", secret)
	}
	hidden := func(when string, private bool) {
		t.Helper()
		for _, page := range openPages {
			body := openPage(t, s, page, false)
			if strings.Contains(strings.ToLower(body), "secret") == private {
				t.Errorf("%s: /news/%s: the private source is on it: %t", when, page, !private && page != "past")
			}
			if private && (strings.Contains(body, "of all the worlds") || strings.Contains(body, "It says nothing")) {
				t.Errorf("%s: /news/%s has an item that the private source has too, or the summary", when, page)
			}
			if page != "past" && !strings.Contains(body, "Golang talk") {
				t.Errorf("%s: /news/%s lost the public items", when, page)
			}
			if private && page != "past" && !strings.Contains(body, "2 items") {
				t.Errorf("%s: /news/%s has the wrong count", when, page)
			}
			if page != "past" && !strings.Contains(openPage(t, s, page, true), "Golang secret notes") {
				t.Errorf("%s: the owner's /news/%s has no private item", when, page)
			}
		}
		if w := visit(h, "GET", secret[0], nil, false); (w.Code == http.StatusNotFound) != private {
			t.Errorf("%s: its picture: %d", when, w.Code)
		}
		if w := visit(h, "GET", secret[0], nil, true); w.Code != http.StatusOK {
			t.Errorf("%s: its picture for the owner: %d", when, w.Code)
		}
	}
	set := func(form url.Values) {
		t.Helper()
		if w := visit(h, "POST", "/news/sources/"+src, form, true); w.Code != http.StatusSeeOther {
			t.Fatalf("changing the source: %d", w.Code)
		}
	}
	set(url.Values{"edit": {"1"}, "private": {"on"}})
	hidden("made private", true)
	if !strings.Contains(string(s.current().encode()), "private: true") {
		t.Error("config.yaml does not say so")
	}
	if body := openPage(t, s, "sources", true); strings.Count(body, `name="private" checked`) != 1 {
		t.Error("the Sources page does not show it")
	}
	set(url.Values{"trust": {"0.4"}}) // a form without the box
	hidden("after another change", true)
	set(url.Values{"do": {"off"}})
	hidden("turned off", true)
	set(url.Values{"do": {"remove"}})
	hidden("removed", true)
}

// TestPrivateByHand edits config.yaml, also so that it cannot be read.
func TestPrivateByHand(t *testing.T) {
	s := publicService(t)
	raw, _ := os.ReadFile(s.path("config.yaml"))
	write := func(text string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(s.path("config.yaml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(s.path("config.yaml"), at, at)
	}
	if !strings.Contains(openPage(t, s, "", false), "secret") {
		t.Fatal("it is private before")
	}
	private := strings.Replace(string(raw), "name: Secret letters", "name: Secret letters\n    private: true", 1)
	write(private, testNow.Add(time.Hour))
	if body := openPage(t, s, "", false); strings.Contains(body, "secret") || !strings.Contains(body, "Golang talk") {
		t.Error("the edited file is not used")
	}
	// Started with a file that cannot be used, the service does not know what
	// is private.
	write(strings.Replace(private, "timezone:", "timezoned:", 1), testNow.Add(2*time.Hour))
	again := &Service{dir: s.dir, owner: s.owner, log: s.log, web: s.web, now: s.now}
	if err := again.load(); err != nil {
		t.Fatal(err)
	}
	if w := visit(Handler(again), "GET", "/news/", nil, false); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "Golang") {
		t.Errorf("with a broken file: %d", w.Code)
	}
}

// TestPublicListMadeAgain checks that a visitor gets a list that was made
// again, not the one in memory, and that memory does not grow without end.
func TestPublicListMadeAgain(t *testing.T) {
	s := publicService(t)
	openPage(t, s, "", false)
	e := s.edition("2026-12-29")
	e.Items[0].Item.Title = "Golang anew"
	s.save("editions/2026-12-29.json", e)
	at := testNow.Add(time.Hour)
	os.Chtimes(s.path("editions/2026-12-29.json"), at, at)
	if !strings.Contains(openPage(t, s, "", false), "Golang anew") {
		t.Error("the old list is shown")
	}
	for i := range maxShown + 5 {
		e.ID = fmt.Sprintf("2025-01-%02d", i%28+1)
		if i >= 28 {
			e.ID = fmt.Sprintf("2025-02-%02d", i-27)
		}
		s.save("editions/"+e.ID+".json", e)
		s.publicList(e.ID)
	}
	if len(s.shown) > maxShown {
		t.Errorf("%d lists in memory", len(s.shown))
	}
}

// TestPublicThumb checks that a visitor gets only pictures of a public list,
// and cannot make the server fetch one.
func TestPublicThumb(t *testing.T) {
	s := publicService(t)
	h, web := Handler(s), s.web.client.Transport.(*fakeWeb)
	id := hash("b.example/3")
	if w := visit(h, "GET", "/news/thumb/"+id+"?e=2026-12-29", nil, false); w.Code != http.StatusOK {
		t.Fatalf("the picture: %d", w.Code)
	}
	for _, bad := range []string{id, id + "?e=2026-12-28", id + "?e=../config", "000000000000?e=2026-12-29", "..%2fconfig?e=2026-12-29"} {
		if w := visit(h, "GET", "/news/thumb/"+bad, nil, false); w.Code != http.StatusNotFound {
			t.Errorf("thumb/%s: %d", bad, w.Code)
		}
	}
	os.Remove(s.thumbPath(id))
	before := len(web.asked)
	if w := visit(h, "GET", "/news/thumb/"+id+"?e=2026-12-29", nil, false); w.Code != http.StatusNotFound || len(web.asked) != before {
		t.Errorf("a picture that is not stored: %d, %d requests", w.Code, len(web.asked)-before)
	}
}

// TestPublicByWords checks a list made without a model, whose summary is made
// of the topics' names.
func TestPublicByWords(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	if body := openPage(t, s, "", false); !strings.Contains(body, "not made yet") {
		t.Error("nothing says that there is no list yet")
	}
	s.step(t.Context())
	if !strings.Contains(openPage(t, s, "", true), "Go (") {
		t.Fatal("the owner's page has no summary")
	}
	if body := openPage(t, s, "", false); strings.Contains(body, "Go (") || strings.Contains(body, "class=\"brief\"") || !strings.Contains(body, "Compiler talk") {
		t.Error("the topics are on the public page")
	}
}
