// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// A diagram a model draws is an SVG file served from changkun.de, the
// origin that holds the owner's login. Shown in an <img> an SVG runs
// nothing, but opened by itself it is a document that can run script and
// load other pages. So a drawing is never published as the model wrote it:
// sanitizeSVG parses it, refuses it if it carries active content, and
// writes it out again from a whitelist of drawing elements and attributes.

// Limits on a drawing.
const (
	maxSVGBytes    = 256 << 10
	maxSVGElements = 4000
	maxSVGDepth    = 24
	maxSVGSide     = 10000 // of the viewBox, in its units
)

const (
	svgNS   = "http://www.w3.org/2000/svg"
	xlinkNS = "http://www.w3.org/1999/xlink"
	xmlNS   = "http://www.w3.org/XML/1998/namespace"
	xhtmlNS = "http://www.w3.org/1999/xhtml"
)

// svgElements are the elements a drawing keeps: shapes, text, groups, and
// the markers, gradients, clips and masks they refer to. Any other element
// is dropped with what it holds, unless svgRefused names it.
var svgElements = map[string]bool{
	"svg": true, "g": true, "defs": true,
	"path": true, "rect": true, "circle": true, "ellipse": true,
	"line": true, "polyline": true, "polygon": true,
	"text": true, "tspan": true, "textPath": true,
	"marker": true, "linearGradient": true, "radialGradient": true, "stop": true,
	"clipPath": true, "mask": true,
}

// svgText are the elements whose text is drawn.
var svgText = map[string]bool{"text": true, "tspan": true, "textPath": true}

// svgRefused are elements that run script, embed other documents, or
// change the drawing after it loads. A drawing with any of them is refused
// rather than cleaned: a model asked for a plain drawing does not write
// them, so they mean something went wrong.
var svgRefused = map[string]bool{
	"script": true, "foreignObject": true, "iframe": true, "embed": true, "object": true,
	"handler": true, "listener": true,
	"animate": true, "animateMotion": true, "animateTransform": true, "animateColor": true,
	"set": true, "discard": true,
}

// svgPresentation are the presentation attributes a drawing keeps, which
// may also come as declarations in a style attribute.
var svgPresentation = map[string]bool{
	"fill": true, "fill-opacity": true, "fill-rule": true,
	"stroke": true, "stroke-width": true, "stroke-opacity": true, "stroke-linecap": true,
	"stroke-linejoin": true, "stroke-miterlimit": true, "stroke-dasharray": true, "stroke-dashoffset": true,
	"opacity": true, "color": true, "display": true, "visibility": true, "overflow": true,
	"clip-path": true, "clip-rule": true, "mask": true,
	"marker-start": true, "marker-mid": true, "marker-end": true,
	"paint-order": true, "vector-effect": true, "shape-rendering": true, "text-rendering": true,
	"font-family": true, "font-size": true, "font-weight": true, "font-style": true, "font-variant": true,
	"letter-spacing": true, "word-spacing": true, "text-anchor": true, "text-decoration": true,
	"dominant-baseline": true, "alignment-baseline": true, "baseline-shift": true, "writing-mode": true,
	"stop-color": true, "stop-opacity": true,
}

// svgAttributes are the other attributes a drawing keeps: geometry, the
// units and placement of markers, gradients, clips and masks, and labels
// for assistive technology. href is kept only as a reference to an
// element of the same drawing.
var svgAttributes = map[string]bool{
	"id": true, "x": true, "y": true, "x1": true, "y1": true, "x2": true, "y2": true,
	"cx": true, "cy": true, "r": true, "rx": true, "ry": true, "fx": true, "fy": true, "fr": true,
	"width": true, "height": true, "d": true, "points": true, "transform": true, "pathLength": true,
	"dx": true, "dy": true, "rotate": true, "textLength": true, "lengthAdjust": true,
	"startOffset": true, "offset": true, "viewBox": true, "preserveAspectRatio": true,
	"gradientUnits": true, "gradientTransform": true, "spreadMethod": true,
	"clipPathUnits": true, "maskUnits": true, "maskContentUnits": true,
	"markerWidth": true, "markerHeight": true, "markerUnits": true, "refX": true, "refY": true, "orient": true,
	"href": true, "xml:space": true, "role": true, "aria-label": true,
}

