// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package offline

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// shelfOf writes files into a new folder, as WWW_DIR holds the books.
func shelfOf(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		write(t, dir, name, body)
	}
	return dir
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// site is the part of the embedded site that is saved with a book, and a
// page that is not.
var site = fstest.MapFS{
	"books/index.html":    {Data: []byte("the shelf")},
	"books/covers/a.webp": {Data: []byte("cover")},
	"index.html":          {Data: []byte("home")},
	"logo.png":            {Data: []byte("portrait")},
	"404.html":            {Data: []byte("not found")},
}

// newHandler is Handler without its reading ahead, and looks at the folders
// again on every request.
func newHandler(dir string) *handler {
	h := &handler{site: site, log: log.New(io.Discard, "", 0), sums: map[string]sum{}}
	if dir != "" {
		h.books = os.DirFS(dir)
	}
	return h
}

func (h *handler) again() { h.at = time.Time{} }

func paths(c Copy) string {
	var list []string
	for _, f := range c.Files {
		list = append(list, strings.TrimPrefix(f.Path, c.Scope))
	}
	return strings.Join(list, " ")
}

func byID(t *testing.T, all []Copy, id string) Copy {
	t.Helper()
	i := slices.IndexFunc(all, func(c Copy) bool { return c.ID == id })
	if i < 0 {
		t.Fatalf("no copy %s", id)
	}
	return all[i]
}

func TestCopies(t *testing.T) {
	dir := shelfOf(t, map[string]string{
		// Editions side by side: the page at the top sends a reader on.
		"alignbook/index.html":             "to en/",
		"alignbook/en/index.html":          "en",
		"alignbook/en/ch1.html":            "one",
		"alignbook/zh/index.html":          "zh",
		"alignbook/assets/book.css":        "css",
		"alignbook/assets/.DS_Store":       "hidden",
		"alignbook/.git/config":            "hidden",
		"alignbook/companion.zip":          "to download",
		"consensus-theories/en/index.html": "en",
		"consensus-theories/films/ch1.mp4": "to download",
		"consensus-theories/films/ch1.js":  "drawn on the page",
		"agent-eval/en/index.html":         "en",
		"agent-eval/en/files/demo.mp4":     "plays on the page",
		// The first edition at the top, the second in a folder.
		"minterp/index.html":      "en",
		"minterp/01-read.html":    "one",
		"minterp/src/a.py.html":   "source",
		"minterp/zh/index.html":   "zh",
		"minterp/zh/src/a.html":   "source",
		"minterp/assets/book.css": "css",
		// An image one edition shows from the other.
		"bobook/en/index.html":   "en",
		"bobook/en/images/a.jpg": "photo",
		"bobook/zh/index.html":   "zh",
		// One edition.
		"german-tutorial/index.html":         "de",
		"german-tutorial/assets/audio/1.mp3": "sound",
		// A folder that has not got its first page yet.
		"bazel-for-go/reading.js": "js",
		// Not a book.
		"demos/index.html": "demo",
	})
	all := newHandler(dir).copies()
	for id, want := range map[string]string{
		"alignbook.en":          "assets/book.css en/ en/ch1.html",
		"alignbook.zh":          "assets/book.css zh/",
		"consensus-theories.en": "en/ films/ch1.js",
		"agent-eval.en":         "en/ en/files/demo.mp4",
		"minterp.en":            " 01-read.html assets/book.css src/a.py.html",
		"minterp.zh":            "assets/book.css zh/ zh/src/a.html",
		"bobook.en":             "en/ en/images/a.jpg",
		"bobook.zh":             "en/images/a.jpg zh/",
		"german-tutorial":       " assets/audio/1.mp3",
		"books":                 " covers/a.webp",
		"home":                  " logo.png",
	} {
		c := byID(t, all, id)
		if got := paths(c); got != want {
			t.Errorf("%s holds %q, want %q", id, got, want)
		}
		if c.Count != len(c.Files) || c.Digest == "" || c.Size == 0 || c.Download == 0 {
			t.Errorf("%s is not described: %d files, digest %q, %d bytes, %d to fetch", id, c.Count, c.Digest, c.Size, c.Download)
		}
		if !strings.HasPrefix(c.Start, c.Scope) {
			t.Errorf("%s opens at %s, outside of %s", id, c.Start, c.Scope)
		}
	}
	if len(all) != 11 {
		t.Errorf("got %d copies, want 11", len(all))
	}
}

func TestNoBooks(t *testing.T) {
	for name, dir := range map[string]string{"no WWW_DIR": "", "an empty one": t.TempDir()} {
		h := newHandler(dir)
		w := httptest.NewRecorder()
		h.index(w, httptest.NewRequest(http.MethodGet, Prefix+"index.json", nil))
		if got := strings.TrimSpace(w.Body.String()); got != `{"copies":[]}` {
			t.Errorf("%s: got %s, want no copies", name, got)
		}
	}
}

