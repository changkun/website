// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"bytes"
	"cmp"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// What an item is, which the page shows and filters by.
const (
	mediaArticle  = "article"
	mediaVideo    = "video"
	mediaAudio    = "audio"
	mediaPictures = "pictures"
	mediaPaper    = "paper"
)

// media is what an item holds besides text.
type media struct {
	Kind     string `json:"kind"`
	Image    string `json:"image,omitempty"`    // the cover, shown through /news/thumb/
	Audio    string `json:"audio,omitempty"`    // a file the page can play
	Video    string `json:"video,omitempty"`    // a file the page can play
	Embed    string `json:"embed,omitempty"`    // a player of one of the hosts of embedHosts
	Seconds  int    `json:"seconds,omitempty"`  // of a video or audio
	Pictures int    `json:"pictures,omitempty"` // how many the text shows
	Minutes  int    `json:"minutes,omitempty"`  // to read the page
}

// embedHosts are the sites whose players the page may show. The page's
// Content-Security-Policy allows the same ones.
var embedHosts = []string{"https://www.youtube-nocookie.com", "https://player.bilibili.com", "https://player.vimeo.com"}

// media collects what a feed says about an item's media. Feeds use RSS
// enclosures, Media RSS, the iTunes tags, or pictures inside the text.
func (n *node) media(base *url.URL, raw string) media {
	var m media
	secs := seconds(n.text("duration"))
	for _, k := range n.all("enclosure") {
		m.file(absolute(base, k.attr("url")), k.attr("type"), "", secs)
	}
	for _, k := range n.all("link") { // Atom's enclosures
		if k.attr("rel") == "enclosure" {
			m.file(absolute(base, k.attr("href")), k.attr("type"), "", secs)
		}
	}
	for _, k := range n.all("image") {
		m.Image = cmp.Or(m.Image, absolute(base, cmp.Or(k.attr("href"), k.text("url"))))
	}
	groups := []*node{n}
	groups = append(groups, n.all("group")...)
	for _, g := range groups {
		for _, c := range g.all("content") {
			if !c.extension() {
				continue
			}
			m.file(absolute(base, c.attr("url")), c.attr("type"), c.attr("medium"), seconds(c.attr("duration")))
			if p := c.child("player"); p != nil {
				m.Embed = cmp.Or(m.Embed, embedOf(p.attr("url")))
			}
			if t := c.child("thumbnail"); t != nil {
				m.Image = cmp.Or(m.Image, absolute(base, t.attr("url")))
			}
		}
		if t := g.child("thumbnail"); t != nil {
			m.Image = cmp.Or(m.Image, absolute(base, t.attr("url")))
		}
	}
	m.pictures(base, raw)
	return m
}

// file adds a file attached to an item.
func (m *media) file(u, mime, medium string, secs int) {
	if u == "" {
		return
	}
	ext := ""
	if p, err := url.Parse(u); err == nil {
		ext = strings.ToLower(path.Ext(p.Path))
	}
	is := func(kind string, exts ...string) bool {
		return strings.HasPrefix(mime, kind+"/") || medium == kind || mime == "" && slices.Contains(exts, ext)
	}
	switch {
	case is("audio", ".mp3", ".m4a", ".ogg", ".opus", ".aac"):
		m.Audio = cmp.Or(m.Audio, u)
		m.Seconds = cmp.Or(m.Seconds, secs)
	case is("video", ".mp4", ".webm", ".m4v"):
		m.Video = cmp.Or(m.Video, u)
		m.Seconds = cmp.Or(m.Seconds, secs)
	case is("image", ".jpg", ".jpeg", ".png", ".webp", ".gif"):
		m.Image = cmp.Or(m.Image, u)
	}
}

// pictures counts the pictures in an item's text and takes the first as the
// cover if there is none. It also finds a player there, as RSSHub puts one.
func (m *media) pictures(base *url.URL, raw string) {
	if !strings.Contains(raw, "<") {
		return
	}
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return
	}
	for n := range doc.Descendants() {
		switch n.DataAtom {
		case atom.Img:
			if small(attr(n, "width")) || small(attr(n, "height")) { // counters and emoji
				continue
			}
			if u := absolute(base, cmp.Or(attr(n, "data-src"), attr(n, "src"))); u != "" {
				m.Pictures++
				m.Image = cmp.Or(m.Image, u)
			}
		case atom.Iframe:
			m.Embed = cmp.Or(m.Embed, embedOf(attr(n, "src")))
		case atom.Video:
			m.Image = cmp.Or(m.Image, absolute(base, attr(n, "poster")))
			m.file(absolute(base, attr(n, "src")), "video/", "", 0)
		case atom.Audio:
			m.file(absolute(base, attr(n, "src")), "audio/", "", 0)
		}
	}
}

func small(size string) bool {
	n, err := strconv.Atoi(strings.TrimSuffix(size, "px"))
	return err == nil && n < 48
}

// settle decides what kind of item this is, once its page and text are known.
func (m *media) settle(page, text string) {
	m.Embed = cmp.Or(embedOf(page), m.Embed)
	u, err := url.Parse(page)
	if err != nil {
		return
	}
	switch {
	case m.Kind != "":
	case embedOf(page) != "" || m.Video != "":
		m.Kind = mediaVideo
	case m.Audio != "":
		m.Kind = mediaAudio
	case isPaper(u):
		m.Kind = mediaPaper
	case m.Embed != "" && width(text) < 1200: // a post around a video, not an article with one in it
		m.Kind = mediaVideo
	case m.Pictures > 0 && width(text) < 280:
		m.Kind = mediaPictures
	default:
		m.Kind = mediaArticle
	}
	if m.Kind == mediaVideo && m.Image == "" {
		if id, ok := strings.CutPrefix(m.Embed, embedHosts[0]+"/embed/"); ok {
			m.Image = "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg"
		}
	}
}