// The font stacks a drawing's text is set in. A drawing shown in an <img>
// cannot load fonts, so it names the system's own; the Droid faces are
// the ones the server renders with, for the model's review.
const (
	fontSans  = "system-ui, -apple-system, 'Segoe UI', Roboto, 'Helvetica Neue', Arial, 'PingFang SC', 'Hiragino Sans GB', 'Noto Sans CJK SC', 'Microsoft YaHei', 'Droid Sans', 'Droid Sans Fallback', sans-serif"
	fontSerif = "'Times New Roman', Times, 'Songti SC', 'Noto Serif CJK SC', 'Droid Serif', 'Droid Sans Fallback', serif"
	fontMono  = "ui-monospace, 'SF Mono', Menlo, Consolas, 'Droid Sans Mono', 'Droid Sans Fallback', monospace"
)

var (
	svgIDRe  = regexp.MustCompile(`^[A-Za-z_][\w.:-]*$`)
	svgRefRe = regexp.MustCompile(`^#[A-Za-z_][\w.:-]*$`)
	// An url() that names an element of the same drawing, as a marker or
	// a gradient, in a value with spaces taken out and in lower case.
	svgLocalURLRe = regexp.MustCompile(`url\(['"]?#[a-z_][\w.:-]*['"]?\)`)
)

// svgNode is an element of a drawing, or, without a name, a run of text.
type svgNode struct {
	name     string
	attrs    []svgAttr
	text     string
	children []*svgNode
}

type svgAttr struct{ name, value string }

func (n *svgNode) attr(name string) (string, bool) {
	for _, a := range n.attrs {
		if a.name == name {
			return a.value, true
		}
	}
	return "", false
}

func (n *svgNode) setAttr(name, value string) {
	for i, a := range n.attrs {
		if a.name == name {
			n.attrs[i].value = value
			return
		}
	}
	n.attrs = append(n.attrs, svgAttr{name, value})
}

// sceneAttr marks the root of a scene: a drawing with a background and
// colours of its own, which the site shows as it is in either theme.
const sceneAttr = "data-scene"

// isScene reports whether the drawing root is marked as a scene.
func isScene(root *svgNode) bool {
	v, _ := root.attr(sceneAttr)
	return v == "true"
}

// IsScene reports whether drawing, as InlineSVG or the pipeline wrote it,
// is a scene.
func IsScene(drawing []byte) bool {
	// The first ">" ends the root's tag: within a value it is escaped, as
	// quotation marks are, so no value can spell the mark.
	tag, _, _ := bytes.Cut(drawing, []byte(">"))
	return bytes.Contains(tag, []byte(" "+sceneAttr+`="true"`))
}

// sanitizeDrawing is sanitizeSVG for a drawing as the model wrote it,
// marked as a scene if the plan asked for one, and only then.
func sanitizeDrawing(src []byte, scene bool) ([]byte, error) {
	root, err := readSVG(src)
	if err != nil {
		return nil, err
	}
	root.attrs = slices.DeleteFunc(root.attrs, func(a svgAttr) bool { return a.name == sceneAttr })
	if scene {
		root.setAttr(sceneAttr, "true")
	}
	return sanitizeSVG(root.bytes())
}

// sanitizeSVG returns src written out again from the whitelist, or an
// error if src is not a drawing fit to publish: not well-formed, too large,
// without a usable viewBox, or carrying script, embedded documents,
// animation, event handlers, or references outside itself. The drawing it
// returns has the width and height of its viewBox, its text in the site's
// font stacks, and, unless it is a scene, no background rectangle, so it
// sits on either theme.
func sanitizeSVG(src []byte) ([]byte, error) {
	root, err := parseSVG(src)
	if err != nil {
		return nil, err
	}
	out := root.bytes()
	if len(out) > maxSVGBytes {
		return nil, fmt.Errorf("the drawing is %d bytes, more than %d", len(out), maxSVGBytes)
	}
	return out, nil
}

// InlineSVG returns the drawing src fit to write into a page's HTML,
// labelled for assistive technology with label: sanitized as sanitizeSVG
// does, with prefix before every id and every reference to one, so that
// drawings on one page never share an id, and without the sans-serif font
// family sanitizeSVG gives it, so that its text takes the page's font. It
// returns an error if src is not a drawing fit to publish.
func InlineSVG(src []byte, prefix, label string) ([]byte, error) {
	if !svgIDRe.MatchString(prefix + "x") {
		return nil, fmt.Errorf("%q cannot begin an id", prefix)
	}
	root, err := parseSVG(src)
	if err != nil {
		return nil, err
	}
	prefixIDs(root, prefix)
	dropSans(root)
	root.setAttr("role", "img")
	root.setAttr("aria-label", label)
	out := root.bytes()
	if len(out) > maxSVGBytes {
		return nil, fmt.Errorf("the drawing is %d bytes, more than %d", len(out), maxSVGBytes)
	}
	return out, nil
}

