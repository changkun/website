// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// hubRulesJSON is a small part of what RSSHub answers, in its own form.
const hubRulesJSON = `{
 "bilibili.com": {"_name": "bilibili",
  "space": [{"title": "UP 主粉丝", "source": ["/:uid"], "target": "/bilibili/user/followers/:uid"},
            {"title": "UP 主投稿", "source": ["/:uid"], "target": "/bilibili/user/video/:uid"}],
  "www": [{"title": "热搜", "source": ["/"], "target": "/bilibili/hot-search"}]},
 "zhihu.com": {"_name": "知乎", "zhuanlan": [{"title": "专栏", "source": ["/:id"], "target": "/zhihu/zhuanlan/:id"}],
  "www": [{"title": "用户文章", "source": ["/people/:id/posts"], "target": "/zhihu/posts/people/:id"}]},
 "lab.example": {"_name": "Lab", ".": [{"title": "News", "source": ["/news", "/news/:topic"], "target": "/lab/news/:topic?"}]}
}`

func findWeb() *fakeWeb {
	list := `<title>T</title><main>` + strings.Repeat(`<a href="/video/BV1xx411c7mD"><h3>A title long enough</h3></a><a href="/video/BV1yy411c7mD"><h3>Another title of it</h3></a><a href="/video/BV1zz411c7mD"><h3>And the third title</h3></a>`, 1) + `</main>`
	return &fakeWeb{
		pages: map[string]string{
			"hub.test/api/radar/rules":  hubRulesJSON,
			"blog.example/":             `<head><link rel="alternate" type="application/rss+xml" title="Comments" href="/comments.xml"><link rel="alternate" type="application/atom+xml" href="/posts.xml"></head>`,
			"blog.example/posts.xml":    rss("Blog", "One | https://blog.example/1 | 5"),
			"blog.example/comments.xml": rss("Blog comments", "Re | https://blog.example/1%23c | 5"),
			"quiet.example/":            `<title>Quiet</title>`,
			"quiet.example/rss.xml":     rss("Quiet", "Q | https://quiet.example/1 | 5"),
			"talk.example/show/":        `<title>Show</title><a href="https://other.example/feed">A friend</a><a href="/feed/show/">RSS</a>`,
			"talk.example/show/rss":     rss("Comments on: Show", "Show | https://talk.example/show/ | "),
			"talk.example/feed/show/":   rss("Show", "Episode | https://talk.example/1 | 5"),
			"casts.example/go":          `<link rel="alternate" type="application/rss+xml" href="/feed"><link rel="alternate" type="application/rss+xml" href="/go/feed">`,
			"casts.example/feed":        rss("All shows", "A | https://casts.example/1 | 5"),
			"casts.example/go/feed":     rss("Go", "G | https://casts.example/go/1 | 5"),
			"other.example/feed":        rss("A friend", "F | https://other.example/1 | 5"),
			"feed.example/x":            rss("Direct", "D | https://feed.example/1 | 5"),
			"www.youtube.com/@who":      `<link rel="alternate" type="application/rss+xml" title="RSS" href="https://www.youtube.com/feeds/videos.xml?channel_id=UCaaaaaaaaaaaaaaaaaaaaaa">`,
			"www.youtube.com/oembed?format=json&url=https%3A%2F%2Fwww.youtube.com%2Fwatch%3Fv%3Dabcdefghijk": `{"author_url":"https://www.youtube.com/@who"}`,
			"space.bilibili.com/123":                       `<title>空间</title>`,
			"hub.test/bilibili/user/video/123":             rss("某人 的 bilibili 空间", "视频 | https://www.bilibili.com/video/BV1xx411c7mD | 5"),
			"hub.test/bilibili/user/followers/123":         rss("粉丝", "某人 | https://space.bilibili.com/9 | 5"),
			"www.bilibili.com/":                            list,
			"zhuanlan.zhihu.com/somecolumn":                `<title>专栏</title>`,
			"hub.test/zhihu/zhuanlan/somecolumn":           rss("某专栏", "文 | https://zhuanlan.zhihu.com/p/1 | 5"),
			"www.zhihu.com/hot":                            list,
			"plain.example/":                               strings.ReplaceAll(list, "/video/", "/posts/"),
			"wechat2rss.xlab.app/list/all":                 `<a href="https://wechat2rss.xlab.app/feed/aa.xml">机器之心</a><a href="https://wechat2rss.xlab.app/feed/bb.xml">量子位</a>`,
			"wechat2rss.xlab.app/feed/aa.xml":              rss("机器之心", "模型 | https://mp.weixin.qq.com/s/1 | 5"),
			"mp.weixin.qq.com/s/abc":                       `<script>var nickname = htmlDecode("机器之心");</script>`,
			"itunes.apple.com/lookup?entity=podcast&id=77": `{"results":[{"collectionName":"Talk","feedUrl":"https://pod.example/rss","collectionViewUrl":"https://podcasts.apple.com/id77"}]}`,
			"pod.example/rss":                              rss("Talk", `E | https://pod.example/1 | 5 | <enclosure url="https://pod.example/1.mp3" type="audio/mpeg"/>`),
			"www.youtube.com/feeds/videos.xml?channel_id=UCaaaaaaaaaaaaaaaaaaaaaa": rss("Who", "V | https://www.youtube.com/watch?v=abcdefghijk | 5"),
			"api.bilibili.com/x/web-interface/view?bvid=BV1xx411c7mD":              `{"code":0,"message":"0","data":{"duration":61,"owner":{"mid":123}}}`,
			strings.TrimPrefix(arxivAPI("cs.HC"), "https://"):                      rss("arXiv", "Paper | http://arxiv.org/abs/2612.00001v1 | 5"),
		},
		moved: map[string]string{"b23.example/x": "https://www.bilibili.com/video/BV1xx411c7mD"},
	}
}

