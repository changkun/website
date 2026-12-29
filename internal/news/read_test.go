// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func pageOf(addr, body string) *page {
	u, _ := url.Parse(addr)
	return &page{url: u, kind: "text/html", body: []byte(body)}
}

// TestReadFeedMedia checks that what a feed attaches to an item is found in
// each of the ways feeds do it.
func TestReadFeedMedia(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want media
	}{
		"podcast": {
			rss("P", `Episode 1 | https://pod.example/1 | 5 | <itunes:duration>1:27:06</itunes:duration><itunes:image href="/cover.jpg"/><enclosure url="https://cdn.example/1.mp3?x=1" type="audio/mpeg" length="1"/>`),
			media{Kind: mediaAudio, Audio: "https://cdn.example/1.mp3?x=1", Image: "https://feed.example/cover.jpg", Seconds: 5226},
		},
		"youtube": {
			`<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom" xmlns:media="http://search.yahoo.com/mrss/"><title>C</title><entry><title>V</title><link rel="alternate" href="https://www.youtube.com/watch?v=abcdefghijk"/><published>2026-12-28T10:00:00Z</published><media:group><media:content url="https://www.youtube.com/v/abcdefghijk?version=3" type="application/x-shockwave-flash"/><media:thumbnail url="https://i.ytimg.com/vi/abcdefghijk/hq.jpg"/><media:description>About</media:description></media:group></entry></feed>`,
			media{Kind: mediaVideo, Embed: "https://www.youtube-nocookie.com/embed/abcdefghijk", Image: "https://i.ytimg.com/vi/abcdefghijk/hq.jpg"},
		},
		"bilibili through RSSHub": {
			rss("B", `V | https://www.bilibili.com/video/BV1xx411c7mD | 5 | <description>&lt;iframe src="https://player.bilibili.com/player.html?bvid=BV1xx411c7mD"&gt;&lt;/iframe&gt;&lt;img src="https://i0.hdslb.com/c.jpg"&gt;</description>`),
			media{Kind: mediaVideo, Embed: "https://player.bilibili.com/player.html?bvid=BV1xx411c7mD", Image: "https://i0.hdslb.com/c.jpg"},
		},
		"video file": {
			rss("F", `V | https://a.example/v | 5 | <enclosure url="https://a.example/v.mp4" type="video/mp4"/>`),
			media{Kind: mediaVideo, Video: "https://a.example/v.mp4"},
		},
		"comic": {
			rss("X", `C | https://xkcd.example/1 | 5 | <description>&lt;img src="/1.png" alt="Hover"&gt;</description>`),
			media{Kind: mediaPictures, Image: "https://feed.example/1.png", Pictures: 1},
		},
		"paper": {
			rss("A", `T | https://arxiv.org/abs/2612.01234v2 | 5 | <description>Abstract.</description>`),
			media{Kind: mediaPaper},
		},
	} {
		t.Run(name, func(t *testing.T) {
			l, err := readFeed(pageOf("https://feed.example/rss", tc.body))
			if err != nil || len(l.entries) != 1 {
				t.Fatalf("readFeed = %v, %v", l, err)
			}
			got := l.entries[0].Media
			got.Embed, _, _ = strings.Cut(got.Embed, "&")
			if got.Kind != tc.want.Kind || got.Audio != tc.want.Audio || got.Video != tc.want.Video || got.Embed != tc.want.Embed || got.Image != tc.want.Image || got.Seconds != tc.want.Seconds || got.Pictures < tc.want.Pictures {
				t.Errorf("media = %+v, want %+v", got, tc.want)
			}
			if l.entries[0].Time.IsZero() {
				t.Error("the item has no time")
			}
		})
	}
}

