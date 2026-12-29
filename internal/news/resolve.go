// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// hnAPI lists Hacker News stories by date. The few votes it asks for only
// keep spam out; what is popular does not decide what is seen.
const hnAPI = "https://hn.algolia.com/api/v1/search_by_date?tags=story&hitsPerPage=200&numericFilters=points%3E10"

func arxivAPI(category string) string { return arxivQuery("cat:" + category) }

func arxivQuery(q string) string {
	return "https://export.arxiv.org/api/query?sortBy=submittedDate&sortOrder=descending&max_results=60&search_query=" + url.QueryEscape(q)
}

// guess is one way to read what the owner typed, before it is tried.
type guess struct {
	Source
	how  string
	rank int // the lowest that works is offered first
}

// option is a guess that worked, with what it lists now.
type option struct {
	Source
	How     string
	Entries []entry
	rank    int
}

// attempt is a guess that did not work.
type attempt struct{ What, Err string }

// found is the answer to one thing the owner typed.
type found struct {
	Input   string
	Options []*option // the best first
	Tried   []attempt
	Hints   []string // pages of the same site that can be read
}

// The order in which working options are offered.
const (
	rankKnown = 10 * iota // an address this package knows
	rankFeed              // the address is a feed
	rankAnnounced
	rankGuessed // a feed at a usual place beside the address
	rankHub
	rankRoot // a feed of the whole site, when a part of it was asked for
	rankPage
)

// findTimeout is for one input, findAllTimeout for all of a request.
// Cloudflare, which is in front of the server, gives an answer 100 seconds.
const (
	findTimeout    = 80 * time.Second
	findAllTimeout = 90 * time.Second
)

// find works out how to read input: a web address, a handle, an arXiv
// category, an RSSHub route, or words to search for.
func (f *fetcher) find(ctx context.Context, input string) *found {
	ctx, cancel := context.WithTimeout(ctx, findTimeout)
	defer cancel()
	out := &found{Input: input}
	addr, known := expand(input)
	if len(known) > 0 {
		f.try(ctx, out, known)
		if len(out.Options) > 0 || addr == "" {
			return out
		}
	}
	if addr == "" {
		out.Tried = append(out.Tried, attempt{"", "this is not an address"})
		return out
	}
	if embedOf(addr) != "" {
		return f.findAuthor(ctx, out, addr)
	}
	p, err := f.get(ctx, addr, "", "")
	if p != nil && embedOf(p.url.String()) != "" { // a short link to a video, whose page may refuse
		return f.findAuthor(ctx, out, p.url.String())
	}
	if err == nil {
		if l, err := readFeed(p); err == nil {
			g := guess{Source: Source{Kind: kindFeed, URL: addr}, how: "Feed", rank: rankFeed}
			out.Options = append(out.Options, g.works(l))
			return out
		}
	}
	u, _ := url.Parse(addr)
	at := []*url.URL{u}
	var guesses []guess
	if err != nil {
		out.Tried = append(out.Tried, attempt{"Opening " + addr, err.Error()})
	} else {
		if u.Host != p.url.Host || u.Path != p.url.Path { // a short link, a page that moved, or a wall
			at = append(at, p.url)
			_, known := expand(p.url.String())
			guesses = append(guesses, known...)
		}
		guesses = append(guesses, announced(p)...)
	}
	if u.Hostname() == "mp.weixin.qq.com" {
		if err != nil {
			return out
		}
		return f.findWeChat(ctx, out, p)
	}
	var gone *statusError // then a feed of the whole site is not what was asked for
	if len(guesses) == 0 && !(errors.As(err, &gone) && (gone.code == http.StatusNotFound || gone.code == http.StatusGone)) {
		if err == nil {
			guesses = linked(p)
		}
		guesses = append(guesses, usualPlaces(u)...)
	}
	routes, popular, hints, herr := f.routes(ctx, at)
	guesses = append(guesses, routes...)
	out.Tried = append(out.Tried, popular...)
	if herr != nil {
		out.Tried = append(out.Tried, attempt{"RSSHub", herr.Error()})
	}
	f.try(ctx, out, guesses)
	if len(out.Options) > 0 {
		return out
	}
	out.Hints = hints
	if err == nil && feedOfOthers(at) {
		out.Tried = append(out.Tried, attempt{"The page itself", "the site picks what this page shows, so it is not watched"})
	} else if err == nil {
		g := guess{Source: Source{Kind: kindPage, URL: addr}, how: "The page itself, watched for new links", rank: rankPage}
		if l, err := readPage(p); err != nil {
			out.Tried = append(out.Tried, attempt{"The page itself", err.Error()})
		} else {
			out.Options = append(out.Options, g.works(l))
		}
	}
	return out
}