// svgURLRe is an url() that names an element of the same drawing, as a
// value spells it.
var svgURLRe = regexp.MustCompile(`url\(\s*['"]?\s*#([A-Za-z_][\w.:-]*)\s*['"]?\s*\)`)

// prefixIDs puts prefix before the ids of the drawing below n and before
// the names in its references to them, in href and in url().
func prefixIDs(n *svgNode, prefix string) {
	for i, a := range n.attrs {
		switch {
		case a.name == "id":
			n.attrs[i].value = prefix + a.value
		case a.name == "href":
			n.attrs[i].value = "#" + prefix + strings.TrimPrefix(strings.TrimSpace(a.value), "#")
		case strings.Contains(strings.ToLower(a.value), "url("):
			n.attrs[i].value = svgURLRe.ReplaceAllString(a.value, "url(#"+prefix+"$1)")
		}
	}
	for _, c := range n.children {
		if c.name != "" {
			prefixIDs(c, prefix)
		}
	}
}

// dropSans removes the sans-serif font stack below n, which setFonts gave
// to text in no other family; serif and monospaced text keep theirs.
func dropSans(n *svgNode) {
	n.attrs = slices.DeleteFunc(n.attrs, func(a svgAttr) bool { return a.name == "font-family" && a.value == fontSans })
	for _, c := range n.children {
		if c.name != "" {
			dropSans(c)
		}
	}
}

// parseSVG parses src into the tree of a drawing fit to publish.
func parseSVG(src []byte) (*svgNode, error) {
	root, err := readSVG(src)
	if err != nil {
		return nil, err
	}
	if err := fitRoot(root); err != nil {
		return nil, err
	}
	setFonts(root, true)
	if !isScene(root) {
		dropBackground(root)
	}
	return root, nil
}

// readSVG parses src into the tree of what a drawing keeps.
func readSVG(src []byte) (*svgNode, error) {
	if len(src) > maxSVGBytes {
		return nil, fmt.Errorf("the drawing is %d bytes, more than %d", len(src), maxSVGBytes)
	}
	d := xml.NewDecoder(bytes.NewReader(src))
	d.Strict = true
	d.Entity = xml.HTMLEntity // a model may write &nbsp; or &times;

	var (
		root     *svgNode
		stack    []*svgNode
		skip     int // depth inside an element being dropped
		elements int
		closed   bool
	)
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the drawing is not well-formed XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if closed {
				return nil, errors.New("the drawing has content after its root element")
			}
			elements++
			if elements > maxSVGElements {
				return nil, fmt.Errorf("the drawing has more than %d elements", maxSVGElements)
			}
			if len(stack)+skip >= maxSVGDepth {
				return nil, fmt.Errorf("the drawing nests deeper than %d elements", maxSVGDepth)
			}
			name := t.Name.Local
			if t.Name.Space == xhtmlNS || svgRefused[name] {
				return nil, fmt.Errorf("the drawing has a <%s> element", name)
			}
			if err := refuseActive(t.Attr); err != nil {
				return nil, err
			}
			inSVG := t.Name.Space == svgNS || t.Name.Space == ""
			if skip > 0 || !inSVG || !svgElements[name] || root == nil && name != "svg" {
				if root == nil {
					return nil, fmt.Errorf("the drawing's root is <%s>, not <svg>", name)
				}
				skip++
				continue
			}
			attrs, err := cleanAttrs(t.Attr)
			if err != nil {
				return nil, fmt.Errorf("<%s>: %w", name, err)
			}
			n := &svgNode{name: name, attrs: attrs}
			if root == nil {
				root = n
				if slices.ContainsFunc(t.Attr, func(a xml.Attr) bool {
					return a.Name.Space == "" && a.Name.Local == sceneAttr && a.Value == "true"
				}) {
					root.setAttr(sceneAttr, "true")
				}
			} else {
				top := stack[len(stack)-1]
				top.children = append(top.children, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			if skip > 0 {
				skip--
				continue
			}
			stack = stack[:len(stack)-1]
			closed = len(stack) == 0
		case xml.CharData:
			if skip > 0 || len(stack) == 0 {
				if closed && len(bytes.TrimSpace(t)) > 0 {
					return nil, errors.New("the drawing has content after its root element")
				}
				continue
			}
			if top := stack[len(stack)-1]; svgText[top.name] {
				top.children = append(top.children, &svgNode{text: string(t)})
			}
		case xml.ProcInst:
			if t.Target != "xml" || root != nil {
				return nil, fmt.Errorf("the drawing has a processing instruction <?%s?>", t.Target)
			}
		case xml.Directive:
			return nil, errors.New("the drawing has a DOCTYPE or other declaration")
		}
	}
	if root == nil || !closed {
		return nil, errors.New("the drawing has no complete <svg> element")
	}
	return root, nil
}

