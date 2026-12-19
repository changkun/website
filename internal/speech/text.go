// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ReadDeepDive says whether an idea's deep dive, the part a model wrote
// below the note, is read aloud after the note, with its disclaimer. It
// is the one switch for it: the worker and the backfill both read it.
const ReadDeepDive = true

// A Page is a post or an idea as the speech package reads it: its
// address, titles, date and rendered content. It is filled from the
// blog's pages, so this package needs nothing of the blog's.
type Page struct {
	Path    string // the address below the blog, such as /posts/x/
	Title   string // the title, in English when the page has one in Chinese too
	TitleZh string // the title in Chinese, or ""
	Date    time.Time
	Content string // the rendered HTML
}

// Kind is what a block of text is to the listener.
type Kind int

const (
	Text    Kind = iota // a paragraph, a list item, a quote
	Heading             // a heading, a paragraph all in bold, the deep dive's disclaimer
	Title               // the page's title
)

// A Block is one block of a page's text as it is read: a title, a
// heading or a paragraph, in the order of the page.
type Block struct {
	Kind  Kind
	Text  string
	Break bool // starts a new chunk: after a rule, and where the deep dive begins
}

// Speakable is the text of p in lang to read aloud, title first, or nil
// when p has no text in lang. A page in two languages keeps each in a
// div.lang-en or div.lang-zh; a page without them is in the language its
// script shows. deepDive keeps an idea's deep dive (div.idea-augmented).
//
// Code, tables, images with their captions, video, footnotes and their
// references, bare addresses and display math are left out. Links keep
// their text, inline math is read as words (see spokenMath), and a
// parenthesis that holds only a citation is left out (see citations).
func Speakable(p Page, lang string, deepDive bool) []Block {
	doc, err := html.Parse(strings.NewReader(p.Content))
	if err != nil {
		return nil
	}
	var roots []*html.Node
	found := false
	var find func(n *html.Node)
	find = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && c.DataAtom == atom.Div {
				if l, ok := langOf(c); ok {
					found = true
					if l == lang {
						roots = append(roots, c)
					}
					continue
				}
			}
			find(c)
		}
	}
	find(doc)
	if !found {
		if scriptOf(doc) != lang {
			return nil
		}
		roots = []*html.Node{doc}
	}
	r := &reader{lang: lang, deepDive: deepDive}
	for _, n := range roots {
		r.container(n)
	}
	if len(r.blocks) == 0 {
		return nil
	}
	title := p.Title
	if lang == "zh" && p.TitleZh != "" {
		title = p.TitleZh
	}
	if t := clean(strip(title), lang); t != "" {
		r.blocks = append([]Block{{Kind: Title, Text: t}}, r.blocks...)
	}
	return r.blocks
}

// langOf reports the language of a div.lang-en or div.lang-zh.
func langOf(n *html.Node) (string, bool) {
	switch {
	case hasClass(n, "lang-en"):
		return "en", true
	case hasClass(n, "lang-zh"):
		return "zh", true
	}
	return "", false
}

func hasClass(n *html.Node, class string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for f := range strings.FieldsSeq(a.Val) {
				if f == class {
					return true
				}
			}
		}
	}
	return false
}