func isPaper(u *url.URL) bool {
	h := strings.TrimPrefix(u.Hostname(), "www.")
	switch h {
	case "arxiv.org", "openreview.net", "doi.org", "dl.acm.org", "aclanthology.org", "biorxiv.org", "medrxiv.org", "osf.io", "ssrn.com", "papers.ssrn.com":
		return true
	}
	return strings.HasSuffix(strings.ToLower(u.Path), ".pdf")
}

var (
	youtubeID  = regexp.MustCompile(`^[\w-]{11}$`)
	bilibiliID = regexp.MustCompile(`^BV[0-9A-Za-z]{10}$`)
	vimeoID    = regexp.MustCompile(`^\d{5,12}$`)
	vimeoHash  = regexp.MustCompile(`^[0-9a-f]{6,20}$`)
)

// embedOf returns the address of the player for a page or player of YouTube,
// Bilibili or Vimeo, and "" for any other. It is built from the video's
// checked id, so nothing else of a feed's address reaches the page's frame.
func embedOf(page string) string {
	if strings.HasPrefix(page, "//") {
		page = "https:" + page
	}
	u, err := url.Parse(page)
	if err != nil {
		return ""
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	last := segs[len(segs)-1]
	switch strings.TrimPrefix(strings.TrimPrefix(u.Hostname(), "www."), "m.") {
	case "youtube.com", "youtube-nocookie.com", "youtu.be":
		id := u.Query().Get("v")
		if id == "" && (u.Hostname() == "youtu.be" || len(segs) == 2 && slices.Contains([]string{"embed", "shorts", "live", "v"}, segs[0])) {
			id = last
		}
		if youtubeID.MatchString(id) {
			return embedHosts[0] + "/embed/" + id
		}
	case "bilibili.com", "player.bilibili.com":
		id := u.Query().Get("bvid")
		if segs[0] == "video" && len(segs) > 1 {
			id = segs[1]
		}
		if bilibiliID.MatchString(id) {
			return embedHosts[1] + "/player.html?bvid=" + id + "&autoplay=0"
		}
	case "vimeo.com", "player.vimeo.com":
		if vimeoID.MatchString(last) {
			e := embedHosts[2] + "/video/" + last
			if h := u.Query().Get("h"); vimeoHash.MatchString(h) {
				e += "?h=" + h
			}
			return e
		}
	}
	return ""
}

var isoDuration = regexp.MustCompile(`^PT(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?$`)

// seconds reads a duration as feeds and pages write it: 5006, 24:40, 1:27:06
// or PT24M40S. It returns 0 for what it cannot read.
func seconds(s string) int {
	s = strings.TrimSpace(s)
	var parts []string
	if m := isoDuration.FindStringSubmatch(s); m != nil {
		parts = m[1:]
	} else {
		parts = strings.Split(s, ":")
	}
	if len(parts) > 3 {
		return 0
	}
	total := 0
	for _, p := range parts {
		n := 0
		if p != "" {
			f, err := strconv.ParseFloat(p, 64)
			if err != nil || !(f >= 0 && f < 1e6) {
				return 0
			}
			n = int(f)
		}
		total = total*60 + n
	}
	return total
}

var cssURL = regexp.MustCompile(`url\(['"]?([^'")]+)`)

func backgroundOf(base *url.URL, n *html.Node) string {
	if m := cssURL.FindStringSubmatch(attr(n, "style")); m != nil {
		return absolute(base, m[1])
	}
	return ""
}

// look is what an item's own page adds to what its feed said.
type look struct {
	text      string
	image     string
	seconds   int
	minutes   int
	published string
}

var lengthSeconds = regexp.MustCompile(`"lengthSeconds":"(\d+)"`)

func lookAt(p *page, max int) look {
	doc, err := html.Parse(bytes.NewReader(p.body))
	if err != nil {
		return look{}
	}
	l := look{
		image:     absolute(p.url, cmp.Or(metaContent(doc, "og:image"), metaContent(doc, "twitter:image"))),
		seconds:   seconds(cmp.Or(metaContent(doc, "og:video:duration"), metaContent(doc, "video:duration"))),
		published: cmp.Or(metaContent(doc, "article:published_time"), metaContent(doc, "datePublished"), metaContent(doc, "citation_publication_date"), metaContent(doc, "date")),
	}
	for n := range doc.Descendants() {
		switch {
		case l.published == "" && n.DataAtom == atom.Time:
			l.published = attr(n, "datetime")
		case l.seconds == 0 && attr(n, "itemprop") == "duration":
			l.seconds = seconds(attr(n, "content"))
		case l.published == "" && attr(n, "itemprop") == "datePublished":
			l.published = attr(n, "content")
		}
	}
	if m := lengthSeconds.FindSubmatch(p.body); l.seconds == 0 && m != nil && embedOf(p.url.String()) != "" {
		l.seconds = seconds(string(m[1]))
	}
	full := articleText(doc)
	if l.minutes = readingMinutes(full); l.minutes > 180 {
		l.minutes = 0 // a whole manual or changelog, not a piece to read
	}
	l.text = cut(full, max)
	return l
}

// readingMinutes is how long a text takes: 230 words or 400 Chinese
// characters a minute.
func readingMinutes(s string) int {
	han := 0
	for _, r := range s {
		if isHan(r) {
			han++
		}
	}
	words := 0
	for _, f := range strings.Fields(s) {
		if r, _ := utf8.DecodeRuneInString(f); !isHan(r) {
			words++
		}
	}
	m := float64(words)/230 + float64(han)/400
	if m < 0.5 {
		return 0
	}
	return int(m + 0.5)
}
