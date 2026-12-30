// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package blog

import (
	"bytes"
	"fmt"
	gohtml "html"
	"html/template"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"changkun.de/x/website/internal/ideas"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/gohugoio/hugo-goldmark-extensions/passthrough"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// The markdown is rendered as Hugo 0.91, which built the blog before,
// rendered it, so that pages keep their look and their heading anchors,
// with one change: math between $ or $$ is passed to MathJax untouched,
// where Hugo dropped the backslashes of \\ and \{ and turned _x_ into
// emphasis.
//
// HTML in the markdown is written into the page as it is, which the
// owner's posts use, except in the deep dive of an idea: a model writes
// it, after reading pages of the web, so its HTML is shown as text and
// its links may not run script. See untrusted.
var md = goldmark.New(
	goldmark.WithParser(parser.NewParser(
		parser.WithBlockParsers(blockParsers()...),
		parser.WithInlineParsers(parser.DefaultInlineParsers()...),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
	)),
	goldmark.WithExtensions(
		extension.Table,
		extension.Linkify,
		extension.TaskList,
		extension.DefinitionList,
		extension.Footnote,
		extension.Typographer,
		passthrough.New(passthrough.Config{
			InlineDelimiters: []passthrough.Delimiters{{Open: "$", Close: "$"}},
			BlockDelimiters:  []passthrough.Delimiters{{Open: "$$", Close: "$$"}},
		}),
	),
	goldmark.WithParserOptions(
		parser.WithAutoHeadingID(),
		parser.WithHeadingAttribute(),
		parser.WithInlineParsers(util.Prioritized(strikeParser{}, 500)),
	),
	goldmark.WithRendererOptions(
		html.WithUnsafe(),
		renderer.WithNodeRenderers(
			util.Prioritized(&blogRenderer{}, 10),
			util.Prioritized(extension.NewStrikethroughHTMLRenderer(), 500),
		),
	),
)

// strikeParser strikes through text between ~~, and only ~~: a single ~,
// which the Chinese posts write after a sentence, stays a ~, as it did in
// Hugo.
type strikeParser struct{}

func (strikeParser) Trigger() []byte { return []byte{'~'} }

func (strikeParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	before := block.PrecendingCharacter()
	line, segment := block.PeekLine()
	node := parser.ScanDelimiter(line, before, 2, strikeDelimiter{})
	if node == nil || node.OriginalLength != 2 || before == '~' {
		return nil
	}
	node.Segment = segment.WithStop(segment.Start + node.OriginalLength)
	block.Advance(node.OriginalLength)
	pc.PushDelimiter(node)
	return node
}

type strikeDelimiter struct{}

func (strikeDelimiter) IsDelimiter(b byte) bool { return b == '~' }

func (strikeDelimiter) CanOpenCloser(opener, closer *parser.Delimiter) bool {
	return opener.Char == closer.Char
}

func (strikeDelimiter) OnMatch(consumes int) ast.Node { return extast.NewStrikethrough() }

// blogRenderer renders the nodes the blog draws its own way: code with
// line numbers and colours, images that load lazily, links to the blog's
// root below /blog/, and math as escaped text for MathJax to read.
type blogRenderer struct{}

func (r *blogRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, r.code)
	reg.Register(KindFigure, r.figure)
	reg.Register(ast.KindImage, r.image)
	reg.Register(ast.KindLink, r.link)
	reg.Register(ast.KindAutoLink, r.autoLink)
	reg.Register(ast.KindHTMLBlock, r.htmlBlock)
	reg.Register(ast.KindRawHTML, r.rawHTML)
	reg.Register(passthrough.KindPassthroughInline, r.math)
	reg.Register(passthrough.KindPassthroughBlock, r.math)
}

// A model writes the deep dive of an idea, the markdown between
// {{% augmented %}} and {{% /augmented %}}, after reading pages of the
// web, and the page is served from changkun.de, the origin of the owner's
// login. So what a deep dive holds must not run there: its HTML is shown
// as text, a link or an image whose address could run script points
// nowhere, and a heading keeps no attribute but its anchor. The rest of
// the page is rendered as before.
//
// spans are the byte ranges of a body, after expand, that a model wrote.
type spans [][2]int

// has reports whether the byte at offset at is in one of s.
func (s spans) has(at int) bool {
	for _, r := range s {
		if at >= r[0] && at < r[1] {
			return true
		}
	}
	return false
}