// feedOfOthers reports whether a page is filled by a site's recommendations,
// which its site or a part of its path tells. Watching it for new links would
// bring in what this package is there to avoid.
func feedOfOthers(at []*url.URL) bool {
	for _, u := range at {
		if slices.ContainsFunc(strings.Split(strings.ToLower(u.Path), "/"), popularPart.MatchString) {
			return true
		}
		for _, h := range []string{"reddit.com", "youtube.com", "bilibili.com", "x.com", "twitter.com", "zhihu.com", "weibo.com", "weibo.cn", "douyin.com", "tiktok.com", "xiaohongshu.com", "instagram.com", "facebook.com", "linkedin.com", "toutiao.com", "threads.net", "threads.com"} {
			if host := strings.ToLower(u.Hostname()); host == h || strings.HasSuffix(host, "."+h) {
				return true
			}
		}
	}
	return false
}

// findAuthor offers the channel of the person who made the video at addr.
func (f *fetcher) findAuthor(ctx context.Context, out *found, addr string) *found {
	embed := embedOf(addr)
	fail := func(err string) *found {
		out.Tried = append(out.Tried, attempt{"The video's channel", err + "; paste the channel's own address instead"})
		return out
	}
	if v, ok := strings.CutPrefix(embed, embedHosts[1]+"/player.html?bvid="); ok {
		id, _, _ := strings.Cut(v, "&")
		mid, _, err := f.bilibili(ctx, id)
		if err != nil {
			return fail(err.Error())
		}
		ch := f.find(ctx, fmt.Sprintf("https://space.bilibili.com/%d", mid))
		ch.Input = out.Input
		return ch
	}
	// YouTube and Vimeo answer this one even when they refuse the page.
	api := "https://www.youtube.com/oembed?format=json&url="
	if strings.HasPrefix(embed, embedHosts[2]) {
		api = "https://vimeo.com/api/oembed.json?url="
	}
	p, err := f.get(ctx, api+url.QueryEscape(addr), "", "")
	if err != nil {
		return fail(err.Error())
	}
	var r struct {
		Author string `json:"author_url"`
	}
	if json.Unmarshal(p.body, &r) != nil || absolute(nil, r.Author) == "" {
		return fail("the site does not name it")
	}
	ch := f.find(ctx, r.Author)
	ch.Input = out.Input
	return ch
}

// bilibili asks who made a video and how long it is.
func (f *fetcher) bilibili(ctx context.Context, id string) (maker int64, secs int, err error) {
	p, err := f.get(ctx, "https://api.bilibili.com/x/web-interface/view?bvid="+url.QueryEscape(id), "", "")
	if err != nil {
		return 0, 0, err
	}
	var r struct {
		Message string `json:"message"`
		Data    struct {
			Duration int `json:"duration"`
			Owner    struct {
				ID int64 `json:"mid"`
			} `json:"owner"`
		} `json:"data"`
	}
	if err := json.Unmarshal(p.body, &r); err != nil {
		return 0, 0, err
	}
	if r.Data.Owner.ID == 0 {
		return 0, 0, fmt.Errorf("Bilibili says %s", r.Message)
	}
	return r.Data.Owner.ID, r.Data.Duration, nil
}

// try fetches guesses at the same time and adds each to out as an option or
// as an attempt.
func (f *fetcher) try(ctx context.Context, out *found, guesses []guess) {
	type result struct {
		opt *option
		err error
	}
	results := make([]result, len(guesses))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	for i, g := range guesses {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if g.Kind == kindApple || g.Kind == kindWeChat {
				if err := f.lookUp(ctx, &g.Source); err != nil {
					results[i].err = err
					return
				}
			}
			l, err := f.list(ctx, &g.Source)
			if err == nil && len(l.entries) == 0 && g.rank != rankKnown {
				err = errors.New("the feed is empty")
			}
			// WordPress answers /page/feed with a feed of comments, whose
			// only entry is the page.
			if err == nil && len(l.entries) == 1 && l.entries[0].Time.IsZero() && (g.rank == rankGuessed || g.rank == rankRoot) {
				err = errors.New("the feed has nothing but its page")
			}
			if err != nil {
				results[i].err = err
				return
			}
			results[i].opt = g.works(l)
		})
	}
	wg.Wait()
	seen := map[string]bool{}
	for i, r := range results {
		if r.err != nil {
			// A feed that is not where it might have been is no news.
			if guesses[i].rank != rankGuessed && guesses[i].rank != rankRoot {
				out.Tried = append(out.Tried, attempt{guesses[i].how, r.err.Error()})
			}
			continue
		}
		key := "" // two addresses with the same items are one source
		for _, e := range r.opt.Entries[:min(3, len(r.opt.Entries))] {
			key += canonical(e.URL) + " "
		}
		if key != "" && seen[key] {
			continue
		}
		seen[key] = true
		out.Options = append(out.Options, r.opt)
	}
	slices.SortStableFunc(out.Options, func(a, b *option) int { return cmp.Compare(a.rank, b.rank) })
}