// scriptOf tells the language of a page in one language by its script:
// Chinese when its Han characters are at least a quarter as many as its
// Latin letters, since a Chinese text often names things in English.
func scriptOf(doc *html.Node) string {
	han, latin := 0, 0
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && skipped(n) {
			return
		}
		if n.Type == html.TextNode {
			for _, r := range n.Data {
				switch {
				case unicode.Is(unicode.Han, r):
					han++
				case r < utf8.RuneSelf && unicode.IsLetter(r):
					latin++
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if han > 0 && 4*han >= latin {
		return "zh"
	}
	return "en"
}

// skipped reports whether n is left out with all it holds.
func skipped(n *html.Node) bool {
	switch n.DataAtom {
	case atom.Pre, atom.Table, atom.Img, atom.Picture, atom.Figure, atom.Video, atom.Audio,
		atom.Iframe, atom.Svg, atom.Math, atom.Script, atom.Style, atom.Noscript, atom.Canvas,
		atom.Button, atom.Input, atom.Select, atom.Textarea, atom.Form, atom.Object, atom.Embed,
		atom.Del, atom.S, atom.Strike, atom.Nav, atom.Head:
		return true
	case atom.Div, atom.Section:
		return hasClass(n, "footnotes") || hasClass(n, "highlight") || hasClass(n, "chroma")
	case atom.Sup:
		return footnoteRef(n)
	}
	return false
}

// footnoteRef reports whether n is a footnote's number in the text.
func footnoteRef(n *html.Node) bool {
	if n.DataAtom == atom.A && hasClass(n, "footnote-ref") {
		return true
	}
	if n.DataAtom == atom.Sup {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && footnoteRef(c) {
				return true
			}
		}
	}
	return false
}

// block reports whether n starts a block of its own rather than running
// on inside one.
func block(n *html.Node) bool {
	switch n.DataAtom {
	case atom.P, atom.Div, atom.Blockquote, atom.Ul, atom.Ol, atom.Li, atom.Dl, atom.Dt, atom.Dd,
		atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Hr, atom.Pre, atom.Table,
		atom.Figure, atom.Section, atom.Article, atom.Aside, atom.Header, atom.Footer, atom.Main,
		atom.Details, atom.Summary, atom.Figcaption, atom.Address, atom.Body, atom.Html:
		return true
	}
	return false
}

// reader gathers the blocks of a page in one language.
type reader struct {
	lang     string
	deepDive bool
	blocks   []Block
	brk      bool // the next block starts a new chunk
	notice   bool // the next block is the deep dive's first, its disclaimer
}

func (r *reader) add(kind Kind, raw string) {
	text := clean(raw, r.lang)
	if !hasWords(text) {
		return
	}
	if r.notice {
		// The deep dive opens with a line in italics that says a model
		// wrote it; it is read apart, like a heading.
		kind, r.notice = Heading, false
	}
	r.blocks = append(r.blocks, Block{Kind: kind, Text: text, Break: r.brk})
	r.brk = false
}

// container reads the children of n, a block that may hold blocks and
// text side by side, as a list item does: each run of text between two
// blocks is a block of its own.
func (r *reader) container(n *html.Node) {
	var run []*html.Node
	flush := func() {
		if len(run) > 0 {
			r.add(Text, inline(run))
			run = nil
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch {
		case c.Type == html.TextNode:
			run = append(run, c)
		case c.Type != html.ElementNode:
		case skipped(c):
			if block(c) {
				flush()
			}
		case block(c):
			flush()
			r.element(c)
		default:
			run = append(run, c)
		}
	}
	flush()
}

// element reads a block.
func (r *reader) element(n *html.Node) {
	switch n.DataAtom {
	case atom.Hr:
		r.brk = true
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		r.add(Heading, inline(children(n)))
	case atom.P, atom.Dt, atom.Summary:
		if figure(n) {
			return
		}
		kind := Text
		if bold(n) {
			kind = Heading
		}
		nodes := children(n)
		if lead := leadIn(n); lead != nil {
			// A bold line that opens a paragraph, as the deep dives write
			// a numbered point, is its heading.
			r.add(Heading, inline([]*html.Node{lead}))
			nodes = nodes[slices.Index(nodes, lead)+1:]
		}
		r.add(kind, inline(nodes))
	case atom.Div:
		if l, ok := langOf(n); ok && l != r.lang {
			return
		}
		if hasClass(n, "idea-augmented") {
			if !r.deepDive {
				return
			}
			r.brk, r.notice = true, firstEmphasized(n)
			r.container(n)
			r.notice = false
			r.brk = true
			return
		}
		r.container(n)
	default:
		r.container(n)
	}
}

func children(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, c)
	}
	return out
}

// figure reports whether paragraph n is a figure: it opens with an image,
// a video or a sound, and what follows in it is the caption.
func figure(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch {
		case c.Type == html.TextNode && strings.TrimSpace(c.Data) == "":
			continue
		case c.Type != html.ElementNode:
			return false
		case c.DataAtom == atom.Img, c.DataAtom == atom.Video, c.DataAtom == atom.Audio, c.DataAtom == atom.Picture:
			return true
		case c.DataAtom == atom.A:
			// A linked image.
			return c.FirstChild != nil && c.FirstChild == c.LastChild && c.FirstChild.DataAtom == atom.Img
		default:
			return false
		}
	}
	return false
}

