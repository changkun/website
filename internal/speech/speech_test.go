// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestKey(t *testing.T) {
	for path, want := range map[string]string{
		"/posts/more-is-not-new/":     "posts--more-is-not-new",
		"/ideas/ai-safety-stability/": "ideas--ai-safety-stability",
		"/about/":                     "about",
	} {
		if got := Key(path); got != want {
			t.Errorf("Key(%q) = %q, want %q", path, got, want)
		}
	}
	for _, path := range []string{"/posts/Go-in-1-Hour/", "/posts/博客十年/", "/", "/posts/a.b/"} {
		got := Key(path)
		if !served.MatchString(got+".en.json") || len(got) != len("p-")+16 {
			t.Errorf("Key(%q) = %q, want a hashed key", path, got)
		}
	}
}

func TestInScope(t *testing.T) {
	if InScope(time.Date(2025, 12, 31, 23, 0, 0, 0, time.UTC)) {
		t.Error("a page of 2025 is in scope")
	}
	if !InScope(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Error("a page of 1 January 2026 is not in scope")
	}
}

func TestHandler(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("posts--x.en.json", `{"path":"/posts/x/"}`)
	write("posts--x.en.0123456789ab.mp3", "\xff\xf3audio")
	write("clips/abc.mp3", "clip")
	h := Handler(dir)

	for _, tc := range []struct {
		path, method string
		code         int
		typ, cache   string
	}{
		{"/blog/audio/posts--x.en.json", "GET", 200, "application/json; charset=utf-8", "no-cache"},
		{"/blog/audio/posts--x.en.0123456789ab.mp3", "GET", 200, "audio/mpeg", "public, max-age=31536000, immutable"},
		{"/blog/audio/posts--x.en.0123456789ab.mp3", "HEAD", 200, "audio/mpeg", "public, max-age=31536000, immutable"},
		{"/blog/audio/posts--x.zh.json", "GET", 404, "", ""},
		{"/blog/audio/clips/abc.mp3", "GET", 404, "", ""},
		{"/blog/audio/../x.en.json", "GET", 404, "", ""},
		{"/blog/audio/posts--x.en.json", "POST", 405, "", ""},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.code {
			t.Errorf("%s %s: %d, want %d", tc.method, tc.path, w.Code, tc.code)
			continue
		}
		if tc.code != 200 {
			continue
		}
		if got := w.Header().Get("Content-Type"); got != tc.typ {
			t.Errorf("%s %s: Content-Type %q, want %q", tc.method, tc.path, got, tc.typ)
		}
		if got := w.Header().Get("Cache-Control"); got != tc.cache {
			t.Errorf("%s %s: Cache-Control %q, want %q", tc.method, tc.path, got, tc.cache)
		}
	}

	// Seeking in the audio asks for ranges.
	r := httptest.NewRequest("GET", "/blog/audio/posts--x.en.0123456789ab.mp3", nil)
	r.Header.Set("Range", "bytes=2-")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusPartialContent || w.Body.String() != "audio" {
		t.Errorf("range: %d %q, want 206 %q", w.Code, w.Body.String(), "audio")
	}
}