// siteInName is what RSSHub and some sites add to the name of an account.
var siteInName = regexp.MustCompile(`(?i)\s*(的\s*(bilibili\s*空间|微博|知乎.{0,4}|小红书.{0,4})|-\s*YouTube)$`)

func (g guess) works(l *listing) *option {
	o := &option{Source: g.Source, How: g.how, Entries: l.entries, rank: g.rank}
	o.Name = cmp.Or(o.Name, l.title)
	if u, err := url.Parse(o.URL); err == nil {
		o.Name = cmp.Or(o.Name, u.Host)
	}
	o.Name = cut(siteInName.ReplaceAllString(o.Name, ""), 80)
	o.Site = cmp.Or(o.Site, l.site)
	if o.Trust == 0 {
		o.Trust = defaultTrust
	}
	slices.SortStableFunc(o.Entries, func(a, b entry) int { return b.Time.Compare(a.Time) })
	o.ID = sourceID(&o.Source)
	return o
}

// list fetches a source once and reads it.
func (f *fetcher) list(ctx context.Context, s *Source) (*listing, error) {
	p, err := f.get(ctx, s.URL, "", "")
	if err != nil {
		return nil, err
	}
	return readers[s.Kind](p)
}

var (
	mastodonHandle = regexp.MustCompile(`^@?([\w.-]+)@([\w-]+(?:\.[\w-]+)+)$`)
	arxivCategory  = regexp.MustCompile(`^(?:cs|math|stat|eess|econ|q-bio|q-fin|astro-ph|cond-mat|physics|nlin)\.[A-Za-z-]{2,}$`)
	hostLike       = regexp.MustCompile(`^[\p{L}\p{N}-]+(\.[\p{L}\p{N}-]+)+(:\d+)?([/?#].*)?$`)
	podcastID      = regexp.MustCompile(`/id(\d+)`)
	hubHost        = regexp.MustCompile(`^https?://(?:www\.)?rsshub\.app(/.+)$`)
)