// bold reports whether paragraph n is all in bold, as the deep dives
// write their headings.
func bold(n *html.Node) bool {
	return only(n, atom.Strong) || only(n, atom.B)
}

// leadIn is the bold element that opens paragraph n on a line of its own,
// the rest of the paragraph after a line break, or nil.
func leadIn(n *html.Node) *html.Node {
	c := n.FirstChild
	for c != nil && c.Type == html.TextNode && strings.TrimSpace(c.Data) == "" {
		c = c.NextSibling
	}
	if c == nil || c.Type != html.ElementNode || c.DataAtom != atom.Strong && c.DataAtom != atom.B {
		return nil
	}
	next := c.NextSibling
	switch {
	case next == nil:
		return nil
	case next.Type == html.ElementNode && next.DataAtom == atom.Br:
		return c
	case next.Type == html.TextNode && strings.HasPrefix(strings.TrimLeft(next.Data, " \t"), "\n"):
		return c
	}
	return nil
}

// only reports whether everything in n, but blank text, is inside one
// element a.
func only(n *html.Node, a atom.Atom) bool {
	var el *html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch {
		case c.Type == html.TextNode && strings.TrimSpace(c.Data) == "":
		case c.Type == html.ElementNode && c.DataAtom == a && el == nil:
			el = c
		default:
			return false
		}
	}
	return el != nil
}

// firstEmphasized reports whether the first block in n is a paragraph all
// in italics, as the deep dive's disclaimer is.
func firstEmphasized(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode && strings.TrimSpace(c.Data) == "" {
			continue
		}
		return c.Type == html.ElementNode && c.DataAtom == atom.P && only(c, atom.Em)
	}
	return false
}

func hasWords(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0
}

// Marks in the text of a block while it is gathered, from Unicode's
// private use area, which the content never uses. A link's text is
// between linkOpen and linkClose, and inline code between codeOpen and
// codeClose, each with its parentheses kept apart from the text's; note
// stands where a footnote's number or a bare address was left out;
// dollar is a $ in code, which is no math.
const (
	linkOpen  = '\uE000'
	linkClose = '\uE001'
	note      = '\uE002'
	dollar    = '\uE003'
	codeOpen  = '\uE004'
	codeClose = '\uE005'
	lparen    = '\uE010'
	rparen    = '\uE011'
	lparenW   = '\uE012'
	rparenW   = '\uE013'
)

// protector keeps the parentheses of a link's text apart from those of
// the text around it, so that a citation's parenthesis is found around a
// title that has its own.
var protector = strings.NewReplacer("(", string(lparen), ")", string(rparen), "（", string(lparenW), "）", string(rparenW))

// strip takes the private use characters out of s, so that none in the
// content is taken for a mark.
func strip(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '\uE000' && r <= '\uF8FF' {
			return -1
		}
		return r
	}, s)
}