// refuseActive returns an error if attrs hold an event handler or a
// reference to anything outside the drawing, on any element, kept or not.
func refuseActive(attrs []xml.Attr) error {
	for _, a := range attrs {
		name := strings.ToLower(a.Name.Local)
		if strings.HasPrefix(name, "on") {
			return fmt.Errorf("the drawing has an event handler, %s", a.Name.Local)
		}
		if name == "href" && !svgRefRe.MatchString(strings.TrimSpace(a.Value)) {
			return fmt.Errorf("the drawing refers outside itself, href=%q", a.Value)
		}
	}
	return nil
}

// cleanAttrs returns the attributes of attrs the whitelist keeps, with a
// style attribute's declarations as attributes of their own, or an error
// if a value could refer outside the drawing.
func cleanAttrs(attrs []xml.Attr) ([]svgAttr, error) {
	var out, styled []svgAttr
	for _, a := range attrs {
		var name string
		switch {
		case a.Name.Space == "":
			name = a.Name.Local
		case (a.Name.Space == xlinkNS || a.Name.Space == "xlink") && a.Name.Local == "href":
			name = "href"
		case a.Name.Space == xmlNS && a.Name.Local == "space":
			name = "xml:space"
		default:
			continue // namespace declarations, and other tools' attributes
		}
		if name == "style" {
			for decl := range strings.SplitSeq(a.Value, ";") {
				prop, value, ok := strings.Cut(decl, ":")
				prop = strings.ToLower(strings.TrimSpace(prop))
				value = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value), "!important"))
				if !ok || !svgPresentation[prop] || value == "" {
					continue
				}
				if err := checkValue(prop, value); err != nil {
					return nil, err
				}
				styled = append(styled, svgAttr{prop, value})
			}
			continue
		}
		if !svgPresentation[name] && !svgAttributes[name] {
			continue
		}
		if name == "id" && !svgIDRe.MatchString(a.Value) {
			continue
		}
		if err := checkValue(name, a.Value); err != nil {
			return nil, err
		}
		out = append(out, svgAttr{name, a.Value})
	}
	// A declaration in style wins over the attribute, as in CSS.
	for _, s := range styled {
		n := svgNode{attrs: out}
		n.setAttr(s.name, s.value)
		out = n.attrs
	}
	return out, nil
}

// checkValue returns an error if the value of an attribute could load
// anything: an url() that does not name an element of the drawing, or a
// backslash, with which CSS spells url( another way.
func checkValue(name, v string) error {
	if strings.ContainsRune(v, '\\') {
		return fmt.Errorf("%s has a backslash", name)
	}
	compact := strings.ToLower(strings.Join(strings.Fields(v), ""))
	if strings.Contains(svgLocalURLRe.ReplaceAllString(compact, ""), "url(") {
		return fmt.Errorf("%s refers outside the drawing: %q", name, v)
	}
	for _, bad := range []string{"javascript:", "vbscript:", "expression(", "@import"} {
		if strings.Contains(compact, bad) {
			return fmt.Errorf("%s holds %q", name, bad)
		}
	}
	return nil
}

