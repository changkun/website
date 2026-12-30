// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

// cleanSVG is a drawing as a model writes one: a marker, a label in two
// lines, a style attribute and an xlink reference.
const cleanSVG = `<?xml version="1.0" encoding="UTF-8"?>
<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 560 300" width="1200" font-family="Inter, sans-serif">
  <!-- a comment -->
  <title>Two nodes</title>
  <defs>
    <marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="8" markerHeight="8" orient="auto">
      <path d="M0 0 L10 5 L0 10 z" fill="#2563eb"/>
    </marker>
    <path id="curve" d="M40 250 Q280 180 520 250"/>
  </defs>
  <rect x="40" y="40" width="180" height="80" rx="10" fill="#dbeafe" stroke="#1a1a1a" style="stroke-width: 2; cursor: pointer"/>
  <text x="130" y="88" text-anchor="middle" font-size="22">Honest node</text>
  <path d="M220 80 H340" stroke="#2563eb" stroke-width="2" marker-end="url(#arrow)"/>
  <text x="430" y="70" font-size="20" font-family="Georgia, serif"><tspan x="430">Byzantine</tspan><tspan x="430" dy="1.25em">node &amp; liar</tspan></text>
  <text font-size="18"><textPath xlink:href="#curve">along the curve</textPath></text>
  <text x="280" y="290" font-size="18" font-family="monospace">f &lt; n/3</text>
</svg>`

func TestSanitizeSVGKeepsADrawing(t *testing.T) {
	out, err := sanitizeSVG([]byte(cleanSVG))
	if err != nil {
		t.Fatalf("sanitizeSVG() error: %v", err)
	}
	s := string(out)
	for _, want := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300" width="560" font-family="system-ui,`,
		`height="300"`,
		`marker-end="url(#arrow)"`,
		`stroke-width="2"`,
		`<textPath href="#curve">along the curve</textPath>`,
		`<tspan x="430" dy="1.25em">node &amp; liar</tspan>`,
		`font-family="&#39;Times New Roman&#39;`,
		`font-family="ui-monospace`,
		`f &lt; n/3`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the drawing lost %q:\n%s", want, s)
		}
	}
	for _, gone := range []string{"<?xml", "comment", "<title", "cursor", "xmlns:xlink", "Inter", "1200"} {
		if strings.Contains(s, gone) {
			t.Errorf("the drawing still has %q:\n%s", gone, s)
		}
	}
	again, err := sanitizeSVG(out)
	if err != nil {
		t.Fatalf("sanitizeSVG() refused its own output: %v", err)
	}
	if !bytes.Equal(again, out) {
		t.Errorf("sanitizeSVG() is not stable:\n%s\n%s", out, again)
	}
}