// expand turns what the owner typed into the web address to open, and the
// ways this package knows to read it.
func expand(input string) (addr string, known []guess) {
	in := strings.TrimSpace(input)
	one := func(kind, u, how string) []guess {
		return []guess{{Source: Source{Kind: kind, URL: u}, how: how, rank: rankKnown}}
	}
	if m := hubHost.FindStringSubmatch(in); m != nil {
		in = hubScheme + m[1]
	}
	switch {
	case in == "":
		return "", nil
	case strings.HasPrefix(in, hubScheme+"/"):
		return "", one(kindFeed, in, "RSSHub")
	case arxivCategory.MatchString(in):
		g := one(kindFeed, arxivAPI(in), "arXiv, by date")
		g[0].Name, g[0].Site = "arXiv "+in, "https://arxiv.org/list/"+in+"/recent"
		return "", g
	case strings.HasPrefix(in, "r/"):
		in = "https://www.reddit.com/" + in
	case mastodonHandle.MatchString(in):
		m := mastodonHandle.FindStringSubmatch(in)
		in = "https://" + m[2] + "/@" + m[1]
	case !strings.Contains(in, "://") && hostLike.MatchString(in):
		in = "https://" + in
	case !strings.Contains(in, "://"):
		return "", search(in)
	}
	u, err := url.Parse(in)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return "", nil
	}
	u.Fragment = ""
	addr = u.String()
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	q := u.Query()
	switch host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."); host {
	case "news.ycombinator.com":
		api := hnAPI
		switch segs[0] {
		case "show", "shownew":
			api = strings.Replace(api, "tags=story", "tags=show_hn", 1)
		case "ask":
			api = strings.Replace(api, "tags=story", "tags=ask_hn", 1)
		case "user", "submitted":
			if id := q.Get("id"); id != "" {
				api = "https://hn.algolia.com/api/v1/search_by_date?hitsPerPage=50&tags=" + url.QueryEscape("story,author_"+id)
			}
		}
		g := one(kindHN, api, "Hacker News, by date")
		if segs[0] != "" && segs[0] != "news" && segs[0] != "newest" {
			g[0].Name = "Hacker News " + cmp.Or(q.Get("id"), segs[0])
		}
		return addr, g
	case "hn.algolia.com":
		if q.Get("q") != "" {
			return addr, search(q.Get("q"))[:1]
		}
	case "lobste.rs":
		if segs[0] == "t" && len(segs) > 1 {
			g := one(kindLobsters, "https://lobste.rs/t/"+url.PathEscape(segs[1])+".json", "Lobsters, by date")
			g[0].Name = "Lobsters " + segs[1]
			return addr, g
		}
		return addr, one(kindLobsters, "https://lobste.rs/newest.json", "Lobsters, by date")
	case "arxiv.org":
		if segs[0] == "list" && len(segs) > 1 {
			g := one(kindFeed, arxivAPI(segs[1]), "arXiv, by date")
			g[0].Name, g[0].Site = "arXiv "+segs[1], addr
			return addr, g
		}
	case "huggingface.co":
		if segs[0] == "papers" {
			return addr, one(kindHF, "https://huggingface.co/api/daily_papers", "Hugging Face, by date")
		}
	case "youtube.com", "m.youtube.com":
		if id := q.Get("list"); id != "" {
			return addr, one(kindFeed, "https://www.youtube.com/feeds/videos.xml?playlist_id="+url.QueryEscape(id), "YouTube playlist")
		}
		if segs[0] == "channel" && len(segs) > 1 {
			return addr, one(kindFeed, "https://www.youtube.com/feeds/videos.xml?channel_id="+url.QueryEscape(segs[1]), "YouTube channel, by date")
		}
	case "reddit.com", "old.reddit.com":
		if len(segs) > 1 && segs[0] == "r" {
			return addr, one(kindFeed, "https://www.reddit.com/r/"+url.PathEscape(segs[1])+"/new/.rss", "Reddit, by date")
		}
		if len(segs) > 1 && (segs[0] == "user" || segs[0] == "u") {
			return addr, one(kindFeed, "https://www.reddit.com/user/"+url.PathEscape(segs[1])+"/submitted/.rss", "Reddit, by date")
		}
	case "github.com":
		if len(segs) > 1 {
			repo := "https://github.com/" + url.PathEscape(segs[0]) + "/" + url.PathEscape(segs[1])
			gs := one(kindFeed, repo+"/releases.atom", "GitHub releases")
			c := one(kindFeed, repo+"/commits.atom", "GitHub commits")
			c[0].rank++
			if len(segs) > 2 && segs[2] == "commits" {
				c[0].rank = rankKnown - 1
			}
			return addr, append(gs, c...)
		}
		if segs[0] != "" {
			return addr, one(kindFeed, "https://github.com/"+url.PathEscape(segs[0])+".atom", "GitHub activity")
		}
	case "medium.com":
		if strings.HasPrefix(segs[0], "@") || len(segs) == 1 && segs[0] != "" {
			return addr, one(kindFeed, "https://medium.com/feed/"+url.PathEscape(segs[0]), "Medium, by date")
		}
	case "t.me":
		name := segs[0]
		if name == "s" && len(segs) > 1 {
			name = segs[1]
		}
		if name != "" {
			return addr, one(kindTelegram, "https://t.me/s/"+url.PathEscape(name), "Telegram channel")
		}
	case "vimeo.com":
		if name := segs[0]; name == "channels" && len(segs) > 1 {
			return addr, one(kindFeed, "https://vimeo.com/channels/"+url.PathEscape(segs[1])+"/videos/rss", "Vimeo channel, by date")
		} else if name != "" && strings.Trim(name, "0123456789") != "" && len(segs) == 1 {
			return addr, one(kindFeed, "https://vimeo.com/"+url.PathEscape(name)+"/videos/rss", "Vimeo, by date")
		}
	case "podcasts.apple.com":
		if m := podcastID.FindStringSubmatch(u.Path); m != nil {
			return addr, one(kindApple, "https://itunes.apple.com/lookup?entity=podcast&id="+m[1], "The podcast's own feed")
		}
	case "ximalaya.com":
		if segs[0] == "album" && len(segs) > 1 {
			return addr, one(kindFeed, "https://www.ximalaya.com/album/"+url.PathEscape(strings.TrimSuffix(segs[1], ".xml"))+".xml", "Podcast feed")
		}
	}
	return addr, nil
}

