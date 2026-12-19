// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package blog

import (
	"bufio"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func newTestHandler(t *testing.T, dir string) http.Handler {
	t.Helper()
	files := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "files", http.StatusTeapot)
	})
	return Handler(dir, files, nil, log.New(io.Discard, "", 0))
}

func get(t *testing.T, h http.Handler, p string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", (&url.URL{Path: p}).EscapedPath(), nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPages(t *testing.T) {
	h := newTestHandler(t, "testdata/site")
	for _, c := range []struct {
		path string
		code int
		has  []string
		not  []string
	}{
		{"/blog/", 200, []string{`href="/blog/posts/hello/"`, `id="idea-2026-01-01-one"`, "Read More", `<span class="lang-zh">你好</span>`}, []string{"Draft"}},
		{"/blog/posts/hello/", 200, []string{
			"<title>Hello - Changkun&#39;s Blog</title>",
			`<h2 id="math">Math</h2>`, `<h2 id="math-1">Math</h2>`, // one page, one set of anchors
			`<a href="#math">Math</a>`, `class="toc-rail"`,
			`$a_1 \\ b$`, `$\{x\}$`, `$a_b_c$`, `x &amp;= 1 \\ y &amp;= 2`, // math as written
			"a single ~ that stays", "<del>a strike</del>",
			`<img src="/blog/images/x.png" alt="a figure" loading="lazy" decoding="async">`,
			`href="/blog/archives/2020/01/1/"`,
			`<div class="highlight">`, `class="language-go" data-lang="go"`,
			`href="/blog/tags/c&#43;&#43;/"`, `rel="next"`, "MathJax.js", `/blog/assets/zoom.js?v=`,
		}, []string{"HUGOMORE42"}},
		{"/blog/posts/a-bundle/", 200, []string{`<img src="/blog/posts/a-bundle/one.png"`, `/blog/assets/ifig.js?v=`, `src="/blog/posts/a-bundle/figures.js"`, `rel="prev"`}, []string{"toc-rail", "MathJax"}},
		{"/blog/posts/a-bundle/one.png", 200, []string{"PNG"}, nil},
		{"/blog/posts/2021-02-02-bundle/one.png", 404, nil, nil},
		{"/blog/images/x.png", 200, []string{"PNG"}, nil},
		{"/blog/ideas/", 200, []string{"Scattered thoughts.", `"1 / 1 ideas"`, `fetch("/blog/ideas/index.json")`, `class="header-new" href="/blog/new"`}, []string{"compose.js", "login-sdk.js"}},
		{"/blog/ideas/idea-one/", 200, []string{`<div class="idea-augmented">`, `id="context"`, `id="context-1"`}, []string{"toc-rail"}},
		{"/blog/about/", 200, []string{"Last update: 2026/10/03", `aria-current="page">`}, nil},
		{"/blog/posts/", 200, []string{`id="archive-year-2021"`, "2 <span"}, nil},
		{"/blog/tags/", 200, []string{`href="/blog/tags/go/"`, `>go<span class="tag-count">2</span>`}, []string{"apache"}},
		{"/blog/tags/c++/", 200, []string{"#C&#43;&#43;"}, nil},
		{"/blog/tags/go/index.xml", 200, []string{"<title>go on Changkun&#39;s Blog</title>"}, nil},
		{"/blog/index.xml", 200, []string{"https://changkun.de/blog/posts/hello/", "https://changkun.de/blog/about/"}, []string{"draft"}},
		{"/blog/ideas/index.json", 200, []string{`"url":"/blog/ideas/idea-one/"`, `"title_zh":"想法一"`}, nil},
		{"/blog/sitemap.xml", 200, []string{"<loc>https://changkun.de/blog/tags/c++/</loc>", "<lastmod>2026-10-03T00:00:00Z</lastmod>"}, nil},
		{"/blog/posts/draft/", 404, nil, nil},
		{"/blog/_todo/note/", 404, nil, nil},
		{"/blog/_todo/note.md", 404, nil, nil},
		{"/blog/images/posts/7/missing.png", 404, nil, nil},
		{"/blog/images/posts/99/one.png", 404, nil, nil},
		{"/blog/tags/go/p/x/", 404, nil, nil},
		{"/blog/tags/apache/index.xml", 404, nil, nil},
		{"/blog/_todo/page/1/", 404, nil, nil},
		{"/blog/posts/hello/index.md", 404, nil, nil},
	} {
		rec := get(t, h, c.path)
		if rec.Code != c.code {
			t.Errorf("GET %s = %d, want %d", c.path, rec.Code, c.code)
			continue
		}
		body := rec.Body.String()
		for _, s := range c.has {
			if !strings.Contains(body, s) {
				t.Errorf("GET %s lacks %q", c.path, s)
			}
		}
		for _, s := range c.not {
			if strings.Contains(body, s) {
				t.Errorf("GET %s has %q", c.path, s)
			}
		}
	}
}