func TestSanitizeSVGRefuses(t *testing.T) {
	const head = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300">`
	tests := []struct {
		name, svg string
	}{
		{"script", head + `<script>alert(1)</script></svg>`},
		{"script in a dropped element", head + `<switch><script>alert(1)</script></switch></svg>`},
		{"foreignObject", head + `<foreignObject><div xmlns="http://www.w3.org/1999/xhtml">x</div></foreignObject></svg>`},
		{"xhtml", head + `<p xmlns="http://www.w3.org/1999/xhtml">x</p></svg>`},
		{"event handler", head + `<rect width="10" height="10" onclick="alert(1)"/></svg>`},
		{"event handler on the root", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300" onload="alert(1)"></svg>`},
		{"animation", head + `<rect width="10" height="10"><set attributeName="fill" to="red"/></rect></svg>`},
		{"external href", head + `<a href="https://evil.example/"><text>x</text></a></svg>`},
		{"javascript href", head + `<a xlink:href="javascript:alert(1)" xmlns:xlink="http://www.w3.org/1999/xlink"><text>x</text></a></svg>`},
		{"external image", head + `<image href="https://evil.example/x.png" width="10" height="10"/></svg>`},
		{"data image", head + `<image href="data:image/svg+xml;base64,AAAA" width="10" height="10"/></svg>`},
		{"external url in fill", head + `<rect width="10" height="10" fill="url(https://evil.example/x.svg#g)"/></svg>`},
		{"external url in style", head + `<rect width="10" height="10" style="fill: url( 'https://evil.example/x' )"/></svg>`},
		{"escaped url", head + `<rect width="10" height="10" fill="u\72l(https://evil.example/)"/></svg>`},
		{"doctype", `<!DOCTYPE svg [<!ENTITY x "y">]>` + head + `</svg>`},
		{"processing instruction", head + `<?xml-stylesheet href="https://evil.example/x.css"?></svg>`},
		{"no viewBox", `<svg xmlns="http://www.w3.org/2000/svg" width="560" height="300"></svg>`},
		{"empty viewBox", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 0 0"></svg>`},
		{"tall viewBox", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 900"></svg>`},
		{"not svg", `<html><body>x</body></html>`},
		{"not well-formed", head + `<rect></svg>`},
		{"two roots", head + `</svg><svg viewBox="0 0 1 1"></svg>`},
		{"too large", head + strings.Repeat(`<rect width="1" height="1"/>`, 12000) + `</svg>`},
		{"too deep", head + strings.Repeat("<g>", 30) + strings.Repeat("</g>", 30) + `</svg>`},
		{"prose", "Here is the figure you asked for."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := sanitizeSVG([]byte(tt.svg))
			if err == nil {
				t.Fatalf("sanitizeSVG() = %s, want an error", out)
			}
			t.Log(err)
		})
	}
}

// TestSanitizeSVGDrops checks that what is not on the whitelist, but runs
// nothing, is dropped and the drawing kept.
func TestSanitizeSVGDrops(t *testing.T) {
	in := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:inkscape="http://www.inkscape.org/namespaces/inkscape" viewBox="0 0 560 300">
<style>@import url(https://evil.example/x.css); text { fill: red }</style>
<rect width="560" height="300" fill="#FFFFFF"/>
<metadata><x>y</x></metadata>
<filter id="f"><feGaussianBlur stdDeviation="2"/></filter>
<use href="#a"/>
<g class="c" inkscape:label="layer" data-x="1" id="9bad"><circle cx="10" cy="10" r="5" filter="url(#f)"/></g>
</svg>`
	out, err := sanitizeSVG([]byte(in))
	if err != nil {
		t.Fatalf("sanitizeSVG() error: %v", err)
	}
	s := string(out)
	for _, gone := range []string{"style", "evil", "#FFFFFF", "metadata", "filter", "feGaussianBlur", "<use", "class", "inkscape", "data-x", "9bad"} {
		if strings.Contains(s, gone) {
			t.Errorf("the drawing still has %q:\n%s", gone, s)
		}
	}
	if !strings.Contains(s, `<circle cx="10" cy="10" r="5"/>`) {
		t.Errorf("the drawing lost its circle:\n%s", s)
	}
}

func TestTranslateSVG(t *testing.T) {
	svg, err := sanitizeSVG([]byte(cleanSVG))
	if err != nil {
		t.Fatal(err)
	}
	labels, err := svgLabels(svg)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range labels {
		got = append(got, fmt.Sprintf("%d:%s", l.index, strings.Join(l.runs, "/")))
	}
	want := "0:Honest node 1:Byzantine/node & liar 2:along the curve 3:f < n/3"
	if strings.Join(got, " ") != want {
		t.Fatalf("svgLabels() = %q, want %q", strings.Join(got, " "), want)
	}
	zh, err := translateSVG(svg, map[int][]string{0: {"诚实节点"}, 1: {"拜占庭", "节点与<说谎者>"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{">诚实节点</text>", ">节点与&lt;说谎者&gt;</tspan>", ">拜占庭</tspan>", ">along the curve</textPath>"} {
		if !strings.Contains(string(zh), w) {
			t.Errorf("the translated drawing is missing %q:\n%s", w, zh)
		}
	}
	if _, err := translateSVG(svg, map[int][]string{1: {"拜占庭节点"}}); err == nil {
		t.Error("translateSVG() took one run for a label of two")
	}
	if _, err := translateSVG(svg, map[int][]string{9: {"x"}}); err == nil {
		t.Error("translateSVG() took a label the drawing does not have")
	}
}

// TestTranslateSVGPerElement checks that the same words in two labels are
// translated apart, and that a label in two lines keeps each part of its
// translation in its own line.
func TestTranslateSVGPerElement(t *testing.T) {
	src := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300">` +
		`<text x="140" y="80" text-anchor="middle"><tspan x="140">Update GP on</tspan><tspan x="140" dy="1.25em">latent utility f(x)</tspan></text>` +
		`<text x="40" y="280">latent utility f(x)</text></svg>`
	svg, err := sanitizeSVG([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	zh, err := translateSVG(svg, map[int][]string{0: {"用潜在效用 f(x)", "更新 GP"}, 1: {"潜在效用 f(x)"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		`<tspan x="140">用潜在效用 f(x)</tspan><tspan x="140" dy="1.25em">更新 GP</tspan>`,
		`<text x="40" y="280">潜在效用 f(x)</text>`,
	} {
		if !strings.Contains(string(zh), w) {
			t.Errorf("the translated drawing is missing %q:\n%s", w, zh)
		}
	}
}

// TestRelineSVG checks that a label set in lines takes more or fewer
// lines, centred where it was, and that a label set otherwise keeps its
// number of runs.
func TestRelineSVG(t *testing.T) {
	src := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300">` +
		`<text x="100" y="60" font-size="20">一行很长的标签</text>` +
		`<text x="300" y="60"><tspan x="300" font-weight="bold">第一行</tspan><tspan x="300" dy="1.2em" font-weight="bold">第二行</tspan></text>` +
		`<text x="100" y="200"><tspan x="100" y="200">上</tspan><tspan x="100" y="224">中</tspan><tspan x="100" y="248">下</tspan></text>` +
		`<text x="300" y="200"><tspan font-style="italic">f</tspan>(x) 很长</text>` +
		`<text id="t" x="40" y="280"><tspan id="keep" x="40">甲</tspan><tspan x="40" dy="1em">乙</tspan></text></svg>`
	svg, err := sanitizeSVG([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	out, errs := relineSVG(svg, map[int][]string{
		0: {"一行很长", "的标签"},
		1: {"一行"},
		2: {"一", "二"},
		3: {"g", "(x) 短"},
		4: {"甲", "乙", "丙"},
		5: {"x"},
	})
	got := string(out)
	for _, w := range []string{
		`<text x="100" y="60" font-size="20"><tspan x="100" dy="-0.63em">一行很长</tspan><tspan x="100" dy="1.25em">的标签</tspan></text>`,
		`<text x="300" y="60"><tspan font-weight="bold" x="300" dy="0.6em">一行</tspan></text>`,
		`<tspan x="100" y="212">一</tspan><tspan x="100" y="236">二</tspan>`,
		`<tspan font-style="italic">g</tspan>(x) 短</text>`,
		`<tspan id="keep" x="40">甲</tspan><tspan x="40" dy="1em">乙</tspan>`,
	} {
		if !strings.Contains(got, w) {
			t.Errorf("the drawing lacks %q:\n%s", w, got)
		}
	}
	if len(errs) != 2 {
		t.Errorf("errors = %v, want two: the label with ids, and the label it does not have", errs)
	}
}

// TestRenderer renders a drawing with the renderer on PATH, if there is
// one, to check the command line each renderer takes.
func TestRenderer(t *testing.T) {
	r := findRenderer()
	if r == nil {
		t.Skip("no SVG renderer on PATH")
	}
	svg, err := sanitizeSVG([]byte(cleanSVG))
	if err != nil {
		t.Fatal(err)
	}
	png, err := r(context.Background(), svg, 280)
	if err != nil {
		if _, lookErr := exec.LookPath("resvg"); lookErr != nil {
			t.Fatalf("render with rsvg-convert: %v", err)
		}
		t.Fatalf("render with resvg: %v", err)
	}
	if !bytes.HasPrefix(png, []byte("\x89PNG")) {
		t.Fatalf("the render is not a PNG")
	}
}

// TestInlineSVG checks a drawing made fit for a page's HTML: its ids and
// the references to them prefixed, its sans-serif text in the page's font,
// and a label on its root.
func TestInlineSVG(t *testing.T) {
	src := strings.Replace(cleanSVG, `marker-end="url(#arrow)"`, `marker-end="url( '#arrow' )" fill="url(#arrow)"`, 1)
	got, err := InlineSVG([]byte(src), "svg2-", `Two "nodes" & a link`)
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	for _, want := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300" width="560" height="300" role="img" aria-label="Two &#34;nodes&#34; &amp; a link">`,
		`<marker id="svg2-arrow"`, `<path id="svg2-curve"`,
		`marker-end="url(#svg2-arrow)" fill="url(#svg2-arrow)"`,
		`<textPath href="#svg2-curve">`,
		`font-family="` + xmlText(fontSerif) + `"`, `font-family="` + xmlText(fontMono) + `"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the inline drawing lacks %s:\n%s", want, s)
		}
	}
	if strings.Contains(s, xmlText(fontSans)) || strings.Count(s, "font-family") != 2 {
		t.Errorf("the sans-serif stack is left in:\n%s", s)
	}
	if strings.Contains(s, `"#arrow"`) || strings.Contains(s, "(#arrow") || strings.Contains(s, `"arrow"`) {
		t.Errorf("a name is left without its prefix:\n%s", s)
	}
	for _, bad := range []string{hostileSVGForInline, `<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>`} {
		if _, err := InlineSVG([]byte(bad), "svg1-", "x"); err == nil {
			t.Errorf("InlineSVG(%q) took a drawing it must refuse", bad)
		}
	}
	if _, err := InlineSVG([]byte(cleanSVG), "1-", "x"); err == nil {
		t.Error("InlineSVG took a prefix that cannot begin an id")
	}
}

// TestInlineSVGScene checks that a scene keeps its background and its mark
// on a page, and that only the mark on the root makes a scene.
func TestInlineSVGScene(t *testing.T) {
	const body = `<rect width="560" height="300" fill="white"/><g data-scene="true"><circle r="5"/></g></svg>`
	for _, tt := range []struct {
		root  string
		scene bool
	}{
		{`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300" data-scene="true">`, true},
		{`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300" data-scene="yes">`, false},
		{`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300">`, false},
	} {
		got, err := InlineSVG([]byte(tt.root+body), "svg1-", `a > data-scene="true" b`)
		if err != nil {
			t.Fatal(err)
		}
		if IsScene(got) != tt.scene || strings.Contains(string(got), `fill="white"`) != tt.scene {
			t.Errorf("%s: a scene with its background, want %v:\n%s", tt.root, tt.scene, got)
		}
		if strings.Contains(string(got), "<g data-scene") {
			t.Errorf("the mark is kept below the root:\n%s", got)
		}
	}
}

const hostileSVGForInline = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="5" height="5" onclick="alert(1)"/></svg>`

// xmlText is s as a drawing's attribute writes it.
func xmlText(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}
