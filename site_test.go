// Copyright 2020 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"changkun.de/x/website/internal/offline"
)

// mustRead returns a file of the embedded site.
func mustRead(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatalf("cannot read %s from the embedded site: %v", name, err)
	}
	return b
}

func TestFileServerStatus(t *testing.T) {
	for _, tt := range []struct {
		name   string
		target string
		code   int
		want   string // embedded file expected as the body
	}{
		{"root serves index", "/", http.StatusOK, "index.html"},
		{"unauthorized page", "/401.html", http.StatusUnauthorized, "401.html"},
		{"not found page", "/404.html", http.StatusNotFound, "404.html"},
		{"login sdk", "/login-sdk.js", http.StatusOK, "login-sdk.js"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			FileServer(fsys).ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.target, nil))

			if w.Code != tt.code {
				t.Errorf("got status %d, want %d", w.Code, tt.code)
			}
			if got, want := w.Body.Bytes(), mustRead(t, tt.want); !bytes.Equal(got, want) {
				t.Errorf("got %d bytes of body, want the %d bytes of %s", len(got), len(want), tt.want)
			}
		})
	}
}

// TestFileServerKeepsNotModified checks that a 304 is not replaced by the
// page's error status. embed.FS has no modification times, hence fstest.MapFS.
func TestFileServerKeepsNotModified(t *testing.T) {
	modTime := time.Date(2026, time.August, 30, 12, 0, 0, 0, time.UTC)
	site := fstest.MapFS{
		"401.html": &fstest.MapFile{Data: []byte("<h1>401</h1>"), ModTime: modTime},
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/401.html", nil)
	r.Header.Set("If-Modified-Since", modTime.Format(http.TimeFormat))
	FileServer(site).ServeHTTP(w, r)

	if w.Code != http.StatusNotModified {
		t.Errorf("got status %d, want %d", w.Code, http.StatusNotModified)
	}
	if w.Body.Len() != 0 {
		t.Errorf("got a %d byte body, want none", w.Body.Len())
	}
}

// TestFileServerLogsNothing guards against a superfluous WriteHeader call,
// which net/http would log for every error page.
func TestFileServerLogsNothing(t *testing.T) {
	var errorLog bytes.Buffer
	s := httptest.NewUnstartedServer(FileServer(fsys))
	s.Config.ErrorLog = log.New(&errorLog, "", 0)
	s.Start()
	defer s.Close()

	for _, target := range []string{"/", "/401.html", "/404.html", "/index.html"} {
		resp, err := s.Client().Get(s.URL + target)
		if err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}

	if got := strings.TrimSpace(errorLog.String()); got != "" {
		t.Errorf("the server logged %q, want no output", got)
	}
}

func TestStatusOverride(t *testing.T) {
	t.Run("a write without a header uses the page status", func(t *testing.T) {
		w := httptest.NewRecorder()
		s := &statusOverride{ResponseWriter: w, code: http.StatusNotFound}
		if _, err := s.Write([]byte("gone")); err != nil {
			t.Fatalf("cannot write: %v", err)
		}
		if w.Code != http.StatusNotFound {
			t.Errorf("got status %d, want %d", w.Code, http.StatusNotFound)
		}
		if w.Body.String() != "gone" {
			t.Errorf("got body %q, want %q", w.Body.String(), "gone")
		}
	})

	t.Run("a second header is swallowed", func(t *testing.T) {
		w := httptest.NewRecorder()
		s := &statusOverride{ResponseWriter: w, code: http.StatusUnauthorized}
		s.WriteHeader(http.StatusOK)
		s.WriteHeader(http.StatusTeapot)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("got status %d, want %d", w.Code, http.StatusUnauthorized)
		}
	})
}