// fitRoot checks the root's viewBox and gives the root its size, so that
// the drawing shows at the size it was drawn for and no wider than the
// page.
func fitRoot(root *svgNode) error {
	vb, ok := root.attr("viewBox")
	if !ok {
		return errors.New("the drawing has no viewBox")
	}
	f := strings.FieldsFunc(vb, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(f) != 4 {
		return fmt.Errorf("the viewBox %q is not four numbers", vb)
	}
	var n [4]float64
	for i, s := range f {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return fmt.Errorf("the viewBox %q is not four numbers", vb)
		}
		n[i] = v
	}
	w, h := n[2], n[3]
	if !(w > 0 && h > 0 && w <= maxSVGSide && h <= maxSVGSide) {
		return fmt.Errorf("the viewBox %q has no usable size", vb)
	}
	if r := h / w; r < 0.25 || r > 2 {
		return fmt.Errorf("the viewBox %q is out of proportion: between 4:1 and 1:2 fit a page", vb)
	}
	root.setAttr("width", strconv.FormatFloat(w, 'f', -1, 64))
	root.setAttr("height", strconv.FormatFloat(h, 'f', -1, 64))
	return nil
}

// setFonts sets every font-family to the site's stack of its kind. The
// root always has one, so text without a family is set in sans-serif.
func setFonts(n *svgNode, root bool) {
	if f, ok := n.attr("font-family"); ok || root {
		n.setAttr("font-family", fontStack(f))
	}
	for _, c := range n.children {
		if c.name != "" {
			setFonts(c, false)
		}
	}
}

func fontStack(family string) string {
	f := strings.ToLower(family)
	switch {
	case strings.Contains(f, "mono") || strings.Contains(f, "courier") || strings.Contains(f, "consol"):
		return fontMono
	case strings.Contains(f, "serif") && !strings.Contains(f, "sans") || strings.Contains(f, "times"):
		return fontSerif
	}
	return fontSans
}

// dropBackground removes a white rectangle that covers the whole drawing,
// which models draw out of habit: a drawing is transparent, so that it
// sits on the page's own background in either theme.
func dropBackground(root *svgNode) {
	vb, _ := root.attr("viewBox")
	f := strings.FieldsFunc(vb, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	num := func(n *svgNode, name string, def float64) float64 {
		v, ok := n.attr(name)
		if !ok {
			return def
		}
		if v == "100%" {
			return 1e9
		}
		x, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), "px"), 64)
		if err != nil {
			return -1e9
		}
		return x
	}
	var minX, minY, w, h float64
	minX, _ = strconv.ParseFloat(f[0], 64)
	minY, _ = strconv.ParseFloat(f[1], 64)
	w, _ = strconv.ParseFloat(f[2], 64)
	h, _ = strconv.ParseFloat(f[3], 64)
	for i, c := range root.children {
		if c.name == "defs" {
			continue
		}
		if c.name != "rect" {
			return
		}
		fill, _ := c.attr("fill")
		switch strings.ToLower(strings.Join(strings.Fields(fill), "")) {
		case "white", "#fff", "#ffffff", "rgb(255,255,255)":
		default:
			return
		}
		if num(c, "x", 0) <= minX && num(c, "y", 0) <= minY &&
			num(c, "width", 0) >= w && num(c, "height", 0) >= h {
			root.children = append(root.children[:i:i], root.children[i+1:]...)
		}
		return
	}
}

// bytes writes the drawing out.
func (n *svgNode) bytes() []byte {
	var b bytes.Buffer
	n.write(&b, true)
	return b.Bytes()
}

func (n *svgNode) write(b *bytes.Buffer, root bool) {
	if n.name == "" {
		xml.EscapeText(b, []byte(n.text))
		return
	}
	b.WriteString("<" + n.name)
	if root {
		b.WriteString(` xmlns="` + svgNS + `"`)
	}
	for _, a := range n.attrs {
		b.WriteString(" " + a.name + `="`)
		xml.EscapeText(b, []byte(a.value))
		b.WriteString(`"`)
	}
	if len(n.children) == 0 {
		b.WriteString("/>")
		return
	}
	b.WriteString(">")
	for _, c := range n.children {
		c.write(b, false)
	}
	b.WriteString("</" + n.name + ">")
}

// labelKey is a run of text as it is drawn: trimmed, with its spaces as
// one.
func labelKey(s string) string { return strings.Join(strings.Fields(s), " ") }

// A label is what one <text> element of a drawing draws: its runs of
// text in order, most often one for each line, sometimes a word set in
// italics or as a subscript. A label is translated as a whole, and its
// translation given back run by run, so that the same words in two
// labels can be translated apart, and a label in two lines keeps each
// part of its translation on its line.
type label struct {
	index int      // of its <text> among the drawing's <text> elements
	runs  []string // its runs as drawn, without the spaces around them
}