// inline is the text of nodes, as one block, with the marks above.
func inline(nodes []*html.Node) string {
	var b strings.Builder
	// In code, an identifier is read as words, on_call_tool as "on call
	// tool" rather than with its underscores named, and a $ is no math.
	inCode := strings.NewReplacer("$", string(dollar), "_", " ")
	var walk func(n *html.Node, code, link bool)
	walk = func(n *html.Node, code, link bool) {
		switch n.Type {
		case html.TextNode:
			s := strip(n.Data)
			if !code {
				s = bareURL.ReplaceAllString(s, string(note))
			}
			if code {
				s = inCode.Replace(s)
			}
			if code || link {
				s = protector.Replace(s)
			}
			b.WriteString(s)
			return
		case html.ElementNode:
		default:
			return
		}
		if footnoteRef(n) {
			b.WriteRune(note)
			return
		}
		if skipped(n) {
			return
		}
		switch n.DataAtom {
		case atom.Br:
			b.WriteByte(' ')
			return
		case atom.Code, atom.Kbd, atom.Samp:
			if code {
				break
			}
			if !link {
				b.WriteRune(codeOpen)
				defer b.WriteRune(codeClose)
			}
			code = true
		case atom.A:
			if link {
				break
			}
			text := strings.TrimSpace(plain(n))
			if text == "" {
				return
			}
			if urlLike(text) {
				b.WriteRune(note)
				return
			}
			b.WriteRune(linkOpen)
			defer b.WriteRune(linkClose)
			link = true
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, code, link)
		}
	}
	for _, n := range nodes {
		walk(n, false, false)
	}
	return b.String()
}

