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
	"regexp"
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

// sanitizeSVG returns src written out again from the whitelist, or an
// error if src is not a drawing fit to publish: not well-formed, too large,
// without a usable viewBox, or carrying script, embedded documents,
// animation, event handlers, or references outside itself. The drawing it
// returns has the width and height of its viewBox, its text in the site's
// font stacks, and no background rectangle, so it sits on either theme.
func sanitizeSVG(src []byte) ([]byte, error) {
	root, err := parseSVG(src)
	if err != nil {
		return nil, err
	}
	out := root.bytes(nil)
	if len(out) > maxSVGBytes {
		return nil, fmt.Errorf("the drawing is %d bytes, more than %d", len(out), maxSVGBytes)
	}
	return out, nil
}

// parseSVG parses src into the tree of what a drawing keeps.
func parseSVG(src []byte) (*svgNode, error) {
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
	if err := fitRoot(root); err != nil {
		return nil, err
	}
	setFonts(root, true)
	dropBackground(root)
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

// bytes writes the drawing out, with each run of text that tr names
// replaced by its translation.
func (n *svgNode) bytes(tr map[string]string) []byte {
	var b bytes.Buffer
	n.write(&b, tr, true)
	return b.Bytes()
}

func (n *svgNode) write(b *bytes.Buffer, tr map[string]string, root bool) {
	if n.name == "" {
		text := n.text
		if t, ok := tr[labelKey(text)]; ok {
			lead := text[:len(text)-len(strings.TrimLeftFunc(text, unicode.IsSpace))]
			trail := text[len(strings.TrimRightFunc(text, unicode.IsSpace)):]
			text = lead + t + trail
		}
		xml.EscapeText(b, []byte(text))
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
		c.write(b, tr, false)
	}
	b.WriteString("</" + n.name + ">")
}

// labelKey is a run of text as it is drawn: trimmed, with its spaces as
// one.
func labelKey(s string) string { return strings.Join(strings.Fields(s), " ") }

// svgLabels returns the texts drawn in a sanitized drawing that have a
// letter in them, each once, in order: what a translation changes.
func svgLabels(svg []byte) ([]string, error) {
	root, err := parseSVG(svg)
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	var walk func(n *svgNode)
	walk = func(n *svgNode) {
		if n.name == "" {
			if k := labelKey(n.text); k != "" && !seen[k] && strings.IndexFunc(k, unicode.IsLetter) >= 0 {
				seen[k] = true
				out = append(out, k)
			}
			return
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	walk(root)
	return out, nil
}

// translateSVG returns a sanitized drawing with its labels replaced as tr
// says, checked again as any drawing is.
func translateSVG(svg []byte, tr map[string]string) ([]byte, error) {
	root, err := parseSVG(svg)
	if err != nil {
		return nil, err
	}
	return sanitizeSVG(root.bytes(tr))
}
