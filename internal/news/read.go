// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"bytes"
	"cmp"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// entry is an item as a source lists it.
type entry struct {
	Title   string
	URL     string
	Text    string    // an excerpt, plain
	Time    time.Time // zero if the source does not say
	Points  int       // votes, or none
	Discuss string    // the page where it is discussed
	Media   media
}

// none is a number of votes the source does not give, which is not 0.
const none = -1

// The kinds of sources.
const (
	kindFeed     = "feed"     // RSS, Atom, RDF or JSON Feed
	kindPage     = "page"     // a page without a feed, watched for new links
	kindHN       = "hn"       // Hacker News by date, not its front page
	kindLobsters = "lobsters" // Lobsters by date
	kindHF       = "hfpapers" // Hugging Face's daily papers
	kindTelegram = "telegram" // a public Telegram channel
)

// listing is what a source holds now.
type listing struct {
	title   string
	site    string
	entries []entry
}

// readers read each kind's answer.
var readers = map[string]func(*page) (*listing, error){
	kindFeed: readFeed, kindPage: readPage, kindHN: readHN,
	kindLobsters: readLobsters, kindHF: readHF, kindTelegram: readTelegram,
}

var errNotFeed = errors.New("not a feed")

// readFeed reads RSS, Atom, RDF and JSON Feed.
func readFeed(p *page) (*listing, error) {
	body := bytes.TrimSpace(p.body)
	if bytes.HasPrefix(body, []byte("{")) {
		return readJSONFeed(p)
	}
	if !bytes.HasPrefix(body, []byte("<")) {
		return nil, errNotFeed
	}
	var root node
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil } // it is UTF-8 by now
	err := dec.Decode(&root)
	switch strings.ToLower(root.XMLName.Local) {
	case "rss", "rdf", "feed":
	default:
		return nil, errNotFeed
	}
	head := &root
	if ch := root.child("channel"); ch != nil {
		head = ch
	}
	l := &listing{title: clean(head.text("title")), site: head.link(p.url)}
	items := slices.Concat(head.all("item"), head.all("entry"))
	if head != &root {
		items = append(items, root.all("item")...) // RDF lists them beside the channel
	}
	for _, it := range items {
		e := entry{Title: clean(it.text("title")), URL: it.link(p.url), Points: none}
		for _, k := range []string{"published", "pubdate", "date", "issued", "updated", "modified"} {
			if e.Time = parseTime(it.text(k)); !e.Time.IsZero() {
				break
			}
		}
		var raw string // the longest of the texts, as HTML
		for _, k := range []string{"encoded", "content", "description", "summary"} {
			if t := it.text(k); len(t) > len(raw) {
				raw = t
			}
		}
		e.Text = clean(raw)
		if g := it.child("group"); g != nil && e.Text == "" { // YouTube
			e.Text = clean(g.text("description"))
		}
		e.Media = it.media(p.url, raw)
		e.Discuss = absolute(p.url, it.text("comments"))
		if e.URL == "" { // some podcasts name only the file
			e.URL = cmp.Or(e.Media.Audio, e.Media.Video)
		}
		if e.Title == "" {
			e.Title = cut(e.Text, 80) // a post without a title, as on Mastodon
		}
		if e.Title == "" && e.Media.Pictures > 0 {
			e.Title = fmt.Sprintf("%d pictures from %s", e.Media.Pictures, l.title)
		}
		if e.Title != "" && e.URL != "" {
			e.Media.settle(e.URL, e.Text)
			l.entries = append(l.entries, e)
		}
	}
	if err != nil && len(l.entries) == 0 {
		return nil, fmt.Errorf("the feed is broken: %w", err)
	}
	return l, nil
}

// node is any XML element. Feeds mix namespaces freely, so elements are
// looked up by their local names, those without a prefix first.
type node struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
	Text    string     `xml:",chardata"`
	Kids    []*node    `xml:",any"`
}

func (n *node) all(name string) []*node {
	var out []*node
	for _, k := range n.Kids {
		if strings.EqualFold(k.XMLName.Local, name) {
			out = append(out, k)
		}
	}
	return out
}

// extension reports whether n is from a namespace that adds to a feed, such
// as media:title or itunes:summary.
func (n *node) extension() bool {
	return strings.Contains(n.XMLName.Space, "itunes") || strings.Contains(n.XMLName.Space, "mrss") || strings.Contains(n.XMLName.Space, "media")
}

func (n *node) child(name string) *node {
	ks := n.all(name)
	for _, k := range ks {
		if !k.extension() {
			return k
		}
	}
	if len(ks) > 0 {
		return ks[0]
	}
	return nil
}