// search returns the sources that words can stand for: new stories and
// papers with them, and podcasts of that name.
func search(words string) []guess {
	// Hacker News takes quotes to mean the whole phrase; the others would
	// look for the quotes.
	q := url.QueryEscape(words)
	words = strings.TrimSpace(strings.NewReplacer(`"`, "", "“", "", "”", "").Replace(words))
	store := "" // Apple's directory answers by country
	if strings.ContainsFunc(words, isHan) {
		store = "&country=CN"
	}
	return []guess{
		{Source: Source{Kind: kindHN, Name: "Hacker News: " + words, URL: "https://hn.algolia.com/api/v1/search_by_date?tags=story&hitsPerPage=50&numericFilters=points%3E2&query=" + q}, how: "Hacker News stories with these words", rank: rankKnown + 1},
		{Source: Source{Kind: kindFeed, Name: "arXiv: " + words, URL: arxivQuery(`all:"` + words + `"`)}, how: "arXiv papers with these words", rank: rankKnown + 2},
		{Source: Source{Kind: kindApple, Name: words, URL: "https://itunes.apple.com/search?media=podcast&limit=5&term=" + url.QueryEscape(words) + store}, how: "Podcast of this name", rank: rankKnown - 1},
		{Source: Source{Kind: kindWeChat, Name: words, URL: weChatList}, how: "WeChat account of this name", rank: rankKnown - 2},
	}
}

// Directories, which lead to a source's own feed. No source has these kinds.
const (
	kindApple  = "apple"  // Apple's podcasts
	kindWeChat = "wechat" // the accounts Wechat2RSS reads for everyone

	weChatList = "https://wechat2rss.xlab.app/list/all"
)

// lookUp replaces a guess that points at a directory by the feed the
// directory names for it.
func (f *fetcher) lookUp(ctx context.Context, s *Source) error {
	p, err := f.get(ctx, s.URL, "", "")
	if err != nil {
		return err
	}
	same := func(name string) bool {
		return s.Name == "" || strings.Contains(strings.ToLower(name), strings.ToLower(s.Name))
	}
	if s.Kind == kindWeChat {
		doc, err := html.Parse(bytes.NewReader(p.body))
		if err != nil {
			return err
		}
		best := ""
		for n := range doc.Descendants() {
			u := attr(n, "href")
			if name := textOf(n); n.DataAtom == atom.A && strings.Contains(u, "/feed/") && same(name) && (best == "" || len(name) < len(best)) {
				best, s.URL = name, absolute(p.url, u)
			}
		}
		if best == "" {
			return fmt.Errorf("%s is not among the accounts of %s", s.Name, weChatList)
		}
		s.Kind, s.Name = kindFeed, best
		return nil
	}
	var r struct {
		Results []struct {
			Name string `json:"collectionName"`
			Feed string `json:"feedUrl"`
			Site string `json:"collectionViewUrl"`
		} `json:"results"`
	}
	if err := json.Unmarshal(p.body, &r); err != nil {
		return err
	}
	for _, x := range r.Results {
		if same(x.Name) && absolute(nil, x.Feed) != "" {
			s.Kind, s.URL, s.Name, s.Site = kindFeed, x.Feed, x.Name, x.Site
			return nil
		}
	}
	return errors.New("Apple's directory has no feed for it")
}

var weChatName = regexp.MustCompile(`var nickname = (?:htmlDecode\()?["']([^"']+)["']`)

// findWeChat reads which account wrote the article p and looks for the
// account's feed, since WeChat itself lists no account's articles.
func (f *fetcher) findWeChat(ctx context.Context, out *found, p *page) *found {
	m := weChatName.FindSubmatch(p.body)
	if m == nil {
		out.Tried = append(out.Tried, attempt{"WeChat", "this is not an article, or WeChat asks for a check; type the account's name instead"})
		return out
	}
	f.try(ctx, out, []guess{{Source: Source{Kind: kindWeChat, Name: clean(string(m[1])), URL: weChatList}, how: "WeChat account", rank: rankKnown}})
	return out
}