// crossed reports whether a range of s starts or ends after offset a and
// at or before offset b.
func (s spans) crossed(a, b int) bool {
	for _, r := range s {
		if a < r[0] && r[0] <= b || a < r[1] && r[1] <= b {
			return true
		}
	}
	return false
}

// untrustedAttr names the attribute of a document that holds its spans.
// No renderer writes a document's attributes.
var untrustedAttr = []byte("untrusted")

// untrustedKey holds the spans of the body being parsed.
var untrustedKey = parser.NewContextKey()

// spansOf returns the spans of the document n belongs to.
func spansOf(n ast.Node) spans {
	doc, ok := n.(*ast.Document)
	if !ok {
		doc = n.OwnerDocument()
	}
	if doc == nil {
		return nil
	}
	v, _ := doc.Attribute(untrustedAttr)
	s, _ := v.(spans)
	return s
}

// untrusted reports whether n is in a part of the body a model wrote,
// by the offset of its first text, or that of the nearest block around
// it that has one.
func untrusted(n ast.Node) bool {
	s := spansOf(n)
	if len(s) == 0 {
		return false
	}
	for ; n != nil; n = n.Parent() {
		if at := startOf(n); at >= 0 {
			return s.has(at)
		}
	}
	return false
}

// blockParsers are goldmark's block parsers, with the HTML block parser
// kept from running across the start or the end of a deep dive: an HTML
// block such as <script> or <!-- ends only at its closing mark, and one
// left open in a deep dive would otherwise take in the rest of the page.
func blockParsers() []util.PrioritizedValue {
	ps := parser.DefaultBlockParsers()
	for i, p := range ps {
		if p.Value == parser.NewHTMLBlockParser() {
			ps[i].Value = boundedHTMLBlocks{p.Value.(parser.BlockParser)}
		}
	}
	return ps
}

type boundedHTMLBlocks struct{ parser.BlockParser }

func (b boundedHTMLBlocks) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	if s, ok := pc.Get(untrustedKey).(spans); ok && node.Lines().Len() > 0 {
		_, seg := reader.PeekLine()
		if s.crossed(node.Lines().At(0).Start, seg.Start) {
			return parser.Close
		}
	}
	return b.BlockParser.Continue(node, reader, pc)
}

// sanitizeUntrusted strips the headings of the deep dives in doc of the
// attributes written after them, such as {style=...}, but their anchor,
// and points their links and images whose address could run script
// nowhere.
func sanitizeUntrusted(doc ast.Node) {
	if len(spansOf(doc)) == 0 {
		return
	}
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Heading:
			if untrusted(n) && n.Attributes() != nil {
				id, ok := n.AttributeString("id")
				n.RemoveAttributes()
				if ok {
					n.SetAttributeString("id", id)
				}
			}
		case *ast.Link:
			if dangerous(n.Destination) && untrusted(n) {
				n.Destination = nil
			}
		case *ast.Image:
			if dangerous(n.Destination) && untrusted(n) {
				n.Destination = nil
			}
		}
		return ast.WalkContinue, nil
	})
}

// dangerous reports whether a browser could run script from the address
// u, or load a document from it in place of an image.
func dangerous(u []byte) bool {
	return html.IsDangerousURL(bytes.TrimLeftFunc(u, func(r rune) bool { return r <= ' ' }))
}

// htmlBlock writes a block of HTML as it is, or, in a deep dive, as text
// in a paragraph.
func (r *blogRenderer) htmlBlock(w util.BufWriter, src []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.HTMLBlock)
	s := spansOf(n)
	write := func(seg text.Segment) {
		if s.has(seg.Start) {
			w.Write(util.EscapeHTML(seg.Value(src)))
		} else {
			html.DefaultWriter.SecureWrite(w, seg.Value(src))
		}
	}
	asText := n.Lines().Len() > 0 && s.has(n.Lines().At(0).Start)
	if entering {
		if asText {
			w.WriteString("<p>")
		}
		for i := 0; i < n.Lines().Len(); i++ {
			write(n.Lines().At(i))
		}
		return ast.WalkContinue, nil
	}
	if n.HasClosure() {
		write(n.ClosureLine)
	}
	if asText {
		w.WriteString("</p>\n")
	}
	return ast.WalkContinue, nil
}