// TestFind checks what the owner is offered first for what they paste. They
// should not have to know how a site is read.
func TestFind(t *testing.T) {
	for _, tc := range []struct{ in, url, kind string }{
		{"https://feed.example/x", "https://feed.example/x", kindFeed},
		{"blog.example", "https://blog.example/posts.xml", kindFeed}, // not its comments
		{"https://quiet.example/", "https://quiet.example/rss.xml", kindFeed},
		{"https://talk.example/show/", "https://talk.example/feed/show/", kindFeed}, // named in its text only
		{"https://casts.example/go", "https://casts.example/go/feed", kindFeed},     // not the whole site
		{"https://www.youtube.com/@who", "https://www.youtube.com/feeds/videos.xml?channel_id=UCaaaaaaaaaaaaaaaaaaaaaa", kindFeed},
		{"https://www.youtube.com/watch?v=abcdefghijk", "https://www.youtube.com/feeds/videos.xml?channel_id=UCaaaaaaaaaaaaaaaaaaaaaa", kindFeed},
		{"https://space.bilibili.com/123", "rsshub:/bilibili/user/video/123", kindFeed}, // not the followers
		{"https://www.bilibili.com/video/BV1xx411c7mD", "rsshub:/bilibili/user/video/123", kindFeed},
		{"https://b23.example/x", "rsshub:/bilibili/user/video/123", kindFeed},
		{"https://zhuanlan.zhihu.com/somecolumn", "rsshub:/zhihu/zhuanlan/somecolumn", kindFeed},
		{"机器之心", "https://wechat2rss.xlab.app/feed/aa.xml", kindFeed},
		{"https://mp.weixin.qq.com/s/abc", "https://wechat2rss.xlab.app/feed/aa.xml", kindFeed},
		{"https://podcasts.apple.com/us/podcast/talk/id77", "https://pod.example/rss", kindFeed},
		{"cs.HC", arxivAPI("cs.HC"), kindFeed},
		{"https://plain.example/", "https://plain.example/", kindPage},
	} {
		got := findWeb().fetcher(true).find(t.Context(), tc.in)
		if len(got.Options) == 0 {
			t.Errorf("find(%q) offers nothing; tried %+v", tc.in, got.Tried)
			continue
		}
		o := got.Options[0]
		if o.URL != tc.url || o.Kind != tc.kind || len(o.Entries) == 0 || o.Name == "" || o.ID == "" || got.Input != tc.in {
			t.Errorf("find(%q) offers %s %q (%s) first, want %s %q", tc.in, o.Kind, o.URL, o.Name, tc.kind, tc.url)
		}
	}
}

// TestSearch checks that quotes around a phrase reach only Hacker News.
func TestSearch(t *testing.T) {
	for _, g := range search(`"formal verification"`) {
		if strings.Contains(g.Name, `"`) || g.Kind == kindFeed && g.URL != arxivQuery(`all:"formal verification"`) || g.Kind == kindHN && !strings.HasSuffix(g.URL, "query=%22formal+verification%22") {
			t.Errorf("%s: %s", g.Name, g.URL)
		}
	}
}