// textElements returns the <text> elements of the drawing below n, in
// order.
func textElements(n *svgNode) []*svgNode {
	var out []*svgNode
	var walk func(n *svgNode)
	walk = func(n *svgNode) {
		if n.name == "text" {
			out = append(out, n)
			return
		}
		for _, c := range n.children {
			if c.name != "" {
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// runsOf returns the runs of text below the element n that draw
// something, in order.
func runsOf(n *svgNode) []*svgNode {
	var out []*svgNode
	var walk func(n *svgNode)
	walk = func(n *svgNode) {
		for _, c := range n.children {
			switch {
			case c.name != "":
				walk(c)
			case labelKey(c.text) != "":
				out = append(out, c)
			}
		}
	}
	walk(n)
	return out
}

// setRun replaces the text of the run r, keeping the spaces around it.
func setRun(r *svgNode, text string) {
	lead := r.text[:len(r.text)-len(strings.TrimLeftFunc(r.text, unicode.IsSpace))]
	trail := r.text[len(strings.TrimRightFunc(r.text, unicode.IsSpace)):]
	r.text = lead + text + trail
}

// svgLabels returns the labels of a sanitized drawing that have a letter
// in them: what a translation changes.
func svgLabels(svg []byte) ([]label, error) {
	root, err := parseSVG(svg)
	if err != nil {
		return nil, err
	}
	var out []label
	for i, t := range textElements(root) {
		l := label{index: i}
		letters := false
		for _, r := range runsOf(t) {
			k := labelKey(r.text)
			l.runs = append(l.runs, k)
			letters = letters || strings.IndexFunc(k, unicode.IsLetter) >= 0
		}
		if letters {
			out = append(out, l)
		}
	}
	return out, nil
}

// translateSVG returns a sanitized drawing with the runs of each of its
// labels that tr names, by the label's index, replaced by tr's runs,
// checked again as any drawing is. A label whose runs tr does not give
// one for one is an error.
func translateSVG(svg []byte, tr map[int][]string) ([]byte, error) {
	root, err := parseSVG(svg)
	if err != nil {
		return nil, err
	}
	texts := textElements(root)
	for i, runs := range tr {
		if i < 0 || i >= len(texts) {
			return nil, fmt.Errorf("the drawing has no label %d", i)
		}
		have := runsOf(texts[i])
		if len(have) != len(runs) {
			return nil, fmt.Errorf("label %d has %d runs, not %d", i, len(have), len(runs))
		}
		for j, r := range have {
			setRun(r, runs[j])
		}
	}
	return sanitizeSVG(root.bytes())
}

// lineLayout says how a label is set in lines, when it is set as the
// figure rules ask: one run of text, or one <tspan> for each line, the
// first of which may be text of the <text> itself, each holding only its
// text, and each after the first moved to its line by dy or y.
type lineLayout struct {
	lines []*svgNode // each line's <tspan>, or nil for text of the <text> itself
	x     string     // where each line starts
	dy    bool       // lines are moved by dy, not placed by y
	pitch float64    // the distance between two lines
	unit  string     // of pitch, for dy: "", "px", "em" or "ex"
	y1    float64    // the first line's y, for y
}

var lengthRe = regexp.MustCompile(`^\s*(-?(?:\d+\.?\d*|\.\d+))(em|ex|px)?\s*$`)

// length parses an SVG length of a text's dy, such as 1.25em or 24.
func length(s string) (float64, string, bool) {
	m := lengthRe.FindStringSubmatch(s)
	if m == nil {
		return 0, "", false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	return v, m[2], err == nil
}

// layoutOf returns the line layout of the <text> element t, or false if
// t is not set in lines as the figure rules ask, or holds an id below it,
// which a change of its lines could lose.
func layoutOf(t *svgNode) (lineLayout, bool) {
	var l lineLayout
	for i, c := range t.children {
		switch {
		case c.name == "" && labelKey(c.text) == "":
		case c.name == "" && i == 0:
			l.lines = append(l.lines, nil)
		case c.name == "tspan" && len(runsOf(c)) == 1 && len(c.children) == 1:
			if _, ok := c.attr("id"); ok {
				return l, false
			}
			l.lines = append(l.lines, c)
		default:
			return l, false
		}
	}
	if len(l.lines) == 0 {
		return l, false
	}
	l.x, _ = t.attr("x")
	if first := l.lines[0]; first != nil {
		if x, ok := first.attr("x"); ok {
			l.x = x
		}
	}
	l.dy, l.pitch, l.unit = true, 1.25, "em"
	if len(l.lines) > 1 {
		second := l.lines[1]
		if x, ok := second.attr("x"); ok {
			l.x = x
		}
		dy, hasDY := second.attr("dy")
		y2, hasY := second.attr("y")
		switch {
		case hasDY && !hasY:
			v, unit, ok := length(dy)
			if !ok {
				return l, false
			}
			l.pitch, l.unit = v, unit
		case hasY && !hasDY:
			y1, _ := t.attr("y")
			if first := l.lines[0]; first != nil {
				if y, ok := first.attr("y"); ok {
					y1 = y
				}
			}
			a, errA := strconv.ParseFloat(strings.TrimSpace(y1), 64)
			b, errB := strconv.ParseFloat(strings.TrimSpace(y2), 64)
			if errA != nil || errB != nil {
				return l, false
			}
			l.dy, l.pitch, l.y1 = false, b-a, a
		default:
			return l, false
		}
	}
	if l.x == "" {
		return l, false
	}
	return l, true
}

// number writes v with at most two decimals.
func number(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

// reline sets the <text> element t in lines, keeping the middle of the
// block of lines where it was, or returns false if t is not set in lines
// as the figure rules ask.
func reline(t *svgNode, lines []string) bool {
	l, ok := layoutOf(t)
	if !ok {
		return false
	}
	n, m := len(l.lines), len(lines)
	shift := -float64(m-n) / 2 * l.pitch // of the first line
	// A line is a copy of the line it replaces, or of the last line.
	model := func(j int) []svgAttr {
		k := min(j, n-1)
		if l.lines[k] == nil {
			return nil
		}
		var attrs []svgAttr
		for _, a := range l.lines[k].attrs {
			// The first line, moved by dy, keeps a y it starts from.
			if a.name != "x" && a.name != "dy" && (a.name != "y" || j == 0 && l.dy) {
				attrs = append(attrs, a)
			}
		}
		return attrs
	}
	var children []*svgNode
	for j, text := range lines {
		ts := &svgNode{name: "tspan", attrs: model(j)}
		ts.setAttr("x", l.x)
		switch {
		case !l.dy:
			ts.setAttr("y", number(l.y1+shift+float64(j)*l.pitch))
		case j == 0:
			first := 0.0
			if l.lines[0] != nil {
				if dy, ok := l.lines[0].attr("dy"); ok {
					v, unit, ok := length(dy)
					if !ok || unit != l.unit && v != 0 {
						return false
					}
					first = v
				}
			}
			if d := first + shift; d != 0 {
				ts.setAttr("dy", number(d)+l.unit)
			}
		default:
			ts.setAttr("dy", number(l.pitch)+l.unit)
		}
		ts.children = []*svgNode{{text: text}}
		children = append(children, ts)
	}
	t.children = children
	return true
}

// relineSVG returns a sanitized drawing with the labels that lines names,
// by their index, given those lines: one for one in place of the label's
// runs, or, for a label set in lines, as many lines as given, the block
// of lines kept centred where it was. It skips a label it cannot change
// so, and says why in the errors it returns with the drawing.
func relineSVG(svg []byte, lines map[int][]string) ([]byte, []error) {
	root, err := parseSVG(svg)
	if err != nil {
		return nil, []error{err}
	}
	texts := textElements(root)
	var errs []error
	for _, i := range slices.Sorted(maps.Keys(lines)) {
		ls := lines[i]
		if i < 0 || i >= len(texts) {
			errs = append(errs, fmt.Errorf("the drawing has no label %d", i))
			continue
		}
		if len(ls) == 0 || !slices.ContainsFunc(ls, func(s string) bool { return labelKey(s) != "" }) {
			errs = append(errs, fmt.Errorf("label %d came back empty", i))
			continue
		}
		have := runsOf(texts[i])
		if len(have) == len(ls) {
			for j, r := range have {
				setRun(r, labelKey(ls[j]))
			}
			continue
		}
		for j := range ls {
			ls[j] = labelKey(ls[j])
		}
		if !reline(texts[i], ls) {
			errs = append(errs, fmt.Errorf("label %d is not set in lines, so it keeps its %d runs", i, len(have)))
		}
	}
	out, err := sanitizeSVG(root.bytes())
	if err != nil {
		return nil, append(errs, err)
	}
	return out, errs
}