func (n *node) text(name string) string {
	k := n.child(name)
	if k == nil {
		return ""
	}
	var b strings.Builder
	k.write(&b)
	return strings.TrimSpace(b.String())
}

func (n *node) write(b *strings.Builder) {
	b.WriteString(n.Text)
	for _, k := range n.Kids {
		b.WriteByte(' ')
		k.write(b)
	}
}

func (n *node) attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// link is the page n is about: Atom's alternate link, RSS's link, or a guid
// that is an address.
func (n *node) link(base *url.URL) string {
	first := ""
	for _, l := range n.all("link") {
		href := cmp.Or(l.attr("href"), strings.TrimSpace(l.Text))
		if rel := l.attr("rel"); rel == "" || rel == "alternate" {
			if u := absolute(base, href); u != "" {
				return u
			}
		} else if rel != "self" && rel != "hub" && rel != "enclosure" {
			first = cmp.Or(first, href)
		}
	}
	if g := n.text("guid"); strings.HasPrefix(g, "http") {
		return absolute(base, g)
	}
	return absolute(base, first)
}

// absolute resolves ref against base, and returns "" unless the result is a
// web address: a feed must not be able to put javascript: in a link.
func absolute(base *url.URL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return ""
	}
	return u.String()
}

func readJSONFeed(p *page) (*listing, error) {
	var f struct {
		Version  string `json:"version"`
		Title    string `json:"title"`
		HomePage string `json:"home_page_url"`
		Items    []struct {
			URL     string `json:"url"`
			Title   string `json:"title"`
			Text    string `json:"content_text"`
			HTML    string `json:"content_html"`
			Summary string `json:"summary"`
			Date    string `json:"date_published"`
			Image   string `json:"image"`
			Files   []struct {
				URL     string  `json:"url"`
				Type    string  `json:"mime_type"`
				Seconds float64 `json:"duration_in_seconds"`
			} `json:"attachments"`
		} `json:"items"`
	}
	if err := json.Unmarshal(p.body, &f); err != nil || !strings.Contains(f.Version, "jsonfeed.org") {
		return nil, errNotFeed
	}
	l := &listing{title: clean(f.Title), site: absolute(p.url, f.HomePage)}
	for _, it := range f.Items {
		e := entry{Title: clean(it.Title), URL: absolute(p.url, it.URL), Text: cmp.Or(clean(it.Text), clean(it.HTML), clean(it.Summary)), Time: parseTime(it.Date), Points: none}
		e.Title = cmp.Or(e.Title, cut(e.Text, 80))
		e.Media.Image = absolute(p.url, it.Image)
		for _, f := range it.Files {
			e.Media.file(absolute(p.url, f.URL), f.Type, "", int(f.Seconds))
		}
		e.Media.pictures(p.url, it.HTML)
		if e.Title != "" && e.URL != "" {
			e.Media.settle(e.URL, e.Text)
			l.entries = append(l.entries, e)
		}
	}
	return l, nil
}