// rawHTML writes HTML within a line as it is, or, in a deep dive, as text.
func (r *blogRenderer) rawHTML(w util.BufWriter, src []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	n := node.(*ast.RawHTML)
	s := spansOf(n)
	for i := 0; i < n.Segments.Len(); i++ {
		seg := n.Segments.At(i)
		if s.has(seg.Start) {
			w.Write(util.EscapeHTML(seg.Value(src)))
		} else {
			w.Write(seg.Value(src))
		}
	}
	return ast.WalkSkipChildren, nil
}

// autoLink writes an address in angle brackets, or a bare one, as a link,
// to nowhere in a deep dive if the address could run script.
func (r *blogRenderer) autoLink(w util.BufWriter, src []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.AutoLink)
	u := util.URLEscape(n.URL(src), false)
	w.WriteString(`<a href="`)
	if n.AutoLinkType == ast.AutoLinkEmail && !bytes.HasPrefix(bytes.ToLower(u), []byte("mailto:")) {
		w.WriteString("mailto:")
	}
	if !dangerous(u) || !untrusted(n) {
		w.Write(util.EscapeHTML(u))
	}
	w.WriteString(`">`)
	w.Write(util.EscapeHTML(n.Label(src)))
	w.WriteString(`</a>`)
	return ast.WalkContinue, nil
}

func (r *blogRenderer) math(w util.BufWriter, src []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	switch n := n.(type) {
	case *passthrough.PassthroughInline:
		w.Write(util.EscapeHTML(n.Segment.Value(src)))
	case *passthrough.PassthroughBlock:
		w.WriteString("<p>")
		for i := 0; i < n.Lines().Len(); i++ {
			l := n.Lines().At(i)
			w.Write(util.EscapeHTML(l.Value(src)))
		}
		w.WriteString("</p>\n")
	}
	return ast.WalkSkipChildren, nil
}

// canonical is u with the blog's prefix in front when u is a path from the
// site's root, such as /images/x.png, which Hugo wrote as
// https://changkun.de/blog/images/x.png.
func canonical(u string) string {
	if strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") {
		return Prefix + strings.TrimPrefix(u, "/")
	}
	return u
}

// resolve points the links and images of doc that name a file beside the
// page, such as fig.png in a post's folder, at the file's address, so that
// they also work away from the page: in lists, summaries and feeds.
func resolve(doc ast.Node, links map[string]string) {
	if len(links) == 0 {
		return
	}
	to := func(dest []byte) []byte {
		name, err := url.PathUnescape(strings.TrimPrefix(string(dest), "./"))
		if a, ok := links[name]; ok && err == nil {
			return []byte(a)
		}
		return dest
	}
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		switch n := n.(type) {
		case *ast.Image:
			if entering {
				n.Destination = to(n.Destination)
			}
		case *ast.Link:
			if entering {
				n.Destination = to(n.Destination)
			}
		}
		return ast.WalkContinue, nil
	})
}

// media is the element that shows a file of each kind other than an image,
// by its extension.
var media = map[string]string{
	".mp4": "video", ".m4v": "video", ".mov": "video", ".webm": "video",
	".mp3": "audio", ".m4a": "audio", ".aac": "audio", ".ogg": "audio", ".oga": "audio", ".wav": "audio", ".flac": "audio",
}

// image draws an image, or plays a video or a sound written as one.
func (r *blogRenderer) image(w util.BufWriter, src []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.Image)
	dest := gohtml.EscapeString(canonical(string(n.Destination)))
	if el, ok := media[strings.ToLower(path.Ext(string(n.Destination)))]; ok {
		w.WriteString("<" + el + ` src="` + dest + `" controls preload="metadata"`)
		if el == "video" {
			w.WriteString(" playsinline")
		}
		if alt := plainText(n, src); len(alt) > 0 {
			w.WriteString(` aria-label="`)
			w.Write(util.EscapeHTML(alt))
			w.WriteString(`"`)
		}
		w.WriteString("></" + el + ">")
		return ast.WalkSkipChildren, nil
	}
	w.WriteString(`<img src="`)
	w.WriteString(dest)
	w.WriteString(`" alt="`)
	w.Write(util.EscapeHTML(plainText(n, src)))
	w.WriteString(`"`)
	if n.Title != nil {
		w.WriteString(` title="`)
		w.Write(util.EscapeHTML(n.Title))
		w.WriteString(`"`)
	}
	w.WriteString(` loading="lazy" decoding="async">`)
	return ast.WalkSkipChildren, nil
}