// TestDigest checks that a copy's digest changes with its content and with
// its files, and not with anything else, such as the times of the files.
func TestDigest(t *testing.T) {
	dir := shelfOf(t, map[string]string{
		"minterp/index.html": "en", "minterp/zh/index.html": "zh", "minterp/assets/a.css": "aaaa",
	})
	h := newHandler(dir)
	digests := func() (en, zh string) {
		h.again()
		all := h.copies()
		return byID(t, all, "minterp.en").Digest, byID(t, all, "minterp.zh").Digest
	}
	en, zh := digests()

	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "minterp/index.html"), later, later); err != nil {
		t.Fatal(err)
	}
	if e, z := digests(); e != en || z != zh {
		t.Error("a new time of a file changed a digest")
	}
	write(t, dir, "minterp/zh/index.html", "zh, second edition")
	if e, z := digests(); e != en || z == zh {
		t.Error("a change to one edition must change its digest and only its")
	}
	// The same size: the time tells.
	write(t, dir, "minterp/assets/a.css", "bbbb")
	if err := os.Chtimes(filepath.Join(dir, "minterp/assets/a.css"), later, later); err != nil {
		t.Fatal(err)
	}
	if e, _ := digests(); e == en {
		t.Error("new content of the same size did not change the digest")
	}
}

func get(t *testing.T, h http.Handler, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// TestServe goes the way the books page goes: the index, a manifest, and
// each file by its hash.
func TestServe(t *testing.T) {
	page := "<h1>" + strings.Repeat("the same words ", 100) + "</h1>"
	dir := shelfOf(t, map[string]string{
		"minterp/index.html": page, "minterp/assets/a.woff2": "font", "minterp/zh/index.html": "zh", "secret/index.html": "secret",
	})
	h := Handler(dir, site, log.New(io.Discard, "", 0))

	var index struct{ Copies []Copy }
	w := get(t, h, Prefix+"index.json")
	if err := json.Unmarshal(w.Body.Bytes(), &index); err != nil {
		t.Fatal(err)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("the index has Cache-Control %q, want no-store", cc)
	}
	if c := byID(t, index.Copies, "minterp.en"); len(c.Files) != 0 || c.Count != 2 {
		t.Errorf("the index lists %d files of %d, want none of 2", len(c.Files), c.Count)
	}

	var c Copy
	if err := json.Unmarshal(get(t, h, Prefix+"minterp.en.json").Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	for _, f := range c.Files {
		for _, encoding := range []string{"", "gzip, br"} {
			w := get(t, h, Prefix+"file/"+f.Hash+f.Path, "Accept-Encoding", encoding)
			if w.Code != http.StatusOK {
				t.Fatalf("%s: got status %d", f.Path, w.Code)
			}
			body := w.Body.Bytes()
			if zipped := w.Header().Get("Content-Encoding") == "gzip"; zipped != (encoding != "" && f.Path == "/minterp/") {
				t.Errorf("%s with Accept-Encoding %q: compressed is %v", f.Path, encoding, zipped)
			} else if zipped {
				z, err := gzip.NewReader(bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				if body, err = io.ReadAll(z); err != nil {
					t.Fatal(err)
				}
			}
			d := sha256.Sum256(body)
			if got := hex.EncodeToString(d[:16]); got != f.Hash || int64(len(body)) != f.Size {
				t.Errorf("%s: got %d bytes with hash %s, want %d with %s", f.Path, len(body), got, f.Size, f.Hash)
			}
			cc := w.Header().Get("Cache-Control")
			if !strings.Contains(cc, "immutable") || !strings.Contains(cc, "no-transform") {
				t.Errorf("%s: Cache-Control is %q, want it to hold for good and be passed on as it is", f.Path, cc)
			}
		}
	}
	if got := get(t, h, Prefix+"file/"+c.Files[0].Hash+"/minterp/").Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("a page has Content-Type %q", got)
	}

	// The homepage's path is a slash and nothing more.
	home := byID(t, index.Copies, "home")
	if err := json.Unmarshal(get(t, h, Prefix+"home.json").Body.Bytes(), &home); err != nil {
		t.Fatal(err)
	}
	if home.Start != "/" || home.Files[0].Path != "/" {
		t.Fatalf("the homepage opens at %q and is at %q, want / for both", home.Start, home.Files[0].Path)
	}
	if w := get(t, h, Prefix+"file/"+home.Files[0].Hash+"/"); w.Code != http.StatusOK || w.Body.String() != "home" {
		t.Errorf("the homepage: got status %d with %q", w.Code, w.Body)
	}

	for _, path := range []string{
		"minterp.fr.json", "minterp.en", "nothing.json",
		"file/" + strings.Repeat("0", 32) + "/minterp/",  // another content
		"file/" + c.Files[0].Hash + "/minterp/none.html", // no such file
		"file/" + c.Files[0].Hash + "/secret/",           // not a book
		"file/" + c.Files[0].Hash + "/minterp/index.html",
	} {
		if w := get(t, h, Prefix+path); w.Code != http.StatusNotFound || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: got status %d and Cache-Control %q, want 404 and no-store", path, w.Code, w.Header().Get("Cache-Control"))
		}
	}
}

// TestReplacedFile checks that a file published anew is not served under
// the hash of its last content while the folders have not been looked at
// again: caches on the way would keep that answer for good.
func TestReplacedFile(t *testing.T) {
	dir := shelfOf(t, map[string]string{"minterp/index.html": "first"})
	h := Handler(dir, site, log.New(io.Discard, "", 0))
	var c Copy
	if err := json.Unmarshal(get(t, h, Prefix+"minterp.en.json").Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "minterp/index.html", "second")
	if w := get(t, h, Prefix+"file/"+c.Files[0].Hash+c.Files[0].Path); w.Code != http.StatusNotFound {
		t.Errorf("got status %d with %q, want 404", w.Code, w.Body)
	}
}
