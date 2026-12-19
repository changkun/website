// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"bytes"
	"context"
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
	want := []string{"Honest node", "Byzantine", "node & liar", "along the curve", "f < n/3"}
	if strings.Join(labels, "|") != strings.Join(want, "|") {
		t.Fatalf("svgLabels() = %q, want %q", labels, want)
	}
	zh, err := translateSVG(svg, map[string]string{"Honest node": "诚实节点", "node & liar": "节点与<说谎者>"})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{">诚实节点</text>", ">节点与&lt;说谎者&gt;</tspan>", ">Byzantine</tspan>"} {
		if !strings.Contains(string(zh), w) {
			t.Errorf("the translated drawing is missing %q:\n%s", w, zh)
		}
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