// A figure is an image alone in its paragraph that has a title, as in
// ![two nodes](fig-1.en.svg "How the nodes agree."): it is drawn with its
// title as a caption under it, and links to its file, which opens large.
//
// A drawing of an idea, an image does not draw in the page's font. So on
// the page itself, though not in lists and feeds, a figure whose image is
// a drawing of the page's bundle is drawn by writing the drawing into the
// page, cleaned again by the pipeline's whitelist, with a prefix of its
// own before its ids.
type figure struct {
	ast.BaseBlock
	image  *ast.Image
	svg    []byte // the drawing to write in place of the image, or nil
	prefix string // before the drawing's ids
	motion string // the address of the drawing's keyframes, if it moves
	scene  bool   // the drawing has a background and colours of its own
	inline bool   // write svg rather than the image
}

// KindFigure is the kind of a figure.
var KindFigure = ast.NewNodeKind("Figure")

func (n *figure) Kind() ast.NodeKind { return KindFigure }

func (n *figure) Dump(src []byte, level int) { ast.DumpHelper(n, src, level, nil, nil) }

// figures makes a figure of each paragraph of doc, parsed from src, that
// holds only an image with a title, other than a video or a sound, and
// returns them. The figure keeps the paragraph's lines, for markLines. A
// figure whose image is a drawing of the bundle, fig-N.en.svg or
// fig-N.zh.svg among links, holds the drawing read returns, when the
// whitelist takes it, and if fig-N.motion.json is among links too, the
// address of those keyframes, for motion.js to play.
func figures(doc ast.Node, src []byte, links map[string]string, read func(name string) ([]byte, error)) []*figure {
	var found []*ast.Paragraph
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		p, ok := n.(*ast.Paragraph)
		if !entering || !ok {
			return ast.WalkContinue, nil
		}
		if img, ok := p.FirstChild().(*ast.Image); ok && img == p.LastChild() && len(bytes.TrimSpace(img.Title)) > 0 {
			if _, isMedia := media[strings.ToLower(path.Ext(string(img.Destination)))]; !isMedia {
				found = append(found, p)
			}
		}
		return ast.WalkSkipChildren, nil
	})
	moving, names := motionFigures(links), map[string]string{}
	for name, addr := range links {
		names[addr] = name
	}
	var figs []*figure
	for _, p := range found {
		img := p.FirstChild().(*ast.Image)
		f := &figure{image: img}
		f.SetLines(p.Lines())
		p.RemoveChild(p, img)
		f.AppendChild(f, img)
		p.Parent().ReplaceChild(p.Parent(), p, f)
		figs = append(figs, f)
		name := names[string(img.Destination)]
		if !drawingFileRe.MatchString(name) || read == nil {
			continue
		}
		b, err := read(name)
		if err != nil {
			continue
		}
		prefix := "svg" + strconv.Itoa(len(figs)) + "-"
		if f.svg, err = ideas.InlineSVG(b, prefix, string(plainText(img, src))); err != nil {
			f.svg = nil
			continue
		}
		f.prefix = prefix
		f.motion = moving[string(img.Destination)]
		f.scene = ideas.IsScene(f.svg)
	}
	return figs
}

var (
	drawingFileRe = regexp.MustCompile(`^fig-\d+\.(en|zh)\.svg$`)
	motionFileRe  = regexp.MustCompile(`^(fig-\d+)\.motion\.json$`)
)

// motionFigures returns the addresses of the keyframes of the figures
// that move among links, by the address of each of their drawings.
func motionFigures(links map[string]string) map[string]string {
	out := map[string]string{}
	for name, addr := range links {
		m := motionFileRe.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		for _, lang := range []string{"en", "zh"} {
			if svg, ok := links[m[1]+"."+lang+".svg"]; ok {
				out[svg] = addr
			}
		}
	}
	return out
}