// announced returns the feeds that a page names in its head.
func announced(p *page) []guess {
	doc, err := html.Parse(bytes.NewReader(p.body))
	if err != nil {
		return nil
	}
	var out []guess
	for n := range doc.Descendants() {
		if n.DataAtom != atom.Link || !strings.Contains(attr(n, "rel"), "alternate") {
			continue
		}
		switch t := strings.ToLower(attr(n, "type")); {
		case strings.Contains(t, "rss"), strings.Contains(t, "atom"), strings.Contains(t, "feed+json"):
		default:
			continue
		}
		u := absolute(p.url, attr(n, "href"))
		if u == "" || len(out) == 5 {
			continue
		}
		g := guess{Source: Source{Kind: kindFeed, URL: u}, how: "Feed the site announces", rank: rankAnnounced + min(len(out), 4)}
		if about := strings.ToLower(attr(n, "title") + u); strings.Contains(about, "comment") || strings.Contains(about, "评论") {
			g.rank += 5
		} else if part := strings.Trim(p.url.Path, "/"); part != "" && strings.Contains(u, "/"+part+"/") {
			g.rank = rankAnnounced - 1 // the part that was asked for, not the whole site
		}
		out = append(out, g)
	}
	return out
}

// linked returns the feeds that a page links to in its text, as the pages of
// podcasts do.
func linked(p *page) []guess {
	doc, err := html.Parse(bytes.NewReader(p.body))
	if err != nil {
		return nil
	}
	var out []guess
	seen := map[string]bool{}
	for n := range doc.Descendants() {
		if n.DataAtom != atom.A || len(out) == 3 {
			continue
		}
		u, err := url.Parse(absolute(p.url, attr(n, "href")))
		if err != nil || u.Host == "" || seen[u.String()] {
			continue
		}
		// A link to someone else's feed counts only if it says what it is.
		if u.Hostname() != p.url.Hostname() && !feedWord.MatchString(textOf(n)) || !feedPath.MatchString(u.Path) {
			continue
		}
		seen[u.String()] = true
		out = append(out, guess{Source: Source{Kind: kindFeed, URL: u.String()}, how: "Feed the page links to", rank: rankAnnounced + 5 + len(out)})
	}
	return out
}

var (
	feedPath = regexp.MustCompile(`(?i)(^|/)(feeds?|rss|atom)(/|$)|(^|/)(feed|rss|atom|index)\.xml$|\.(rss|atom)$`)
	feedWord = regexp.MustCompile(`(?i)\b(rss|atom|feed)\b|订阅`)
)

// usualPlaces returns where a site that announces no feed may still have one.
func usualPlaces(u *url.URL) []guess {
	var out []guess
	add := func(dir string, rank int) {
		for _, name := range []string{"feed", "rss", "atom.xml", "rss.xml", "feed.xml", "index.xml"} {
			v := *u
			v.RawQuery, v.Path = "", path.Join("/", dir, name)
			out = append(out, guess{Source: Source{Kind: kindFeed, URL: v.String()}, how: "Feed at " + v.Path, rank: rank})
		}
	}
	dir := strings.Trim(u.Path, "/")
	if dir == "" {
		add("", rankGuessed)
		return out
	}
	if path.Ext(dir) == "" {
		add(dir, rankGuessed)
	}
	add("", rankRoot)
	return out
}

// hubRule is one of RSSHub's rules: which of its routes reads which pages.
type hubRule struct {
	Title  string   `json:"title"`
	Source []string `json:"source"`
	Target string   `json:"target"`
}

// hubRules is what RSSHub knows, by domain, then by subdomain.
type hubRules struct {
	mu   sync.Mutex
	at   time.Time
	site map[string]map[string][]hubRule
}

// load returns the rules, asking RSSHub for them once a day.
func (r *hubRules) load(ctx context.Context, f *fetcher) (map[string]map[string][]hubRule, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.at) < 24*time.Hour {
		return r.site, nil
	}
	p, err := f.get(ctx, hubScheme+"/api/radar/rules", "", "")
	if err != nil {
		return nil, err
	}
	var raw map[string]map[string]json.RawMessage
	if err := json.Unmarshal(p.body, &raw); err != nil {
		return nil, fmt.Errorf("its rules cannot be read: %w", err)
	}
	site := make(map[string]map[string][]hubRule, len(raw))
	for domain, subs := range raw {
		site[domain] = map[string][]hubRule{}
		for sub, v := range subs {
			var rules []hubRule
			if sub != "_name" && json.Unmarshal(v, &rules) == nil {
				site[domain][sub] = rules
			}
		}
	}
	r.site, r.at = site, time.Now()
	return site, nil
}