// plain is the text in n.
func plain(n *html.Node) string {
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

var (
	bareURL = regexp.MustCompile(`(?i)\b(?:https?://|www\.)[^\s<>()（）]+`)
	// domain matches a link whose text is an address without a scheme,
	// such as example.org/page. Addresses are written in lower case, which
	// tells them from a file's name, such as DarkForest.lean.
	approx = regexp.MustCompile(`(^|[^0-9%\s]\s?)~\s?([0-9$])`)
	domain = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)*\.[a-z]{2,}(/\S*)?$`)
)

// urlLike reports whether a link's text is an address, which is not read.
func urlLike(s string) bool {
	return bareURL.MatchString(s) && bareURL.FindString(s) == s || domain.MatchString(s)
}

// clean turns the gathered text of a block into the text that is read:
// math as words, citations out, the marks gone, and spaces tidied.
func clean(s, lang string) string {
	s = maths(s, lang)
	s = citations(s)
	s = strings.Map(func(r rune) rune {
		switch r {
		case linkOpen, linkClose, codeOpen, codeClose, note:
			return -1
		case dollar:
			return '$'
		case lparen:
			return '('
		case rparen:
			return ')'
		case lparenW:
			return '（'
		case rparenW:
			return '）'
		}
		return r
	}, s)
	// Markdown's emphasis that did not take, as next to Chinese
	// punctuation, where the page shows its asterisks.
	s = strings.ReplaceAll(s, "**", "")
	// A tilde before a number is "about", which a voice may not know;
	// between two numbers, as in 3~5, it is a range and stays.
	about := "about "
	if lang == "zh" {
		about = "约"
	}
	s = approx.ReplaceAllString(s, "${1}"+about+"${2}")
	s = strings.Map(func(r rune) rune {
		// Emoji and pictographs, and what joins and styles them: a voice
		// names them or stumbles. Symbols a reader says, such as ° or ©,
		// stay.
		if r >= 0x1F000 && r <= 0x1FAFF || r >= 0x2600 && r <= 0x27BF ||
			r == '\u200D' || r >= '\uFE00' && r <= '\uFE0F' || r == '\u21A9' {
			return -1
		}
		return r
	}, s)
	return tidy(s)
}

var (
	spaces      = regexp.MustCompile(`\s+`)
	spaceBefore = regexp.MustCompile(` ([,.;:!?)\]}%，。；：！？、）》」』…])`)
	spaceAfter  = regexp.MustCompile(`([(\[{（《「『]) `)
	emptyParens = regexp.MustCompile(`\s*(\(\s*\)|（\s*）|\[\s*\])`)
	doubled     = regexp.MustCompile(`([,;，；、])[,;，；、]+`)
	leading     = regexp.MustCompile(`^[\s,;:，；：、.。]+`)
)

// tidy collapses spaces and takes out what leaving things out left behind:
// spaces before punctuation, empty parentheses, doubled commas, and
// spaces between two Chinese characters.
func tidy(s string) string {
	s = spaces.ReplaceAllString(s, " ")
	for range 2 {
		s = emptyParens.ReplaceAllString(s, "")
		s = spaceBefore.ReplaceAllString(s, "$1")
		s = spaceAfter.ReplaceAllString(s, "$1")
		s = doubled.ReplaceAllString(s, "$1")
	}
	s = leading.ReplaceAllString(s, "")
	return strings.TrimSpace(joinHan(s))
}

// joinHan takes out a space between two Chinese characters or between one
// and Chinese punctuation, where Chinese has none.
func joinHan(s string) string {
	if !strings.Contains(s, " ") {
		return s
	}
	rs := []rune(s)
	out := rs[:0:0]
	for i, r := range rs {
		if r == ' ' && i > 0 && i+1 < len(rs) && cjk(rs[i-1]) && cjk(rs[i+1]) {
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

// cjk reports whether r is a Chinese character or Chinese punctuation.
func cjk(r rune) bool {
	return unicode.Is(unicode.Han, r) || r >= 0x3000 && r <= 0x303F || r >= 0xFF00 && r <= 0xFFEF
}

// citation matches a parenthesis in either width, with the space before
// it, that holds no other parenthesis.
var citation = regexp.MustCompile(`\s*[(（]([^()（）]*)[)）]`)

var (
	// marked matches a link's text or inline code.
	marked = regexp.MustCompile("\uE000[^\uE001]*\uE001|\uE004[^\uE005]*\uE005")
	// cue is what may stand beside the links of a citation: separators,
	// the words that introduce a source, years and pages.
	cue = regexp.MustCompile(`(?i)^(?:[\s,;:.&，；：、。]|[a-z]+[:：]|see also|see|cf\.?|e\.\s?g\.,?|i\.\s?e\.,?|via|cited in|quoted in|from|source|after|and|et al\.?|ibid\.?|p\.\s?\d+|pp\.\s?\d+[–-]?\d*|\d{4}[a-z]?|参见|参看|见|转引自|引自|来源|出自|如|和|与|及|以及)*$`)
)

// citations leaves out each parenthesis that holds only a citation: one
// or more links, footnote numbers or pieces of inline code, with nothing
// beside them but separators, a year or a page, a label such as "Lean:",
// or a word that introduces a source, such as "see" or 参见. The deep
// dives cite their sources this way after nearly every claim,
// ([Author, Title](url)), and a post names the theorem that proves a
// claim as (Lean: `name`); reading each one aloud buries the sentence. A
// parenthesis that says more than that is read, links as their text.
func citations(s string) string {
	if !strings.ContainsAny(s, "(（") {
		return s
	}
	return citation.ReplaceAllStringFunc(s, func(m string) string {
		inner := citation.FindStringSubmatch(m)[1]
		rest := marked.ReplaceAllString(inner, "")
		if rest == inner && !strings.ContainsRune(inner, note) {
			return m // no link: an ordinary parenthesis
		}
		rest = strings.ReplaceAll(rest, string(note), "")
		if cue.MatchString(rest) {
			return ""
		}
		return m
	})
}

// Lead is the first words of text, at most 80 characters, for a mark of
// the manifest, on one line.
func Lead(text string) string {
	const most = 80
	text = strings.Join(strings.Fields(text), " ")
	rs := []rune(text)
	if len(rs) <= most {
		return text
	}
	cut := most - 1
	if i := strings.LastIndexByte(string(rs[:cut]), ' '); i > 0 && utf8.RuneCountInString(string(rs[:cut])[:i]) > most/2 {
		return strings.TrimRight(string(rs[:cut])[:i], " ,;:") + "…"
	}
	return string(rs[:cut]) + "…"
}