// figure draws a figure: its image, or its drawing, without the title,
// inside a link to its file, and the title as a caption. A drawing that
// moves is marked with the address of its keyframes and the prefix of its
// ids, for motion.js. A scene is marked as one, for the dark theme to
// leave its colours alone, in lists too.
func (r *blogRenderer) figure(w util.BufWriter, src []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*figure)
	dest := gohtml.EscapeString(canonical(string(n.image.Destination)))
	inline := n.inline && n.svg != nil
	w.WriteString("<figure")
	if n.scene {
		w.WriteString(` class="scene"`)
	}
	if inline && n.motion != "" {
		w.WriteString(` data-motion="` + gohtml.EscapeString(canonical(n.motion)) + `" data-prefix="` + n.prefix + `"`)
	}
	html.RenderAttributes(w, n, nil)
	w.WriteString(`><a class="figure-zoom" href="`)
	w.WriteString(dest)
	w.WriteString(`">`)
	if inline {
		w.Write(n.svg)
	} else {
		w.WriteString(`<img src="`)
		w.WriteString(dest)
		w.WriteString(`" alt="`)
		w.Write(util.EscapeHTML(plainText(n.image, src)))
		w.WriteString(`" loading="lazy" decoding="async">`)
	}
	w.WriteString(`</a><figcaption>`)
	w.Write(util.EscapeHTML(bytes.TrimSpace(n.image.Title)))
	w.WriteString("</figcaption></figure>\n")
	return ast.WalkSkipChildren, nil
}

func (r *blogRenderer) link(w util.BufWriter, src []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Link)
	if !entering {
		w.WriteString("</a>")
		return ast.WalkContinue, nil
	}
	w.WriteString(`<a href="`)
	w.Write(util.EscapeHTML(util.URLEscape([]byte(canonical(string(n.Destination))), true)))
	w.WriteString(`"`)
	if n.Title != nil {
		w.WriteString(` title="`)
		w.Write(util.EscapeHTML(n.Title))
		w.WriteString(`"`)
	}
	w.WriteString(">")
	return ast.WalkContinue, nil
}

// plainText is the text of n's children, without markup. The curly quotes
// and dashes the typographer puts in, as HTML entities, become characters.
func plainText(n ast.Node, src []byte) []byte {
	var b bytes.Buffer
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch c := c.(type) {
		case *ast.Text:
			b.Write(c.Segment.Value(src))
		case *ast.String:
			if c.IsCode() {
				b.WriteString(gohtml.UnescapeString(string(c.Value)))
			} else {
				b.Write(c.Value)
			}
		default:
			b.Write(plainText(c, src))
		}
	}
	return b.Bytes()
}

// code renders a fenced code block as Hugo did, with Chroma, line numbers
// in a table, and classes that syntax.css colours. A block without a known
// language takes the language Chroma guesses.
func (r *blogRenderer) code(w util.BufWriter, src []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	n := node.(*ast.FencedCodeBlock)
	var code strings.Builder
	for i := 0; i < n.Lines().Len(); i++ {
		l := n.Lines().At(i)
		code.Write(l.Value(src))
	}
	lang := ""
	if n.Info != nil {
		lang, _, _ = strings.Cut(strings.TrimSpace(string(n.Info.Segment.Value(src))), " ")
		lang, _, _ = strings.Cut(lang, "{")
	}
	if v, ok := n.AttributeString("data-line"); ok {
		fmt.Fprintf(w, `<div data-line="%s">`, v)
		defer w.WriteString("</div>")
	}
	highlight(w, code.String(), lang)
	return ast.WalkSkipChildren, nil
}

// preWrapper writes the <pre> that Hugo wrote around code, which names the
// language on the <code>.
type preWrapper struct{ lang string }

func (p preWrapper) Start(code bool, style string) string {
	if !code {
		return `<pre tabindex="0" class="chroma"><code>`
	}
	return fmt.Sprintf(`<pre tabindex="0" class="chroma"><code class="language-%s" data-lang="%s">`, p.lang, p.lang)
}

func (p preWrapper) End(code bool) string { return "</code></pre>" }

func highlight(w util.BufWriter, code, lang string) {
	var lexer chroma.Lexer
	if lang != "" {
		lexer = lexers.Get(lang)
	}
	if lexer == nil {
		if lexer = lexers.Analyse(code); lexer == nil {
			lexer = lexers.Fallback
		}
		lang = strings.ToLower(lexer.Config().Name)
	}
	it, err := chroma.Coalesce(lexer).Tokenise(nil, code)
	if err == nil {
		f := chromahtml.New(
			chromahtml.WithClasses(true),
			chromahtml.WithLineNumbers(true),
			chromahtml.LineNumbersInTable(true),
			chromahtml.TabWidth(4),
			chromahtml.WithPreWrapper(preWrapper{lang}),
		)
		var b bytes.Buffer
		if err = f.Format(&b, styles.Fallback, it); err == nil {
			w.WriteString(`<div class="highlight">`)
			w.Write(b.Bytes())
			w.WriteString("</div>\n")
			return
		}
	}
	w.WriteString(preWrapper{lang}.Start(true, ""))
	w.WriteString(gohtml.EscapeString(code))
	w.WriteString("</code></pre>\n")
}

