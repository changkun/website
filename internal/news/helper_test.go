// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"changkun.de/x/website/internal/owner"
)

// fakeWeb answers for the whole web, and for RSSHub at the host hub.test, by
// address without the scheme. What it does not have is a 404.
type fakeWeb struct {
	mu    sync.Mutex
	pages map[string]string
	moved map[string]string
	codes map[string]int // what an address answers instead of its page
	asked []string
}

func (f *fakeWeb) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	addr := r.URL.Host + r.URL.RequestURI()
	f.asked = append(f.asked, addr)
	h := http.Header{}
	answer := func(code int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: code, Status: http.StatusText(code), Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}
	if to, ok := f.moved[addr]; ok {
		h.Set("Location", to)
		return answer(http.StatusFound, "")
	}
	if code := f.codes[addr]; code != 0 {
		return answer(code, "")
	}
	body, ok := f.pages[addr]
	if !ok {
		return answer(http.StatusNotFound, "")
	}
	switch t := strings.TrimSpace(body); {
	case strings.HasPrefix(t, "<?xml"), strings.HasPrefix(t, "<rss"):
		h.Set("Content-Type", "application/xml")
	case strings.HasPrefix(t, "{"), strings.HasPrefix(t, "["):
		h.Set("Content-Type", "application/json")
	case strings.HasPrefix(t, "\x89PNG"):
		h.Set("Content-Type", "image/png")
	default:
		h.Set("Content-Type", "text/html; charset=utf-8")
	}
	return answer(http.StatusOK, body)
}

func (f *fakeWeb) fetcher(hub bool) *fetcher {
	w := newFetcher("", true)
	if hub {
		w.hub = "http://hub.test"
	}
	w.client.Transport, w.hubClient.Transport = f, f
	return w
}

// testNow is a Tuesday, 09:00 in Berlin.
var testNow = time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)

// testService returns a service in an empty folder, with web as its web and
// a clock that stands still at testNow. Requests to it from this machine are
// the owner's.
func testService(t *testing.T, web *fakeWeb, c *Config) *Service {
	t.Helper()
	var out bytes.Buffer
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(out.String())
		}
	})
	s := &Service{dir: t.TempDir(), owner: &owner.Owner{Dev: true}, log: log.New(&out, "", 0), web: web.fetcher(true), now: func() time.Time { return testNow }}
	if err := s.load(); err != nil {
		t.Fatal(err)
	}
	if c != nil {
		if err := s.change(func(old *Config) error { *old = *c; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// rss is a feed with items of the form "title | link | hours old | extra".
func rss(title string, items ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd" xmlns:media="http://search.yahoo.com/mrss/"><channel><title>` + title + `</title>`)
	for _, it := range items {
		f := strings.SplitN(it+" |  |  | ", " | ", 5)
		at := ""
		if f[2] != "" {
			d, err := time.ParseDuration(f[2] + "h")
			if err != nil {
				panic(err)
			}
			at = "<pubDate>" + testNow.Add(-d).Format(time.RFC1123Z) + "</pubDate>"
		}
		b.WriteString("<item><title>" + f[0] + "</title><link>" + f[1] + "</link>" + at + f[3] + "</item>")
	}
	return b.String() + "</channel></rss>"
}
