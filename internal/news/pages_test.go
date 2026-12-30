// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// visit asks a handler for a page as the owner, who is on this machine, or
// as someone else.
func visit(h http.Handler, method, target string, form url.Values, owner bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
	r.Host, r.RemoteAddr = "localhost", "127.0.0.1:9999"
	if !owner {
		r.Host, r.RemoteAddr = "changkun.de", "203.0.113.9:9999"
	}
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// TestOwnerOnly checks that no page but the lists and the assets answers
// anyone else, and that nothing they send is done. See TestPublicList for
// what they get of the lists.
func TestOwnerOnly(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	s.step(t.Context())
	h := Handler(s)
	id := s.edition("2026-12-29").Items[0].Item.ID
	for _, p := range []string{"e/2026-12-29/left-out", "saved", "sources", "sources/find?q=x", "settings", "settings/file"} {
		if w := visit(h, "GET", "/news/"+p, nil, true); w.Code != http.StatusOK {
			t.Errorf("GET %s by the owner: %d", p, w.Code)
		}
		w := visit(h, "GET", "/news/"+p, nil, false)
		if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/login?next=%2Fnews%2F") {
			t.Errorf("GET %s by someone else: %d %s", p, w.Code, w.Header().Get("Location"))
		}
	}
	before := string(s.cfg.encode())
	for _, p := range []string{"e/2026-12-29/again", "mark/" + id, "sources", "sources/" + s.cfg.Sources[0].ID, "settings", "settings/try", "settings/votes", "settings/file"} {
		if w := visit(h, "POST", "/news/"+p, url.Values{"do": {"remove"}}, false); w.Code != http.StatusForbidden {
			t.Errorf("POST %s by someone else: %d", p, w.Code)
		}
	}
	if string(s.cfg.encode()) != before || len(s.marks) > 0 {
		t.Error("someone else changed something")
	}
	if w := visit(h, "GET", "/news/assets/news.css", nil, false); w.Code != http.StatusOK {
		t.Errorf("the stylesheet: %d", w.Code)
	}
	// A form on another site, sent by the owner's browser.
	r := httptest.NewRequest("POST", "/news/sources/"+s.cfg.Sources[0].ID, strings.NewReader("do=remove"))
	r.Host, r.RemoteAddr = "localhost", "127.0.0.1:9999"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || string(s.cfg.encode()) != before {
		t.Errorf("a form of another site: %d", w.Code)
	}
}

// TestPagesEscape puts markup and scripts where feeds could.
func TestPagesEscape(t *testing.T) {
	web := newsWeb()
	web.pages["a.example/feed"] = rss("A", `Golang &lt;script&gt;alert(1)&lt;/script&gt; | javascript:alert(2) | 3`, `Golang &lt;img src=x onerror=alert(3)&gt; "x | https://a.example/%22onclick=alert(4) | 3 | <enclosure url="javascript:alert(5)" type="audio/mpeg"/>`)
	s := testService(t, web, rankConfig())
	s.step(t.Context())
	h := Handler(s)
	for _, p := range []string{"", "e/2026-12-29/left-out", "settings", "sources"} {
		w := visit(h, "GET", "/news/"+p, nil, true)
		body := w.Body.String()
		for _, bad := range []string{"<script>alert", "<img src=x", `href="javascript:`, `src="javascript:`} {
			if strings.Contains(body, bad) {
				t.Errorf("/news/%s has %s", p, bad)
			}
		}
		if c := w.Header().Get("Content-Security-Policy"); !strings.Contains(c, "script-src 'self';") || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Errorf("/news/%s: headers %v", p, w.Header())
		}
		if regexp.MustCompile(`<script>|\son\w+=|\sstyle=`).MatchString(body) {
			t.Errorf("/news/%s has a script or a style the policy refuses", p)
		}
	}
}