// headingIDs gives headings the anchors Hugo gave them: the heading's
// markdown in lower case, letters, digits and _ kept, spaces and - as -,
// the rest dropped, and -1, -2 after a repeat.
type headingIDs struct{ seen map[string]bool }

func (ids *headingIDs) Generate(value []byte, kind ast.NodeKind) []byte {
	var b strings.Builder
	for _, r := range string(value) {
		switch {
		case r == '-' || r == ' ':
			b.WriteRune('-')
		case r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
		}
	}
	id := b.String()
	if id == "" {
		id = "heading"
	}
	if ids.seen[id] {
		for i := 1; ; i++ {
			if c := id + "-" + strconv.Itoa(i); !ids.seen[c] {
				id = c
				break
			}
		}
	}
	ids.seen[id] = true
	return []byte(id)
}

func (ids *headingIDs) Put(value []byte) { ids.seen[string(value)] = true }

// shortcode matches the shortcodes the content uses that wrap markdown.
var shortcode = regexp.MustCompile(`\{\{%\s*(/?)(en|zh|augmented)\s*%\}\}`)

// lastupdate is the one shortcode that writes a value, the page's date of
// last change.
var lastupdate = regexp.MustCompile(`\{\{<\s*lastupdate\s*>\}\}`)

// moreDivider ends a summary written by hand. Hugo knew only <!--more-->;
// the spaced form, which half the posts use, is taken too. Only the first
// ends the summary; the rest stay comments, as a post in two languages has
// one in each.
var moreDivider = regexp.MustCompile(`<!--\s*more\s*-->`)

const moreMarker = "HUGOMORE42"

// expand replaces the shortcodes of body with the HTML Hugo put in their
// place before it rendered the markdown: the wrapped markdown stays
// markdown between blank lines, inside a div. Each shortcode adds a line;
// shifts are the lines of the result from which one more line was added,
// in order. untrusted are the ranges of the result between the divs of
// the deep dives.
func expand(body []byte, p *Page) (out []byte, shifts []int, untrusted spans) {
	body = lastupdate.ReplaceAll(body, []byte(p.Lastmod.Format("2006/01/02")))
	last, lines, start := 0, 0, -1
	for _, m := range shortcode.FindAllSubmatchIndex(body, -1) {
		lines += bytes.Count(body[last:m[0]], []byte("\n"))
		out = append(out, body[last:m[0]]...)
		closing, name := m[3] > m[2], string(body[m[4]:m[5]])
		if closing {
			if name == "augmented" && start >= 0 {
				untrusted = append(untrusted, [2]int{start, len(out)})
				start = -1
			}
			out = append(out, "\n</div>"...)
		} else {
			class := "lang-" + name
			if name == "augmented" {
				class = "idea-augmented"
			}
			out = append(out, `<div class="`+class+`">`+"\n"...)
			if name == "augmented" {
				start = len(out)
			}
		}
		lines++
		shifts = append(shifts, lines)
		last = m[1]
	}
	out = append(out, body[last:]...)
	if start >= 0 {
		untrusted = append(untrusted, [2]int{start, len(out)})
	}
	return out, shifts, untrusted
}

// markLines gives each block at the top of doc a data-line attribute: the
// line of the markdown, as written before expand, that the block starts on.
func markLines(doc ast.Node, body []byte, shifts []int) {
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		if n.Kind() == ast.KindHTMLBlock {
			continue
		}
		at := startOf(n)
		if at < 0 {
			continue
		}
		line := bytes.Count(body[:at], []byte("\n"))
		line -= sort.SearchInts(shifts, line+1)
		n.SetAttributeString("data-line", strconv.Itoa(line))
	}
}

// startOf returns where in the source the first text of n is, or -1.
func startOf(n ast.Node) int {
	if t, ok := n.(*ast.Text); ok {
		return t.Segment.Start
	}
	if n.Type() == ast.TypeBlock && n.Lines().Len() > 0 {
		return n.Lines().At(0).Start
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if at := startOf(c); at >= 0 {
			return at
		}
	}
	return -1
}