func readHN(p *page) (*listing, error) {
	var r struct {
		Hits []struct {
			ID     string `json:"objectID"`
			Title  string `json:"title"`
			URL    string `json:"url"`
			Text   string `json:"story_text"`
			Points int    `json:"points"`
			Time   string `json:"created_at"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(p.body, &r); err != nil {
		return nil, err
	}
	l := &listing{title: "Hacker News", site: "https://news.ycombinator.com/"}
	for _, h := range r.Hits {
		d := "https://news.ycombinator.com/item?id=" + h.ID
		e := entry{Title: clean(h.Title), URL: cmp.Or(absolute(nil, h.URL), d), Text: clean(h.Text), Time: parseTime(h.Time), Points: h.Points, Discuss: d}
		e.Media.settle(e.URL, e.Text)
		l.entries = append(l.entries, e)
	}
	return l, nil
}

func readLobsters(p *page) (*listing, error) {
	var r []struct {
		Title    string `json:"title"`
		URL      string `json:"url"`
		Text     string `json:"description_plain"`
		Score    int    `json:"score"`
		Time     string `json:"created_at"`
		Comments string `json:"comments_url"`
	}
	if err := json.Unmarshal(p.body, &r); err != nil {
		return nil, err
	}
	l := &listing{title: "Lobsters", site: "https://lobste.rs/"}
	for _, h := range r {
		d := absolute(nil, h.Comments)
		e := entry{Title: clean(h.Title), URL: cmp.Or(absolute(nil, h.URL), d), Text: clean(h.Text), Time: parseTime(h.Time), Points: max(0, h.Score), Discuss: d}
		e.Media.settle(e.URL, e.Text)
		l.entries = append(l.entries, e)
	}
	return l, nil
}

func readHF(p *page) (*listing, error) {
	var r []struct {
		Paper struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			Summary string `json:"summary"`
			Upvotes int    `json:"upvotes"`
			Listed  string `json:"submittedOnDailyAt"`
		} `json:"paper"`
		Published string `json:"publishedAt"`
	}
	if err := json.Unmarshal(p.body, &r); err != nil {
		return nil, err
	}
	l := &listing{title: "Hugging Face papers", site: "https://huggingface.co/papers"}
	for _, h := range r {
		if h.Paper.ID == "" {
			continue
		}
		l.entries = append(l.entries, entry{Title: clean(h.Paper.Title), URL: "https://arxiv.org/abs/" + url.PathEscape(h.Paper.ID), Text: clean(h.Paper.Summary),
			Time: parseTime(cmp.Or(h.Paper.Listed, h.Published)), Points: h.Paper.Upvotes, Discuss: "https://huggingface.co/papers/" + url.PathEscape(h.Paper.ID),
			Media: media{Kind: mediaPaper}})
	}
	return l, nil
}

// readTelegram reads the page t.me/s/<channel>, where a public channel shows
// its last posts.
func readTelegram(p *page) (*listing, error) {
	doc, err := html.Parse(bytes.NewReader(p.body))
	if err != nil {
		return nil, err
	}
	l := &listing{title: metaContent(doc, "og:title"), site: strings.Replace(p.url.String(), "/s/", "/", 1)}
	for n := range doc.Descendants() {
		post := attr(n, "data-post")
		if post == "" {
			continue
		}
		e := entry{URL: "https://t.me/" + post, Points: none}
		for k := range n.Descendants() {
			if hasClass(k, "js-message_text") && e.Text == "" {
				e.Text = textOf(k)
			}
			if k.DataAtom == atom.Time && attr(k, "datetime") != "" {
				e.Time = parseTime(attr(k, "datetime"))
			}
			if hasClass(k, "tgme_widget_message_photo_wrap") {
				e.Media.Pictures++
				e.Media.Image = cmp.Or(e.Media.Image, backgroundOf(p.url, k))
			}
			if hasClass(k, "tgme_widget_message_video_thumb") {
				e.Media.Kind = mediaVideo
				e.Media.Image = cmp.Or(e.Media.Image, backgroundOf(p.url, k))
			}
			if hasClass(k, "message_video_duration") {
				e.Media.Seconds = seconds(textOf(k))
			}
		}
		if e.Title = cut(e.Text, 80); e.Title != "" {
			e.Media.settle(e.URL, e.Text)
			l.entries = append(l.entries, e)
		}
	}
	if len(l.entries) == 0 {
		return nil, errors.New("the channel shows no posts to the public")
	}
	return l, nil
}

// readPage finds the list of articles on a page that has no feed: of all
// groups of links set the same way, the one with the most text. Its entries
// have no date; an entry counts as new when it was not there before.
func readPage(p *page) (*listing, error) {
	doc, err := html.Parse(bytes.NewReader(p.body))
	if err != nil {
		return nil, err
	}
	type group struct {
		entries []entry
		at      map[string]int
		weight  int
	}
	groups := map[string]*group{}
	var best *group
	for n := range doc.Descendants() {
		if n.DataAtom != atom.A || within(n, atom.Nav, atom.Footer, atom.Header) {
			continue
		}
		u := absolute(p.url, attr(n, "href"))
		if u == "" || canonical(u) == canonical(p.url.String()) {
			continue
		}
		title := textOf(n)
		for k := range n.Descendants() {
			if k.DataAtom == atom.H1 || k.DataAtom == atom.H2 || k.DataAtom == atom.H3 || k.DataAtom == atom.H4 {
				title = textOf(k)
				break
			}
		}
		title = cut(title, 200)
		if width(title) < 12 {
			continue
		}
		key := shape(n)
		g := groups[key]
		if g == nil {
			g = &group{at: map[string]int{}}
			groups[key] = g
		}
		if i, ok := g.at[u]; ok {
			if len(title) > len(g.entries[i].Title) {
				g.entries[i].Title = title
			}
			continue
		}
		g.at[u] = len(g.entries)
		e := entry{Title: title, URL: u, Points: none}
		for k := range n.Descendants() { // the picture of a card
			if k.DataAtom == atom.Img {
				e.Media.Image = absolute(p.url, cmp.Or(attr(k, "data-src"), attr(k, "src")))
				break
			}
		}
		e.Media.settle(u, "")
		g.entries = append(g.entries, e)
		g.weight += min(width(title), 80)
		if best == nil || g.weight > best.weight {
			best = g
		}
	}
	if best == nil || len(best.entries) < 3 {
		return nil, errors.New("the page has no list of articles")
	}
	return &listing{title: cmp.Or(titleOf(doc), p.url.Host), site: p.url.String(), entries: best.entries}, nil
}

// shape describes where n stands: the elements around it and their first
// classes. The links of one list share it.
func shape(n *html.Node) string {
	var b strings.Builder
	for i, k := 0, n; k != nil && i < 5; i, k = i+1, k.Parent {
		c, _, _ := strings.Cut(strings.TrimSpace(attr(k, "class")), " ")
		b.WriteString(k.Data + "." + c + "<")
	}
	return b.String()
}

// width is the length of s on screen, where a Chinese character is as wide
// as two letters.
func width(s string) int {
	n := 0
	for _, r := range s {
		n++
		if isHan(r) {
			n++
		}
	}
	return n
}

func isHan(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// articleText returns the text of a page's article, or the page's own
// description if it shows none.
func articleText(doc *html.Node) string {
	root := doc
	for _, a := range []atom.Atom{atom.Article, atom.Main} {
		for n := range doc.Descendants() {
			if n.DataAtom == a {
				root = n
				break
			}
		}
		if root != doc {
			break
		}
	}
	var b strings.Builder
	for n := range root.Descendants() {
		switch n.DataAtom {
		case atom.P, atom.Li, atom.Blockquote, atom.H2, atom.H3, atom.Pre:
			if within(n, atom.Nav, atom.Footer, atom.Aside, atom.Blockquote, atom.Li) {
				continue
			}
			if t := textOf(n); width(t) > 20 {
				b.WriteString(t + "\n")
			}
		}
	}
	about := cmp.Or(metaContent(doc, "og:description"), metaContent(doc, "description"))
	if t := strings.TrimSpace(b.String()); len(t) > len(about) {
		return t
	}
	return about
}

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, c string) bool {
	return slices.Contains(strings.Fields(attr(n, "class")), c)
}

func within(n *html.Node, tags ...atom.Atom) bool {
	for k := n.Parent; k != nil; k = k.Parent {
		if slices.Contains(tags, k.DataAtom) && k.DataAtom != 0 {
			return true
		}
	}
	return false
}

func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			b.WriteString(n.Data)
		case n.DataAtom == atom.Script || n.DataAtom == atom.Style || n.DataAtom == atom.Noscript || n.DataAtom == atom.Svg:
			return
		case n.DataAtom == atom.Br || n.DataAtom == atom.P || n.DataAtom == atom.Div || n.DataAtom == atom.Li:
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func titleOf(doc *html.Node) string {
	for n := range doc.Descendants() {
		if n.DataAtom == atom.Title {
			return textOf(n)
		}
	}
	return ""
}

func metaContent(doc *html.Node, name string) string {
	for n := range doc.Descendants() {
		if n.DataAtom == atom.Meta && (attr(n, "property") == name || attr(n, "name") == name) {
			return strings.TrimSpace(attr(n, "content"))
		}
	}
	return ""
}

// clean turns the HTML or text of a feed's field into one line of text.
func clean(s string) string {
	for range 2 { // titles are often escaped twice
		if !strings.ContainsAny(s, "<&") {
			break
		}
		if strings.Contains(s, "<") {
			if n, err := html.Parse(strings.NewReader(s)); err == nil {
				s = textOf(n)
				continue
			}
		}
		s = html.UnescapeString(s)
	}
	return strings.Join(strings.Fields(s), " ")
}

// cut shortens s to max characters, at a space if one is near.
func cut(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	s = string([]rune(s)[:max-1])
	if i := strings.LastIndexByte(s, ' '); i > len(s)*3/4 {
		s = s[:i]
	}
	return strings.TrimRight(s, " ,;:，、；：") + "…"
}

var timeLayouts = []string{
	time.RFC3339, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05", "2006-01-02T15:04Z07:00", "2006-01-02 15:04:05 -0700", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02", "2006/01/02 15:04:05", "2006/01/02",
	"Mon, 2 Jan 2006 15:04:05 MST", "Mon, 2 January 2006 15:04:05 -0700", "2 Jan 2006", "January 2, 2006",
}

var zoneNote = regexp.MustCompile(`\s*\([^)]*\)$`)

// parseTime reads the dates found in feeds. It returns the zero time for
// what it cannot read.
func parseTime(s string) time.Time {
	s = zoneNote.ReplaceAllString(strings.TrimSpace(s), "")
	if s == "" {
		return time.Time{}
	}
	if t, err := mail.ParseDate(s); err == nil {
		return t.UTC()
	}
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