// formOf returns the values that the Settings page's form would send.
func formOf(c *Config) url.Values {
	f := url.Values{"version": {hash(string(c.encode()))}, "timezone": {c.Timezone}, "language": {c.Language},
		"w.relevance": {"40"}, "w.depth": {"30"}, "w.trust": {"20"}, "w.crowd": {"10"},
		"daily.at": {c.Daily.At}, "daily.size": {"5"}, "daily.per_source": {"2"}, "daily.outside": {"1"}, "daily.media": {"0"},
		"weekly.day": {c.Weekly.Day}, "weekly.size": {"5"}, "weekly.per_source": {"2"}, "weekly.outside": {"1"}, "weekly.media": {"0"},
		"k.article": {"1"}, "k.video": {"1"}, "k.audio": {"1"}, "k.paper": {"1"}, "k.pictures": {"0.5"}, "block": {strings.Join(c.Block, "\r\n")}}
	for _, t := range c.Topics {
		f.Add("t.id", t.ID)
		f.Add("t.name", t.Name)
		f.Add("t.about", t.About)
		f.Add("t.weight", strconv.FormatFloat(t.Weight, 'f', -1, 64))
	}
	return f
}

func TestSettings(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	s.step(t.Context())
	h := Handler(s)

	// The preview shows the change and keeps nothing.
	f := formOf(s.cfg)
	f["t.weight"][0] = "0"
	before := string(s.cfg.encode())
	w := visit(h, "POST", "/news/settings/try", f, true)
	if body := w.Body.String(); w.Code != http.StatusOK || !strings.Contains(body, "Gone: ") || strings.Contains(body, "<html") {
		t.Errorf("the preview: %d %s", w.Code, body)
	}
	if string(s.cfg.encode()) != before {
		t.Error("the preview changed the settings")
	}

	// A topic that the model has not rated by yet.
	s.model = &model{log: s.log}
	for _, it := range s.items {
		it.Label = &label{Asked: s.cfg.asked(), Depth: 0.5}
	}
	f = formOf(s.cfg)
	f.Add("t.id", "")
	f.Add("t.name", "Food")
	f.Add("t.about", "rice, cooking")
	f.Add("t.weight", "1")
	if body := visit(h, "POST", "/news/settings/try", f, true).Body.String(); !strings.Contains(body, "<strong>Food</strong>: matched by words") || !strings.Contains(body, `<span class="move new">new</span>`) || !strings.Contains(body, "Cooking rice") {
		t.Errorf("a new topic in the preview: %s", body)
	}
	s.model = nil

	// Saving: a topic emptied, one added, one changed.
	f = formOf(s.cfg)
	f["t.name"][1] = ""
	f.Add("t.id", "")
	f.Add("t.name", "Cooking")
	f.Add("t.about", "rice")
	f.Add("t.weight", "0.9")
	f.Set("block", "ad\r\n\r\nad\r\n")
	if w := visit(h, "POST", "/news/settings", f, true); w.Code != http.StatusSeeOther {
		t.Fatalf("saving: %d %s", w.Code, w.Body)
	}
	c := s.current()
	if len(c.Topics) != 2 || c.Topics[0].ID != "go" || c.Topics[1].Name != "Cooking" || c.Topics[1].ID == "" || len(c.Block) != 1 || len(c.Sources) != 3 || c.Kinds.Pictures != 0.5 {
		t.Errorf("saved %+v, block %q", c.Topics, c.Block)
	}

	// The same form again is based on settings that are gone.
	if w := visit(h, "POST", "/news/settings", f, true); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "changed elsewhere") {
		t.Errorf("a form from before: %d", w.Code)
	}
	f = formOf(s.current())
	f.Set("timezone", "Mars")
	if w := visit(h, "POST", "/news/settings", f, true); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not a time zone") || !strings.Contains(w.Body.String(), `value="Mars"`) {
		t.Errorf("a wrong time zone: %d", w.Code)
	}

	// The file: a mistake is shown and not saved.
	if w := visit(h, "POST", "/news/settings/file", url.Values{"file": {"topcis: []"}}, true); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "topcis") {
		t.Errorf("a mistake in the file: %d", w.Code)
	}
	if err := os.WriteFile(s.path("config.yaml"), []byte("timezone: Nowhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(s.path("config.yaml"), testNow, testNow)
	if w := visit(h, "GET", "/news/", nil, true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "config.yaml cannot be used") {
		t.Errorf("a file broken by hand: %d", w.Code)
	}
	if w := visit(h, "POST", "/news/sources", url.Values{"url": {"https://n.example/feed"}, "kind": {"feed"}}, true); w.Code != http.StatusBadRequest {
		t.Errorf("a change on top of a broken file: %d", w.Code)
	}
}

func TestSourcePages(t *testing.T) {
	web := findWeb()
	s := testService(t, web, rankConfig())
	h := Handler(s)
	w := visit(h, "GET", "/news/sources/find?q="+url.QueryEscape("blog.example\nhttps://space.bilibili.com/123\nhttps://www.zhihu.com/hot"), nil, true)
	body := w.Body.String()
	for _, want := range []string{`value="https://blog.example/posts.xml"`, `value="rsshub:/bilibili/user/video/123"`, "视频", "not watched", "www.zhihu.com/people/:id/posts"} {
		if !strings.Contains(body, want) {
			t.Errorf("the answer has no %s", want)
		}
	}
	add := url.Values{"url": {"https://blog.example/posts.xml"}, "kind": {"feed"}, "name": {"Blog"}, "trust": {"0.9"}, "private": {"on"}, "discover": {"on"}, "site": {"javascript:alert(1)"}}
	if w := visit(h, "POST", "/news/sources", add, true); w.Code != http.StatusSeeOther {
		t.Fatalf("adding: %d %s", w.Code, w.Body)
	}
	if w := visit(h, "POST", "/news/sources", add, true); w.Code != http.StatusBadRequest {
		t.Errorf("adding twice: %d", w.Code)
	}
	for _, bad := range []url.Values{{"url": {"file:///etc/passwd"}, "kind": {"feed"}}, {"url": {"https://a.example/"}, "kind": {"apple"}}, {}} {
		if w := visit(h, "POST", "/news/sources", bad, true); w.Code != http.StatusBadRequest {
			t.Errorf("adding %v: %d", bad, w.Code)
		}
	}
	id := sourceID(&Source{Kind: kindFeed, URL: "https://blog.example/posts.xml"})
	if src := s.current().source(id); src == nil || src.Trust != 0.9 || src.Site != "" || !src.Private || !src.Discover {
		t.Fatalf("added %+v", src)
	}
	visit(h, "POST", "/news/sources/"+id, url.Values{"do": {"off"}, "trust": {"0.3"}, "name": {"New"}, "half_life": {"9"}, "edit": {"1"}, "always": {"on"}}, true)
	if src := s.current().source(id); !src.Off || !src.Always || src.Private || src.Discover || src.Trust != 0.3 || src.Name != "New" || src.HalfLife != 9 {
		t.Errorf("edited %+v", src)
	}
	visit(h, "POST", "/news/sources/"+id, url.Values{"trust": {"0.4"}}, true) // the slider alone
	if src := s.current().source(id); !src.Off || !src.Always || src.Trust != 0.4 || src.HalfLife != 9 {
		t.Errorf("after the slider %+v", src)
	}
	visit(h, "POST", "/news/sources/"+id, url.Values{"do": {"remove"}}, true)
	if s.current().source(id) != nil {
		t.Error("the source is still there")
	}
}

func TestMarks(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	s.step(t.Context())
	h := Handler(s)
	it := s.edition("2026-12-29").Items[0].Item
	mark := func(do, back string) *httptest.ResponseRecorder {
		return visit(h, "POST", "/news/mark/"+it.ID, url.Values{"do": {do}, "e": {"2026-12-29"}, "back": {back}}, true)
	}
	if w := mark("save", "https://evil.example/"); w.Header().Get("Location") != Prefix {
		t.Errorf("sent to %s", w.Header().Get("Location"))
	}
	mark("more", "/news/saved")
	if m := s.marks[it.ID]; m == nil || m.Saved.IsZero() || m.Vote != 1 {
		t.Fatalf("mark = %+v", m)
	}
	delete(s.items, it.ID) // it is forgotten one day; the mark has its own copy
	if w := visit(h, "GET", "/news/saved", nil, true); !strings.Contains(w.Body.String(), it.Title) {
		t.Error("the saved item is not on the page")
	}
	mark("more", "/news/") // takes the vote back
	mark("unsave", "/news/")
	if len(s.marks) != 0 {
		t.Errorf("marks = %+v", s.marks)
	}
	if w := visit(h, "POST", "/news/mark/000000000000", url.Values{"do": {"save"}}, true); w.Code != http.StatusNotFound {
		t.Errorf("an unknown item: %d", w.Code)
	}
}

func TestThumb(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	s.step(t.Context())
	h := Handler(s)
	id := s.edition("2026-12-29").Items[0].Item.ID
	w := visit(h, "GET", "/news/thumb/"+id, nil, true)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.Len() == 0 {
		t.Errorf("the picture: %d %s", w.Code, w.Header())
	}
	if err := s.fetchThumb(t.Context(), "aaaaaaaaaaaa", "https://proxy.example/?u="+url.QueryEscape("https://a.example/1.png")); err != nil {
		t.Errorf("a picture behind a feed's own proxy: %v", err)
	}
	os.WriteFile(s.path("private.jpg"), []byte("private"), 0o600)
	for _, bad := range []string{"000000000000", "..%2fprivate", "x"} {
		if w := visit(h, "GET", "/news/thumb/"+bad, nil, true); w.Code != http.StatusNotFound {
			t.Errorf("thumb/%s: %d", bad, w.Code)
		}
	}
}

// TestNotConfigured is a server without the news.
func TestNotConfigured(t *testing.T) {
	var s *Service
	s.Run(t.Context())
	if w := visit(Handler(s), "GET", "/news/", nil, true); w.Code != http.StatusServiceUnavailable {
		t.Errorf("got %d", w.Code)
	}
}

// TestFileChanged checks that the text of config.yaml does not replace what
// was changed since it was opened, unless the owner saves it again.
func TestFileChanged(t *testing.T) {
	s := testService(t, &fakeWeb{}, rankConfig())
	h := s.routes()
	was := regexp.MustCompile(`name="was" value="([^"]+)"`)
	open := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		m := was.FindStringSubmatch(w.Body.String())
		if m == nil {
			t.Fatal("the form does not say what the file was")
		}
		return m[1]
	}
	form := url.Values{"file": {string(s.current().encode())}, "was": {open(visit(h, "GET", "/news/settings/file", nil, true))}}
	if w := visit(h, "POST", "/news/sources", url.Values{"url": {"https://n.example/feed"}, "kind": {"feed"}, "name": {"N"}}, true); w.Code >= 400 {
		t.Fatalf("adding a source: %d", w.Code)
	}
	n := len(s.current().Sources)
	w := visit(h, "POST", "/news/settings/file", form, true)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "changed after you opened") || len(s.current().Sources) != n {
		t.Errorf("the source that was added is gone: %d", w.Code)
	}
	form.Set("was", open(w))
	if w := visit(h, "POST", "/news/settings/file", form, true); w.Code != http.StatusSeeOther || len(s.current().Sources) != n-1 {
		t.Errorf("saving again: %d", w.Code)
	}
}

// TestStatus checks that a page can tell when there is a newer list.
func TestStatus(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	now := testNow
	s.now = func() time.Time { return now }
	h := s.routes()
	lists := func() string {
		var v struct{ Doing, Lists string }
		if err := json.Unmarshal(visit(h, "GET", "/news/status", nil, true).Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v.Lists
	}
	if got := lists(); got != "" {
		t.Errorf("before there is a list: %q", got)
	}
	s.step(t.Context())
	first := lists()
	if !strings.Contains(first, "2026-12-29@") || !strings.Contains(visit(h, "GET", "/news/", nil, true).Body.String(), `data-lists="`+first+`"`) {
		t.Errorf("the page and the status differ: %q", first)
	}
	now = now.Add(2 * time.Hour)
	s.step(t.Context())
	if got := lists(); got != first {
		t.Errorf("reading the sources alone made the page stale: %q", got)
	}
	visit(h, "POST", "/news/e/2026-12-29/again", url.Values{}, true)
	time.Sleep(5 * time.Millisecond) // the files' times are compared
	s.step(t.Context())
	if got := lists(); got == first {
		t.Error("a list made again is not told apart")
	}
}