// TestFindNames checks that a source is named after its author alone.
func TestFindNames(t *testing.T) {
	got := findWeb().fetcher(true).find(t.Context(), "https://space.bilibili.com/123")
	if len(got.Options) == 0 || got.Options[0].Name != "某人" {
		t.Errorf("the channel is offered as %+v", got.Options)
	}
}

// TestFindRefusesRecommendations checks that a page a site fills by its own
// choice is never watched, and that the owner is told why.
func TestFindRefusesRecommendations(t *testing.T) {
	web := findWeb()
	web.pages["code.example/trending"] = `<main><a href="/a/one">A project with a long enough name</a><a href="/b/two">Another project with a long name</a><a href="/c/three">A third project with a long name</a></main>`
	web.pages["code.example/projects"] = web.pages["code.example/trending"]
	if got := web.fetcher(true).find(t.Context(), "https://code.example/projects"); len(got.Options) == 0 {
		t.Fatalf("the same page at another address: %+v", got.Tried)
	}
	for _, in := range []string{"https://www.bilibili.com/", "https://www.zhihu.com/hot", "https://code.example/trending"} {
		got := web.fetcher(true).find(t.Context(), in)
		if len(got.Options) > 0 {
			t.Errorf("find(%q) offers %+v", in, got.Options[0].Source)
		}
		if n := len(got.Tried); n == 0 || !strings.Contains(got.Tried[n-1].Err, "not watched") {
			t.Errorf("find(%q) does not say why: %+v", in, got.Tried)
		}
	}
}

// TestFindSaysWhatFailed checks the two answers without a source: RSSHub is
// missing, and RSSHub reads other pages of the site.
func TestFindSaysWhatFailed(t *testing.T) {
	got := findWeb().fetcher(false).find(t.Context(), "https://space.bilibili.com/123")
	if len(got.Options) > 0 || len(got.Tried) == 0 || !strings.Contains(got.Tried[0].Err, "RSSHUB_URL") {
		t.Errorf("without RSSHub: %+v %+v", got.Options, got.Tried)
	}
	got = findWeb().fetcher(true).find(t.Context(), "https://www.zhihu.com/hot")
	if len(got.Hints) != 1 || !strings.Contains(got.Hints[0], "www.zhihu.com/people/:id/posts") {
		t.Errorf("hints = %q", got.Hints)
	}
	web := findWeb()
	web.pages["site.example/rss"] = rss("Someone else", "X | https://site.example/1 | 5")
	if got := web.fetcher(true).find(t.Context(), "https://site.example/who-is-gone"); len(got.Options) > 0 {
		t.Errorf("a page that is gone gives %+v", got.Options[0].Source)
	}
	if got := findWeb().fetcher(true).find(t.Context(), "https://gone.example/"); len(got.Options) > 0 || len(got.Tried) == 0 {
		t.Errorf("a site that is not there: %+v", got)
	}
}

func TestMatchAndFill(t *testing.T) {
	for _, tc := range []struct{ source, target, addr, want string }{
		{"/:uid", "/b/:uid", "https://h/12", "/b/12"},
		{"/:uid", "/b/:uid", "https://h/12/more", ""},
		{"/people/:id/posts", "/z/:id", "https://h/people/a/posts", "/z/a"},
		{"/people/:id/posts", "/z/:id", "https://h/people/a/answers", ""},
		{"/news/:topic?", "/n/:topic?", "https://h/news", "/n"},
		{"/news/:topic?", "/n/:topic?", "https://h/news/ai", "/n/ai"},
		{"/list?id=:id", "/l/:id", "https://h/list?id=7&x=1", "/l/7"},
		{"/list?id=:id", "/l/:id", "https://h/list", ""},
		{"/p/:id.html", "/p/:id", "https://h/p/9.html", "/p/9"},
		{"/*path", "/all/:path", "https://h/a/b", "/all/a/b"},
		{"/:uid", "/b/:other", "https://h/12", ""},
		{"/:uid", "/b/:uid", "https://h/..", ""},
	} {
		u, _ := url.Parse(tc.addr)
		got := ""
		if vars, ok := match(tc.source, u); ok {
			got, _ = fill(tc.target, vars)
		}
		if got != tc.want {
			t.Errorf("%s with %s → %s = %q, want %q", tc.addr, tc.source, tc.target, got, tc.want)
		}
	}
}