// TestHomeListsEveryBook holds the home page to the books page: every book
// listed there has a link on the home page with the same address and the
// same name, and the two pages list the books in the same order. A book
// added to one page and forgotten on the other fails here.
func TestHomeListsEveryBook(t *testing.T) {
	books := string(mustRead(t, "books/index.html"))
	home := string(mustRead(t, "index.html"))

	// The address without a trailing slash, so /modern-cpp and /modern-cpp/ agree.
	norm := func(href string) string { return strings.TrimSuffix(href, "/") }

	type book struct{ href, title string }
	var listed []book
	entry := regexp.MustCompile(`(?s)<a class="book" href="([^"]+)"[^>]*>.*?<h3 class="book-title"[^>]*>([^<]+)</h3>`)
	for _, m := range entry.FindAllStringSubmatch(books, -1) {
		listed = append(listed, book{norm(m[1]), strings.TrimSpace(m[2])})
	}
	if len(listed) == 0 {
		t.Fatal("no book found on the books page: its markup changed and this test has to follow")
	}

	link := regexp.MustCompile(`<a href="([^"]+)"><svg class="icon" aria-hidden="true"><use href="#[^"]+"/></svg>([^<]+)</a>`)
	names := map[string]string{}
	var order []string
	for _, m := range link.FindAllStringSubmatch(home, -1) {
		names[norm(m[1])] = m[2]
		order = append(order, norm(m[1]))
	}

	var want, got []string
	for _, b := range listed {
		name, ok := names[b.href]
		if !ok {
			t.Errorf("%s (%s) is on the books page and not on the home page", b.title, b.href)
			continue
		}
		if name != b.title {
			t.Errorf("%s is named %q on the home page and %q on the books page", b.href, name, b.title)
		}
		want = append(want, b.href)
	}
	onBooks := map[string]bool{}
	for _, href := range want {
		onBooks[href] = true
	}
	for _, href := range order {
		if onBooks[href] {
			got = append(got, href)
		}
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("the home page lists the books in another order than the books page:\nhome:  %v\nbooks: %v", got, want)
	}
}

// TestHomeBookRows holds the rows of the home page's Books group to the
// number of books in it. The group is a grid filled column by column, so
// with too few rows the last books spill into a column of their own, and
// with too many the columns end uneven.
func TestHomeBookRows(t *testing.T) {
	home := string(mustRead(t, "index.html"))

	group := regexp.MustCompile(`(?s)<div class="col books">.*?<div class="col-links">(.*?)</div>`).FindStringSubmatch(home)
	if group == nil {
		t.Fatal("no Books group found on the home page: its markup changed and this test has to follow")
	}
	n := strings.Count(group[1], "<a ")

	for _, tt := range []struct {
		name    string
		columns int
	}{
		{"--rows-in-two", 2},
		{"--rows-in-three", 3},
	} {
		// The first setting in the file is the one of .books.
		m := regexp.MustCompile(tt.name + `: ([0-9]+);`).FindStringSubmatch(home)
		if m == nil {
			t.Errorf("%s is not set on the home page", tt.name)
			continue
		}
		if want := strconv.Itoa((n + tt.columns - 1) / tt.columns); m[1] != want {
			t.Errorf("%s is %s, want %s for %d books", tt.name, m[1], want, n)
		}
	}
}

// TestBooksHaveCovers holds every book of the books page to a cover: an
// image in static/books/covers/ that the embedded site has, with its size
// and a version set, as tools/covers writes them. A book added without one
// fails here.
func TestBooksHaveCovers(t *testing.T) {
	books := string(mustRead(t, "books/index.html"))
	entry := regexp.MustCompile(`(?s)<a class="book" href="([^"]+)"[^>]*>(.*?)</a>`)
	cover := regexp.MustCompile(`<img class="book-cover" src="/(books/covers/[^"?]+\.webp)\?v=[0-9a-f]{8}" width="([1-9][0-9]*)" height="([1-9][0-9]*)"`)
	entries := entry.FindAllStringSubmatch(books, -1)
	if len(entries) == 0 {
		t.Fatal("no book found on the books page: its markup changed and this test has to follow")
	}
	for _, m := range entries {
		c := cover.FindStringSubmatch(m[2])
		if c == nil {
			t.Errorf("%s has no cover with a size and version; run make covers", m[1])
			continue
		}
		if _, err := fs.Stat(fsys, c[1]); err != nil {
			t.Errorf("%s: its cover %s is not in the embedded site", m[1], c[1])
		}
	}
}