// TestReaders reads what each kind of source answers.
func TestReaders(t *testing.T) {
	for _, tc := range []struct {
		name, kind, addr, body string
		title, url, discuss    string
		points                 int
		at                     string
	}{
		{"hn", kindHN, "https://hn.algolia.com/", `{"hits":[{"objectID":"1","title":"A story","url":"https://a.example/x","points":42,"created_at":"2026-12-28T06:40:00Z"},{"objectID":"2","title":"Ask HN: Q","points":7,"created_at":"2026-12-28T06:40:00Z","story_text":"Text"}]}`,
			"A story", "https://a.example/x", "https://news.ycombinator.com/item?id=1", 42, "2026-12-28T06:40:00Z"},
		{"lobsters", kindLobsters, "https://lobste.rs/newest.json", `[{"title":"B","url":"https://b.example/","comments_url":"https://lobste.rs/s/x","score":9,"created_at":"2026-12-28T06:40:00Z","tags":["go"]}]`,
			"B", "https://b.example/", "https://lobste.rs/s/x", 9, "2026-12-28T06:40:00Z"},
		{"json feed", kindFeed, "https://j.example/feed.json", `{"version":"https://jsonfeed.org/version/1.1","title":"J","items":[{"id":"1","url":"/p","title":"C","content_html":"<p>Hi</p>","date_published":"2026-12-28T06:40:00Z"}]}`,
			"C", "https://j.example/p", "", none, "2026-12-28T06:40:00Z"},
		{"telegram", kindTelegram, "https://t.me/s/c", `<div class="tgme_widget_message" data-post="c/7"><div class="tgme_widget_message_text js-message_text">First line.<br>More.</div><a class="tgme_widget_message_date" href="https://t.me/c/7"><time datetime="2026-12-28T06:40:00+00:00">x</time></a></div>`,
			"First line.", "https://t.me/c/7", "", none, "2026-12-28T06:40:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, err := readers[tc.kind](pageOf(tc.addr, tc.body))
			if err != nil || len(l.entries) == 0 {
				t.Fatalf("got %v, %v", l, err)
			}
			e := l.entries[0]
			if !strings.HasPrefix(e.Title, tc.title) || e.URL != tc.url || e.Discuss != tc.discuss || e.Points != tc.points || e.Time.UTC().Format(time.RFC3339) != tc.at {
				t.Errorf("got %+v", e)
			}
		})
	}
}

// TestReadPage watches a page without a feed: its list of posts is found
// among its other links.
func TestReadPage(t *testing.T) {
	body := `<title>Lab</title><nav><a href="/about">About us here</a><a href="/jobs">All open jobs</a></nav><main>` +
		`<a href="/news/one"><h3>The first long title</h3></a><a href="/news/two"><h3>The second long title</h3></a>` +
		`<a href="/news/three"><h3>The third long title</h3></a><a href="/news/four"><h3>The fourth long title</h3></a></main>`
	l, err := readPage(pageOf("https://lab.example/news", body))
	if err != nil || len(l.entries) != 4 || l.entries[0].URL != "https://lab.example/news/one" || l.entries[0].Title != "The first long title" {
		t.Fatalf("got %+v, %v", l, err)
	}
	if _, err := readPage(pageOf("https://lab.example/", `<p>Nothing to list.</p>`)); err == nil {
		t.Error("a page without a list was read")
	}
}

func TestToUTF8(t *testing.T) {
	gbk, _ := simplifiedchinese.GBK.NewEncoder().String(`<?xml version="1.0" encoding="gb2312"?><rss><channel><title>中文</title></channel></rss>`)
	l, err := readFeed(&page{url: &url.URL{}, body: toUTF8([]byte(gbk), "text/xml")})
	if err != nil || l.title != "中文" {
		t.Errorf("got %+v, %v", l, err)
	}
}

func TestSeconds(t *testing.T) {
	for in, want := range map[string]int{"": 0, "90": 90, "24:40": 1480, "1:27:06": 5226, "PT1H2M3S": 3723, "PT45S": 45, "soon": 0} {
		if got := seconds(in); got != want {
			t.Errorf("seconds(%q) = %d, want %d", in, got, want)
		}
	}
}

// TestLookAt takes the length, the date and the text from an item's page.
func TestLookAt(t *testing.T) {
	l := lookAt(pageOf("https://a.example/p", `<head><meta property="og:image" content="/c.png"><meta property="article:published_time" content="2026-12-20T10:00:00Z"></head><body><nav>Menu</nav><article><p>`+strings.Repeat("word ", 700)+`</p></article></body>`), 6000)
	if l.image != "https://a.example/c.png" || l.minutes < 2 || l.minutes > 4 || l.published == "" || strings.Contains(l.text, "Menu") || !strings.HasPrefix(l.text, "word") {
		t.Errorf("got %+v", l)
	}
}
