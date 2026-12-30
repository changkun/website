// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package blog

import (
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

// TestDeepDiveHTML checks that HTML in the deep dive of an idea, which a
// model writes, is shown as text, and links that could run script point
// nowhere, while the owner's HTML around it is kept.
func TestDeepDiveHTML(t *testing.T) {
	body := "{{% en %}}\nAn <span class=\"note\">idea</span>.\n\n" +
		"{{% augmented %}}\n*Generated.*\n\n" +
		"## Context {style=\"position:fixed;inset:0\" onclick=\"x()\"}\n\n" +
		"<script>alert(1)</script>\n\n" +
		"A picture <img src=x onerror=alert(1)> inline.\n\n" +
		"<iframe src=\"https://evil.example/\"></iframe>\n\n" +
		"> <div onmouseover=\"alert(2)\">quoted</div>\n\n" +
		"[a link](javascript:alert(3)) and <javascript:alert(4)> and [fine](https://example.com/)\n\n" +
		"![pic](data:image/svg+xml;base64,AAAA \"A figure.\")\n\n" +
		"`<b>code</b>` stays code.\n" +
		"{{% /augmented %}}\n{{% /en %}}\n\n" +
		"{{% zh %}}\n一个<b>想法</b>。\n\n" +
		"{{% augmented %}}\n*生成。*\n\n" +
		"<script>\nalert(5)\n\n" + // left open
		"<!-- never closed\n" +
		"{{% /augmented %}}\n{{% /zh %}}\n\n" +
		"After the idea, <em>the owner</em> HTML again.\n"
	p := &Page{Section: "ideas", links: map[string]string{}}
	if err := render(p, []byte(body)); err != nil {
		t.Fatal(err)
	}
	c := string(p.Content)
	for _, want := range []string{
		`An <span class="note">idea</span>.`,
		`<h2 id="context">Context</h2>`,
		`<p>&lt;script&gt;alert(1)&lt;/script&gt;`,
		`A picture &lt;img src=x onerror=alert(1)&gt; inline.`,
		`<p>&lt;iframe src=&quot;https://evil.example/&quot;&gt;&lt;/iframe&gt;`,
		`&lt;div onmouseover=&quot;alert(2)&quot;&gt;quoted&lt;/div&gt;`,
		`<a href="">a link</a>`,
		`<a href="">javascript:alert(4)</a>`,
		`<a href="https://example.com/">fine</a>`,
		`<a class="figure-zoom" href=""><img src="" alt="pic"`,
		`<code>&lt;b&gt;code&lt;/b&gt;</code>`,
		`一个<b>想法</b>。`,
		"&lt;script&gt;\nalert(5)",
		"&lt;!-- never closed",
		`<div class="lang-zh">`,
		`After the idea, <em>the owner</em> HTML again.`,
	} {
		if !strings.Contains(c, want) {
			t.Errorf("the page lacks %q:\n%s", want, c)
		}
	}
	for _, bad := range []string{"<script", "<img src=x", "<iframe", "onmouseover=\"", "javascript:alert(3)\"", "style=", "<div onmouseover", "<!-- never"} {
		if strings.Contains(c, bad) {
			t.Errorf("the page has %q:\n%s", bad, c)
		}
	}
	// The deep dives' divs close where they should: the left-open script
	// takes in nothing after its own deep dive.
	if strings.Count(c, "</div>") != 4 {
		t.Errorf("the page has %d </div>, want 4:\n%s", strings.Count(c, "</div>"), c)
	}
}

// TestOwnerHTML checks that a post keeps its HTML and its links as they
// are written.
func TestOwnerHTML(t *testing.T) {
	body := "Before <!--more--> after.\n\n<details><summary>More</summary>\n\nHidden.\n</details>\n\n" +
		"<script>var x = 1;</script>\n\n[run](javascript:void(0))\n\n## Head {.wide}\n"
	p := &Page{Section: "posts", links: map[string]string{}}
	if err := render(p, []byte(body)); err != nil {
		t.Fatal(err)
	}
	c := string(p.Content)
	for _, want := range []string{"<details><summary>More</summary>", "<script>var x = 1;</script>", `href="javascript:void(0)"`, `<h2 class="wide" id="head">`} {
		if !strings.Contains(c, want) {
			t.Errorf("the post lacks %q:\n%s", want, c)
		}
	}
}

// TestInlineFigures checks that the page itself, though not its lists
// and feeds, writes in the drawings of its bundle's figures, each with ids
// of its own, cleaned by the whitelist, and marks those that move.
func TestInlineFigures(t *testing.T) {
	body := "{{% en %}}\nAn idea.\n\n{{% augmented %}}\n" +
		"![a walker](fig-1.en.svg \"A walker crosses.\")\n\n" +
		"![still](fig-2.en.svg \"Two nodes.\")\n\n" +
		"![bad](fig-3.en.svg \"A drawing the whitelist refuses.\")\n\n" +
		"![other](diagram.svg \"Not a figure of the pipeline.\")\n\n" +
		"An inline ![walker](fig-1.en.svg) image.\n" +
		"{{% /augmented %}}\n{{% /en %}}\n\n" +
		"{{% zh %}}\n一个想法。\n\n{{% augmented %}}\n" +
		"![行者](fig-1.zh.svg \"行者走过。\")\n" +
		"{{% /augmented %}}\n{{% /zh %}}\n"
	drawing := func(label string) string {
		return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300" font-family="Inter"><defs><marker id="arrow"><path d="M0 0 L10 5 L0 10 z"/></marker></defs>` +
			`<path d="M20 20 H200" marker-end="url(#arrow)"/><text x="10" y="40">` + label + `</text></svg>`
	}
	root := fstest.MapFS{}
	files := map[string]string{
		"fig-1.en.svg": drawing("Walker"), "fig-1.zh.svg": drawing("行者标签"), "fig-2.en.svg": drawing("Node"),
		"fig-4.en.svg":      strings.Replace(drawing("Belt"), "<svg", `<svg data-scene="true"`, 1),
		"fig-3.en.svg":      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300"><rect width="5" height="5" onclick="alert(1)"/></svg>`,
		"diagram.svg":       drawing("Other"),
		"fig-1.motion.json": `{"control":"play","frames":[{"set":{}},{"set":{}}]}`,
	}
	page := func(names ...string) *Page {
		p := &Page{Section: "ideas", root: root, Files: map[string]string{}, links: map[string]string{}}
		for _, name := range names {
			root["ideas/walk/"+name] = &fstest.MapFile{Data: []byte(files[name])}
			p.Files[name] = "ideas/walk/" + name
			p.links[name] = "/ideas/walk/" + name
		}
		return p
	}
	p := page("fig-1.en.svg", "fig-1.zh.svg", "fig-1.motion.json", "fig-2.en.svg", "fig-3.en.svg", "diagram.svg")
	if err := render(p, []byte(body)); err != nil {
		t.Fatal(err)
	}
	c, a := string(p.Content), string(p.Article)
	if strings.Contains(c, "<svg") || strings.Contains(c, "data-motion") || strings.Count(c, "<img") != 6 {
		t.Errorf("the content for lists and feeds does not keep the images:\n%s", c)
	}
	for _, want := range []string{
		`<figure data-motion="/blog/ideas/walk/fig-1.motion.json" data-prefix="svg1-"><a class="figure-zoom" href="/blog/ideas/walk/fig-1.en.svg"><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300" width="560" height="300" role="img" aria-label="a walker"><defs><marker id="svg1-arrow">`,
		`marker-end="url(#svg1-arrow)"`,
		`<figure><a class="figure-zoom" href="/blog/ideas/walk/fig-2.en.svg"><svg `,
		`<figure><a class="figure-zoom" href="/blog/ideas/walk/fig-3.en.svg"><img src="/blog/ideas/walk/fig-3.en.svg" alt="bad"`,
		`<figure><a class="figure-zoom" href="/blog/ideas/walk/diagram.svg"><img `,
		`An inline <img src="/blog/ideas/walk/fig-1.en.svg"`,
		`data-prefix="svg5-"><a class="figure-zoom" href="/blog/ideas/walk/fig-1.zh.svg"><svg `,
		`</svg></a><figcaption>A walker crosses.</figcaption></figure>`,
	} {
		if !strings.Contains(a, want) {
			t.Errorf("the page lacks %q:\n%s", want, a)
		}
	}
	ids := regexp.MustCompile(`id="(svg\d+-arrow)"`).FindAllStringSubmatch(a, -1)
	seen := map[string]bool{}
	for _, m := range ids {
		seen[m[1]] = true
	}
	if len(ids) != 3 || len(seen) != 3 {
		t.Errorf("the three drawings do not have ids of their own: %v", ids)
	}
	if strings.Contains(a, "onclick") || strings.Contains(a, "font-family") || strings.Contains(a, `"#arrow"`) || strings.Contains(a, "(#arrow)") {
		t.Errorf("a drawing was written in uncleaned:\n%s", a)
	}
	if strings.Count(a, "data-motion") != 2 || !p.HasMotion {
		t.Errorf("HasMotion = %v; the drawings that move are not both marked:\n%s", p.HasMotion, a)
	}
	if strings.Contains(p.Plain, "Walker") || strings.Contains(p.Plain, "行者标签") {
		t.Errorf("the plain text holds a drawing's labels: %s", p.Plain)
	}

	scene := page("fig-4.en.svg", "fig-2.en.svg")
	if err := render(scene, []byte("![a belt](fig-4.en.svg \"A belt.\")\n\n![still](fig-2.en.svg \"Two nodes.\")\n")); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{
		string(scene.Content): `<figure class="scene"><a class="figure-zoom" href="/blog/ideas/walk/fig-4.en.svg"><img `,
		string(scene.Article): `<figure class="scene"><a class="figure-zoom" href="/blog/ideas/walk/fig-4.en.svg"><svg `,
	} {
		if !strings.Contains(text, want) || strings.Count(text, `class="scene"`) != 1 {
			t.Errorf("the scene, and only it, is not marked with %q:\n%s", want, text)
		}
	}

	still := page("fig-2.en.svg", "fig-3.motion.json")
	if err := render(still, []byte(body)); err != nil {
		t.Fatal(err)
	}
	if still.HasMotion || strings.Contains(string(still.Article), "data-motion") || !strings.Contains(string(still.Article), "<svg") {
		t.Errorf("a page without keyframes for its drawings was marked, or lost its drawing:\n%s", still.Article)
	}
	// A page whose files are not on disk, as the editor's preview, keeps
	// its images.
	preview := &Page{Section: "ideas", links: map[string]string{"fig-1.en.svg": "/new/files/abc/fig-1.en.svg", "fig-1.motion.json": "/new/files/def/fig-1.motion.json"}}
	if err := render(preview, []byte(body)); err != nil {
		t.Fatal(err)
	}
	if preview.Article != preview.Content || preview.HasMotion || strings.Contains(string(preview.Article), "<svg") {
		t.Errorf("a page without its files wrote in a drawing:\n%s", preview.Article)
	}
}