// TestBooksInChinese holds every book of the books page to its Chinese
// half, which the language button shows: a Chinese edition to open, a
// title, and a cover that the embedded site has.
func TestBooksInChinese(t *testing.T) {
	books := string(mustRead(t, "books/index.html"))
	entries := regexp.MustCompile(`(?s)<a class="book" href="([^"]+)"([^>]*)>(.*?)</a>`).FindAllStringSubmatch(books, -1)
	if len(entries) == 0 {
		t.Fatal("no book found on the books page: its markup changed and this test has to follow")
	}
	title := regexp.MustCompile(`<h3 class="book-title" data-zh="[^"]+">`)
	untranslated := regexp.MustCompile(`<p class="book-(?:sub|desc)">`)
	cover := regexp.MustCompile(`data-zh-src="/(books/covers/zh/[^"?]+\.webp)\?v=[0-9a-f]{8}" data-zh-height="[1-9][0-9]*"`)
	for _, m := range entries {
		if !strings.Contains(m[2], `data-zh-href="`) {
			t.Errorf("%s has no data-zh-href, the address of its Chinese edition", m[1])
		}
		if !title.MatchString(m[3]) {
			t.Errorf("%s has no Chinese title in data-zh", m[1])
		}
		if untranslated.MatchString(m[3]) {
			t.Errorf("%s has a subtitle or description without data-zh", m[1])
		}
		c := cover.FindStringSubmatch(m[3])
		if c == nil {
			t.Errorf("%s has no Chinese cover with a height and version; run make covers", m[1])
			continue
		}
		if _, err := fs.Stat(fsys, c[1]); err != nil {
			t.Errorf("%s: its Chinese cover %s is not in the embedded site", m[1], c[1])
		}
	}
}

// TestBooksCanBeSaved holds every book of the books page that this server
// has to a button that saves it, and both its editions to a copy that
// internal/offline makes. A book added without one fails here.
func TestBooksCanBeSaved(t *testing.T) {
	books := string(mustRead(t, "books/index.html"))
	entries := regexp.MustCompile(`(?s)<div class="book-item">\s*<a class="book" href="([^"]+)" data-zh-href="([^"]+)".*?</a>(\s*<div class="book-offline"></div>)?\s*</div>`).FindAllStringSubmatch(books, -1)
	if want := strings.Count(books, `<a class="book"`); len(entries) != want {
		t.Fatalf("%d of %d books stand in a book-item, with the address of their Chinese edition second", len(entries), want)
	}
	starts := offline.Starts()
	for _, m := range entries {
		if here := strings.HasPrefix(m[1], "/"); here != (m[3] != "") {
			t.Errorf("%s: has a place for the button that saves it: %v, want %v", m[1], m[3] != "", here)
		} else if !here {
			continue
		}
		for _, start := range m[1:3] {
			if !slices.Contains(starts, start) {
				t.Errorf("%s has no copy to save: add the edition to internal/offline/books.go", start)
			}
		}
	}
}

// TestBooksScriptVersion holds the address of the books page's script to
// its content, since Cloudflare has browsers keep a script for hours.
func TestBooksScriptVersion(t *testing.T) {
	sum := sha256.Sum256(mustRead(t, "books/offline.js"))
	want := "/books/offline.js?v=" + hex.EncodeToString(sum[:4])
	if !strings.Contains(string(mustRead(t, "books/index.html")), `src="`+want+`"`) {
		t.Errorf("the books page does not load %s: set the version after a change to the script", want)
	}
}

// TestWorkerIsKeptNowhere holds the service worker of the saved books out of
// every cache, so that a correction reaches the readers who have it.
func TestWorkerIsKeptNowhere(t *testing.T) {
	rec := httptest.NewRecorder()
	edgeCache(FileServer(fsys)).ServeHTTP(rec, httptest.NewRequest("GET", worker, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", worker, rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("Cloudflare-CDN-Cache-Control"); got != "" {
		t.Errorf("Cloudflare-CDN-Cache-Control = %q, want none", got)
	}
}