func TestCanonical(t *testing.T) {
	same := [][]string{
		{"https://www.a.example/x/", "http://a.example/x?utm_source=rss&ref=hn"},
		{"https://arxiv.org/abs/2612.01234", "http://arxiv.org/pdf/2612.01234v3.pdf", "https://www.arxiv.org/html/2612.01234v1"},
		{"https://youtu.be/abcdefghijk", "https://www.youtube.com/watch?v=abcdefghijk&feature=share"},
	}
	for _, g := range same {
		for _, a := range g[1:] {
			if canonical(a) != canonical(g[0]) {
				t.Errorf("%s and %s are not the same: %s, %s", g[0], a, canonical(g[0]), canonical(a))
			}
		}
	}
	if canonical("https://news.ycombinator.com/item?id=1") == canonical("https://news.ycombinator.com/item?id=2") {
		t.Error("two addresses that differ in their query are the same")
	}
}

// TestPublicOnly checks that feeds cannot make the server open what only it
// can reach.
func TestPublicOnly(t *testing.T) {
	for addr, ok := range map[string]bool{
		"93.184.216.34:443": true, "[2606:2800:220:1::1]:443": true,
		"127.0.0.1:80": false, "10.0.0.5:80": false, "172.18.0.2:1200": false, "192.168.1.1:80": false,
		"169.254.169.254:80": false, "100.100.100.200:80": false, "[::1]:80": false, "[fd00::1]:80": false, "[::ffff:10.0.0.1]:80": false,
	} {
		if err := publicOnly("tcp", addr, nil); (err == nil) != ok {
			t.Errorf("publicOnly(%s) = %v", addr, err)
		}
	}
}

// TestDial checks that the guard is there with a proxy as well, which only
// the proxy's own address passes.
func TestDial(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if _, err := newFetcher("", false).get(t.Context(), srv.URL, "", ""); err == nil || !strings.Contains(err.Error(), "not a public address") {
		t.Errorf("an address of this machine: %v", err)
	}
	addr := srv.Listener.Addr().String()
	if _, err := dialPublic(nil)(t.Context(), "tcp", addr); err == nil {
		t.Error("dialled without a proxy")
	}
	c, err := dialPublic([]string{addr})(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("the proxy: %v", err)
	}
	c.Close()
}

// TestHubStays checks that RSSHub cannot send the server elsewhere.
func TestHubStays(t *testing.T) {
	web := &fakeWeb{pages: map[string]string{"hub.test/b": "[]", "169.254.169.254/key": "secret"}, moved: map[string]string{"hub.test/a": "http://169.254.169.254/key", "hub.test/c": "/b"}}
	f := web.fetcher(true)
	if p, err := f.get(t.Context(), "rsshub:/a", "", ""); err == nil {
		t.Errorf("followed: %s", p.body)
	}
	if _, err := f.get(t.Context(), "rsshub:/c", "", ""); err != nil {
		t.Errorf("within RSSHub: %v", err)
	}
}

// crowded counts how many requests it has at a time.
type crowded struct{ now, most atomic.Int32 }

func (c *crowded) RoundTrip(r *http.Request) (*http.Response, error) {
	n := c.now.Add(1)
	defer c.now.Add(-1)
	for old := c.most.Load(); n > old && !c.most.CompareAndSwap(old, n); old = c.most.Load() {
	}
	time.Sleep(20 * time.Millisecond)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("[]")), Request: r}, nil
}

// TestHubAtOnce checks that RSSHub gets few requests at a time, whichever
// sites they are for, and that one that waits gives up with its context.
func TestHubAtOnce(t *testing.T) {
	c := &crowded{}
	f := (&fakeWeb{}).fetcher(true)
	f.hubClient.Transport = c
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if _, err := f.get(t.Context(), fmt.Sprintf("rsshub:/site%d/x", i), "", ""); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := c.most.Load(); n != hubAtOnce {
		t.Errorf("%d requests at a time, want %d", n, hubAtOnce)
	}
	for range hubAtOnce {
		f.hubSlots <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := f.get(ctx, "rsshub:/late/x", "", ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a request without a place: %v", err)
	}
}

func TestSiteOf(t *testing.T) {
	for addr, want := range map[string]string{
		"https://export.arxiv.org/api/query?x=1": "export.arxiv.org",
		"rsshub:/bilibili/user/video/1":          "rsshub:bilibili",
		"rsshub:/zhihu/people/activities/x":      "rsshub:zhihu",
	} {
		if got := siteOf(addr); got != want {
			t.Errorf("siteOf(%s) = %s", addr, got)
		}
	}
}