// render renders p's markdown body into its content, summary, table of
// contents, plain text and reading time.
func render(p *Page, body []byte) error {
	body, shifts, untrusted := expand(body, p)
	divider := false
	if loc := moreDivider.FindIndex(body); loc != nil {
		divider = true
		body = slices.Concat(body[:loc[0]], []byte(moreMarker), body[loc[1]:])
		for i := range untrusted {
			for j, at := range untrusted[i] {
				if at > loc[0] {
					untrusted[i][j] = at + len(moreMarker) - (loc[1] - loc[0])
				}
			}
		}
	}
	ctx := parser.NewContext(parser.WithIDs(&headingIDs{seen: map[string]bool{}}))
	ctx.Set(untrustedKey, untrusted)
	doc := md.Parser().Parse(text.NewReader(body), parser.WithContext(ctx))
	doc.SetAttribute(untrustedAttr, untrusted)
	resolve(doc, p.links)
	figs := figures(doc, body, p.links, p.read)
	sanitizeUntrusted(doc)
	if p.lines {
		markLines(doc, body, shifts)
	}
	var out bytes.Buffer
	if err := md.Renderer().Render(&out, body, doc); err != nil {
		return err
	}
	content := out.Bytes()
	if divider {
		var summary []byte
		summary, content = splitSummary(content)
		p.Summary = template.HTML(summary)
		p.Truncated = len(bytes.TrimSpace(content)) > len(bytes.TrimSpace(summary))
	}
	p.Content = template.HTML(content)
	// The page itself, again, with the drawings written in.
	p.Article, p.HasMotion = p.Content, false
	if slices.ContainsFunc(figs, func(f *figure) bool { return f.svg != nil }) {
		for _, f := range figs {
			f.inline = true
			p.HasMotion = p.HasMotion || f.svg != nil && f.motion != ""
		}
		var article bytes.Buffer
		if err := md.Renderer().Render(&article, body, doc); err != nil {
			return err
		}
		b := article.Bytes()
		if divider {
			_, b = splitSummary(b)
		}
		p.Article = template.HTML(b)
	}
	p.TOC = toc(doc, body)
	p.Plain = stripHTML(string(content))
	words := strings.Fields(p.Plain)
	cjk := cjkRe.Match(body)
	if !divider {
		var s string
		if cjk {
			s, p.Truncated = truncateWordsByRune(words)
		} else {
			s, p.Truncated = truncateToSentence(p.Plain)
		}
		p.Summary = template.HTML(s)
	}
	count := len(words)
	if cjk {
		count = 0
		for _, w := range words {
			if n := utf8.RuneCountInString(w); n == len(w) {
				count++
			} else {
				count += n
			}
		}
		p.ReadingTime = (count + 500) / 501
	} else {
		p.ReadingTime = (count + 212) / 213
	}
	p.HasMath = hasMath(doc)
	return nil
}

// splitSummary splits rendered content at the summary marker as Hugo did:
// the paragraph that holds the marker goes, the summary is what came before.
func splitSummary(c []byte) (summary, content []byte) {
	at := bytes.Index(c, []byte(moreMarker))
	if at < 0 {
		return nil, c
	}
	start := bytes.LastIndex(c[:at], []byte("<p"))
	if start < 0 {
		start = at
	}
	end := bytes.Index(c[at:], []byte("</p"))
	if end < 0 {
		end = at + len(moreMarker)
	} else {
		end = at + end + len("</p>")
	}
	without := append(bytes.Clone(c[:start]), bytes.Trim(c[end:], "\n")...)
	return bytes.TrimSpace(without[:start]), bytes.TrimSpace(without)
}

var cjkRe = regexp.MustCompile(`\p{Han}|\p{Hangul}|\p{Hiragana}|\p{Katakana}`)

const summaryLength = 70

// truncateToSentence is the first summaryLength words of s, and on to the
// end of that sentence.
func truncateToSentence(s string) (string, bool) {
	words, last := 0, -1
	for i, r := range s {
		if unicode.IsSpace(r) {
			words++
			last = i
			if words >= summaryLength {
				break
			}
		}
	}
	if last == -1 {
		return s, false
	}
	for j, r := range s[last:] {
		if r == '.' || r == '?' || r == '!' || r == '"' || r == '\n' {
			end := last + j + utf8.RuneLen(r)
			return strings.TrimSpace(s[:end]), end < len(s)
		}
	}
	return s, false
}