// TestMotionPage checks that an idea with a figure that moves loads the
// figure kit and motion.js, and that its keyframes are served as JSON,
// while a page without one loads neither.
func TestMotionPage(t *testing.T) {
	dir := t.TempDir()
	idea := filepath.Join(dir, "content", "ideas", "2026-01-02-walk")
	if err := os.MkdirAll(idea, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"index.md": "---\ndate: 2026-01-02T12:00:00\nslug: walk\ntitle: Walk\n---\n\n{{% en %}}\nAn idea.\n\n{{% augmented %}}\n" +
			"![a walker](fig-1.en.svg \"A walker crosses.\")\n{{% /augmented %}}\n{{% /en %}}\n",
		"fig-1.en.svg":      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300"></svg>`,
		"fig-1.motion.json": `{"control":"play","frames":[{"set":{}},{"set":{}}]}`,
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(idea, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := newTestHandler(t, dir)
	page := get(t, h, "/blog/ideas/walk/").Body.String()
	for _, want := range []string{`data-motion="/blog/ideas/walk/fig-1.motion.json" data-prefix="svg1-"><a class="figure-zoom" href="/blog/ideas/walk/fig-1.en.svg"><svg `, "/blog/assets/ifig.js?v=", "/blog/assets/motion.js?v="} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	rec := get(t, h, "/blog/ideas/walk/fig-1.motion.json")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" || !strings.Contains(rec.Body.String(), `"control":"play"`) {
		t.Errorf("GET fig-1.motion.json = %d %q %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
	if rec := get(t, h, "/blog/assets/motion.js"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "data-motion") {
		t.Errorf("GET motion.js = %d", rec.Code)
	}
	for _, list := range []string{"/blog/ideas/", "/blog/", "/blog/index.xml"} {
		if b := get(t, h, list).Body.String(); strings.Contains(b, "data-motion") || strings.Contains(b, "svg xmlns") || strings.Contains(b, "assets/motion.js") {
			t.Errorf("%s holds a drawing written in, or loads motion.js", list)
		}
	}
	if list := get(t, h, "/blog/ideas/").Body.String(); !strings.Contains(list, `<img src="/blog/ideas/walk/fig-1.en.svg"`) {
		t.Error("the list of ideas lost the figure's image")
	}
	if other := get(t, newTestHandler(t, "testdata/site"), "/blog/ideas/idea-one/").Body.String(); strings.Contains(other, "assets/motion.js") || strings.Contains(other, "assets/ifig.js") {
		t.Error("an idea without a figure that moves loads the kit")
	}
}

func TestRedirects(t *testing.T) {
	h := newTestHandler(t, "testdata/site")
	for path, to := range map[string]string{
		"/blog":                        "/blog/",
		"/blog/archives/2020/01/1/":    "/blog/posts/hello/",
		"/blog/archives/2020/01/1":     "/blog/archives/2020/01/1/",
		"/blog/posts/hello":            "/blog/posts/hello/",
		"/blog/tags/c++":               "/blog/tags/c++/",
		"/blog/page/1/":                "/blog/",
		"/blog/index.html":             "/blog/",
		"/blog/posts/hello/index.html": "/blog/posts/hello/",
		// Old addresses Hugo also wrote.
		"/blog/posts/2020-01-01-hello/":         "/blog/posts/hello/",
		"/blog/p/1/":                            "/blog/",
		"/blog/page/2/":                         "/blog/",
		"/blog/tags/go/p/1/":                    "/blog/tags/go/",
		"/blog/tags/go/page/9/":                 "/blog/tags/go/",
		"/blog/tags/apache/":                    "/blog/tags/",
		"/blog/categories/":                     "/blog/tags/",
		"/blog/images/logo.png":                 "/logo.png",
		"/blog/images/posts/7/one.png":          "/blog/posts/a-bundle/one.png",
		"/blog/images/posts/7/one.png.png":      "/blog/posts/a-bundle/one.png",
		"/blog/images/posts/old-bundle/one.png": "/blog/posts/a-bundle/one.png",
	} {
		rec := get(t, h, path)
		if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != to {
			t.Errorf("GET %s = %d to %q, want 301 to %q", path, rec.Code, rec.Header().Get("Location"), to)
		}
	}
}

func TestWithoutContent(t *testing.T) {
	h := newTestHandler(t, t.TempDir())
	if rec := get(t, h, "/blog/"); rec.Code != http.StatusTeapot {
		t.Fatalf("GET /blog/ without a content folder = %d, want the files handler", rec.Code)
	}
}

func TestAssets(t *testing.T) {
	h := newTestHandler(t, "testdata/site")
	rec := get(t, h, "/blog/assets/ink.css")
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("GET ink.css = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestUrlize(t *testing.T) {
	for in, want := range map[string]string{
		"Go 1.16 Big Changes":           "go-1.16-big-changes",
		"Proebsting's Law":              "proebstings-law",
		`"Worse is Better"`:             "worse-is-better",
		"Tool: bench":                   "tool-bench",
		"Nesting Issues with t.Cleanup": "nesting-issues-with-t.cleanup",
		"A First Look at io/fs":         "a-first-look-at-io/fs",
		"C++":                           "c++",
		"Apple Watch":                   "apple-watch",
		"CAP 定理":                        "cap-定理",
	} {
		if got := urlize(in); got != want {
			t.Errorf("urlize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTruncate(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"one two three", 6, "one …"},
		{"一二三四五", 3, "一二三 …"},
	} {
		if got := truncate(c.in, c.n); got != c.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

// TestLive checks a checkout of changkun/blog, named by BLOG_CHECKOUT,
// against the addresses the blog had when Hugo built it.
func TestLive(t *testing.T) {
	dir := os.Getenv("BLOG_CHECKOUT")
	if dir == "" {
		t.Skip("BLOG_CHECKOUT names no checkout of changkun/blog")
	}
	h := newTestHandler(t, dir)
	f, err := os.Open("testdata/live.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		code, p := fields[0], "/blog"+fields[1]
		rec := get(t, h, p)
		switch code {
		case "200":
			if rec.Code != 200 {
				t.Errorf("GET %s = %d, want 200", p, rec.Code)
			}
		case "301":
			to, _ := url.PathUnescape(rec.Header().Get("Location"))
			want := "/blog" + fields[2]
			// A list that has grown since the snapshot has the page that
			// went to the list then, and the old address goes to it.
			if grown := pageOf(p); grown != "" && to == grown && get(t, h, grown).Code == 200 {
				want = grown
			}
			if rec.Code != 301 || to != want {
				t.Errorf("GET %s = %d to %s, want 301 to %s", p, rec.Code, to, want)
			}
		case "404":
			if rec.Code != 404 {
				t.Errorf("GET %s = %d, want 404", p, rec.Code)
			}
		}
	}
}

// TestListen checks that a post or an idea dated 2026 or later carries the
// Listen button, hidden, with where its audio manifests start, and the
// player's script; and that an older post and a page of its own carry
// neither. The script shows the button once a manifest exists.
func TestListen(t *testing.T) {
	dir := t.TempDir()
	for name, src := range map[string]string{
		"posts/2026-03-01-spoken.md":  "---\ndate: 2026-03-01T10:00:00+01:00\ntitle: Spoken\nslug: /posts/spoken\n---\n\nRead aloud.\n",
		"posts/2025-12-31-silent.md":  "---\ndate: 2025-12-31T22:00:00\ntitle: Silent\nslug: /posts/silent\n---\n\nNot read aloud.\n",
		"ideas/2026-01-02-thought.md": "---\ndate: 2026-01-02T08:00:00\nslug: a-thought\ntitle: A Thought\n---\n\nAn idea.\n",
		"about/index.md":              "---\ntitle: Bio\ndate: 2013-03-23 18:54:55\n---\n\nAbout me.\n",
	} {
		p := filepath.Join(dir, "content", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := newTestHandler(t, dir)
	for page, base := range map[string]string{
		"/blog/posts/spoken/":    "/blog/audio/posts--spoken",
		"/blog/ideas/a-thought/": "/blog/audio/ideas--a-thought",
		"/blog/posts/silent/":    "",
		"/blog/about/":           "",
	} {
		rec := get(t, h, page)
		body := rec.Body.String()
		if rec.Code != 200 {
			t.Errorf("GET %s = %d", page, rec.Code)
			continue
		}
		if base == "" {
			for _, s := range []string{`class="listen"`, `id="listen-bar"`, "listen.js", "has-listen"} {
				if strings.Contains(body, s) {
					t.Errorf("GET %s has %q", page, s)
				}
			}
			continue
		}
		for _, s := range []string{
			`<button class="listen" type="button" data-audio="` + base + `" aria-controls="listen-bar" aria-expanded="false" hidden>`,
			`id="listen-bar" role="region" aria-labelledby="listen-bar-name" hidden>`,
			`<audio class="listen-audio" preload="none"></audio>`,
			`<script defer src="/blog/assets/listen.js?v=` + assetVersions["listen.js"] + `"></script>`,
		} {
			if !strings.Contains(body, s) {
				t.Errorf("GET %s lacks %q", page, s)
			}
		}
	}
	if assetVersions["listen.js"] == "" {
		t.Error("listen.js is not an asset")
	}
}

// pageOf returns the address of the numbered page that p, the old address
// /p/<n>/ of a list's page, names now, or "" for any other address.
func pageOf(p string) string {
	i := strings.LastIndex(p, "/p/")
	if i < 0 {
		return ""
	}
	n := strings.TrimSuffix(p[i+len("/p/"):], "/")
	if _, err := strconv.Atoi(n); err != nil || n == "1" {
		return ""
	}
	return p[:i] + "/page/" + n + "/"
}