// routes returns the RSSHub routes for a page, known by one or more
// addresses, at most six. popular are those that were left out because they
// list what is popular on the site rather than what is new. If there are no
// routes, hints are the pages of that site that RSSHub does read.
func (f *fetcher) routes(ctx context.Context, at []*url.URL) (out []guess, popular []attempt, hints []string, err error) {
	if f.hub == "" {
		return nil, nil, nil, errNoHub
	}
	site, err := f.rules.load(ctx, f)
	if err != nil {
		return nil, nil, nil, err
	}
	seen := map[string]bool{}
	for _, u := range at {
		for _, r := range rulesFor(site, u.Hostname()) {
			for _, src := range r.Source {
				vars, ok := match(src, u)
				if !ok {
					continue
				}
				route, ok := fill(r.Target, vars)
				if !ok || seen[route] {
					continue
				}
				seen[route] = true
				if hubPopular.MatchString(route) || hubPopular.MatchString(r.Title) {
					popular = append(popular, attempt{"RSSHub: " + r.Title, "it lists what is popular on the site, not what is new"})
					continue
				}
				out = append(out, guess{Source: Source{Kind: kindFeed, URL: hubScheme + route, Site: u.String()}, how: "RSSHub: " + r.Title, rank: rankHub + hubRank(r)})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b guess) int { return cmp.Compare(a.rank, b.rank) })
	if len(out) > 0 {
		return out[:min(6, len(out))], popular, nil, nil
	}
	for _, r := range rulesFor(site, at[0].Hostname()) {
		if len(r.Source) > 0 && len(split(r.Source[0])) > 0 && len(hints) < 8 && !hubPopular.MatchString(r.Title+r.Target) {
			hints = append(hints, r.Title+": "+at[0].Hostname()+r.Source[0])
		}
	}
	return nil, popular, hints, nil
}

// rulesFor returns the rules for host. RSSHub files www.example.com and
// example.com apart; they are one site.
func rulesFor(site map[string]map[string][]hubRule, host string) []hubRule {
	labels := strings.Split(strings.ToLower(host), ".")
	for i := range labels {
		subs, ok := site[strings.Join(labels[i:], ".")]
		if !ok {
			continue
		}
		sub := strings.Join(labels[:i], ".")
		if sub == "" || sub == "www" || sub == "m" {
			out := slices.Concat(subs["."], subs["www"])
			if sub == "m" {
				out = slices.Concat(subs["m"], out)
			}
			return out
		}
		return subs[sub]
	}
	return nil
}

// Routes for what a person writes come before those for what they like or
// whom they follow.
var (
	hubAside = regexp.MustCompile(`(?i)follow|/coin|/like|/fav|collection|bangumi|comment|bookmark|contributors|branches|/text/|粉丝|关注|投币|点赞|收藏|追番|评论`)
	hubFirst = regexp.MustCompile(`(?i)/video/|podcast|投稿|播客`)
	hubMain  = regexp.MustCompile(`(?i)post|article|zhuanlan|/user/|文章|专栏|博主`)
)

// hubPopular are the routes of what a site ranks or recommends, which this
// package is there to get around. An owner who wants one can still paste the
// route itself, rsshub:/....
var hubPopular = regexp.MustCompile(`(?i)\b(?:hot|trending|rank|ranking|rankings|popular|recommend|recommended)\b|热搜|热榜|热门|热点|排行|推荐|榜|ランキング|人気`)

// popularPart is a part of the path of such pages.
var popularPart = regexp.MustCompile(`^(hot|trending|trends|top|popular|rank|ranking|rankings|recommend|recommended|explore|discover|热榜|热门|排行榜?|推荐)$`)

func hubRank(r hubRule) int {
	switch s := r.Target + " " + r.Title; {
	case hubAside.MatchString(s):
		return 8
	case hubFirst.MatchString(s):
		return 0
	case hubMain.MatchString(s):
		return 2
	}
	return 4
}

// match compares a rule's source, such as /people/:id/posts or
// /list?id=:id, with u, and returns the values of its variables.
func match(source string, u *url.URL) (map[string]string, bool) {
	source, _, _ = strings.Cut(source, "#")
	source, query, asks := strings.Cut(source, "?")
	// A ? may also end an optional segment, as in /:id?/list.
	if asks && !strings.Contains(query, "=") {
		source, query = source+"?"+query, ""
	}
	vars := map[string]string{}
	want, _ := url.ParseQuery(query)
	have := u.Query()
	for k, v := range want {
		got := have.Get(k)
		if name, ok := strings.CutPrefix(v[0], ":"); ok {
			if got == "" {
				return nil, false
			}
			vars[name] = got
		} else if got != v[0] {
			return nil, false
		}
	}
	segs := split(source)
	parts := split(u.EscapedPath())
	for i, s := range segs {
		if strings.HasPrefix(s, "*") {
			vars[strings.TrimPrefix(s, "*")] = strings.Join(parts[min(i, len(parts)):], "/")
			return vars, true
		}
		name, isVar := strings.CutPrefix(s, ":")
		name, optional := strings.CutSuffix(name, "?")
		if star, ok := strings.CutSuffix(name, "*"); ok && isVar {
			vars[star] = strings.Join(parts[min(i, len(parts)):], "/")
			return vars, true
		}
		if i >= len(parts) {
			if isVar && optional {
				continue
			}
			return nil, false
		}
		if !isVar {
			if s != parts[i] {
				return nil, false
			}
			continue
		}
		name, _, _ = strings.Cut(name, "{")              // a pattern the value should have
		if v, suffix, ok := strings.Cut(name, "."); ok { // :id.html
			if !strings.HasSuffix(parts[i], "."+suffix) {
				return nil, false
			}
			vars[v] = strings.TrimSuffix(parts[i], "."+suffix)
			continue
		}
		vars[name] = parts[i]
	}
	return vars, len(parts) <= len(segs)
}

func split(p string) []string {
	return slices.DeleteFunc(strings.Split(p, "/"), func(s string) bool { return s == "" })
}

// fill puts vars into a rule's target. It fails if one that the route needs
// is not known.
func fill(target string, vars map[string]string) (string, bool) {
	var b strings.Builder
	for _, s := range split(target) {
		name, isVar := strings.CutPrefix(s, ":")
		if !isVar {
			b.WriteString("/" + s)
			continue
		}
		name, _, _ = strings.Cut(name, "{")
		name, optional := strings.CutSuffix(name, "?")
		v := vars[name]
		if v == "" {
			if optional {
				continue
			}
			return "", false
		}
		if strings.Contains(v, "..") || strings.ContainsAny(v, "?#\\") {
			return "", false
		}
		b.WriteString("/" + v)
	}
	return b.String(), b.Len() > 0
}

var hubError = regexp.MustCompile(`(?s)Error Message:.*?<code[^>]*>(.*?)</code>`)

// hubMessage returns what an error page of RSSHub says went wrong.
func hubMessage(raw []byte) string {
	m := hubError.FindSubmatch(raw)
	if m == nil {
		return "the route failed"
	}
	msg, _, _ := strings.Cut(clean(string(m[1])), ", please check the original site")
	msg, _, _ = strings.Cut(msg, " Call log:")
	return cut(strings.TrimPrefix(msg, "Error: "), 300)
}

// tracking are the parameters that say where a click came from, not what the
// page is.
var tracking = regexp.MustCompile(`^(?:utm_.*|ref|ref_src|fbclid|gclid|af|source|share_.*|_?spm.*|from|smid|mc_[ce]id)$`)

var arxivPaper = regexp.MustCompile(`^/(?:abs|pdf|html)/(\d{4}\.\d{4,5}|[a-z-]+/\d{7})(?:v\d+)?(?:\.pdf)?$`)

// canonical returns the form of an address by which items are compared:
// two sources that link to one page name it the same.
func canonical(addr string) string {
	u, err := url.Parse(addr)
	if err != nil {
		return addr
	}
	host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	if e := embedOf(addr); e != "" {
		return e
	}
	if m := arxivPaper.FindStringSubmatch(u.Path); m != nil && strings.HasSuffix(host, "arxiv.org") {
		return "arxiv.org/abs/" + m[1]
	}
	q := u.Query()
	for k := range q {
		if tracking.MatchString(k) {
			delete(q, k)
		}
	}
	out := host + strings.TrimSuffix(u.EscapedPath(), "/")
	if len(q) > 0 {
		out += "?" + q.Encode()
	}
	return out
}