// truncateWordsByRune is the first summaryLength words of words, where
// each CJK character counts as a word.
func truncateWordsByRune(words []string) (string, bool) {
	count := 0
	for i, w := range words {
		if count >= summaryLength {
			return strings.Join(words[:i], " "), true
		}
		n := utf8.RuneCountInString(w)
		switch {
		case n == len(w):
			count++
		case count+n < summaryLength:
			count += n
		default:
			for ri := range w {
				if count >= summaryLength {
					return strings.Join(append(words[:i:i], w[:ri]), " "), true
				}
				count++
			}
		}
	}
	return strings.Join(words, " "), false
}

var stripReplacer = strings.NewReplacer("\n", " ", "</p>", "\n", "<br>", "\n", "<br />", "\n")

// stripHTML is s without its tags, with runs of spaces as one, as Hugo's
// .Plain is.
func stripHTML(s string) string {
	if !strings.ContainsAny(s, "<>") {
		return s
	}
	s = stripReplacer.Replace(s)
	var b strings.Builder
	var inTag, isSpace, wasSpace bool
	for _, r := range s {
		if !inTag {
			isSpace = false
		}
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case unicode.IsSpace(r):
			isSpace = true
			fallthrough
		default:
			if !inTag && (!isSpace || !wasSpace) {
				b.WriteRune(r)
			}
		}
		wasSpace = isSpace
	}
	return b.String()
}

// hasMath reports whether doc has math for MathJax to typeset.
func hasMath(doc ast.Node) bool {
	found := false
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if k := n.Kind(); k == passthrough.KindPassthroughInline || k == passthrough.KindPassthroughBlock {
			found = true
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return found
}

// tocEntry is a heading in the table of contents.
type tocEntry struct {
	id, text string
	children []*tocEntry
}

// toc is the table of contents of doc's h2 and h3, as Hugo built it: an
// h3 without an h2 before it sits in an entry with no link.
func toc(doc ast.Node, src []byte) template.HTML {
	var rows []*tocEntry // one per h1, with the headings after it
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		h, ok := n.(*ast.Heading)
		if !ok || !entering {
			return ast.WalkContinue, nil
		}
		e := &tocEntry{}
		if id, ok := h.AttributeString("id"); ok {
			if b, ok := id.([]byte); ok {
				e.id = string(b)
			}
		}
		var b bytes.Buffer
		for c := h.FirstChild(); c != nil; c = c.NextSibling() {
			md.Renderer().Render(&b, src, c)
		}
		e.text = b.String()
		if h.Level == 1 || rows == nil {
			rows = append(rows, &tocEntry{})
		}
		if h.Level == 1 {
			*rows[len(rows)-1] = tocEntry{id: e.id, text: e.text}
			return ast.WalkSkipChildren, nil
		}
		parent := rows[len(rows)-1]
		for i := 2; i < h.Level; i++ {
			if len(parent.children) == 0 {
				parent.children = append(parent.children, &tocEntry{})
			}
			parent = parent.children[len(parent.children)-1]
		}
		parent.children = append(parent.children, e)
		return ast.WalkSkipChildren, nil
	})
	var b strings.Builder
	var write func(entries []*tocEntry, level int)
	write = func(entries []*tocEntry, level int) {
		if level > 3 || len(entries) == 0 {
			return
		}
		b.WriteString("<ul>\n")
		for _, e := range entries {
			b.WriteString("<li>")
			if e.id != "" {
				b.WriteString(`<a href="#` + gohtml.EscapeString(e.id) + `">` + e.text + "</a>")
			}
			write(e.children, level+1)
			b.WriteString("</li>\n")
		}
		b.WriteString("</ul>\n")
	}
	for _, r := range rows {
		write(r.children, 2)
	}
	if !strings.Contains(b.String(), "<li>") {
		return ""
	}
	return template.HTML("<nav>\n" + b.String() + "</nav>")
}

// urlize turns a title or tag into a path segment as Hugo did: lower case,
// letters, digits and ./_#+~ kept, spaces and - between them as one -.
func urlize(s string) string {
	var out []rune
	hyphen := false
	for _, r := range s {
		ok := strings.ContainsRune("./\\_#+~", r) || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.M, r)
		switch {
		case ok:
			if hyphen {
				out = append(out, '-')
				hyphen = false
			}
			out = append(out, unicode.ToLower(r))
		case len(out) > 0 && (r == '-' || unicode.IsSpace(r)):
			hyphen = true
		}
	}
	return string(out)
}
