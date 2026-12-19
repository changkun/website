// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package blog

import (
	"strings"
	"testing"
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

// TestMotionFigures checks that a figure whose drawing has keyframes
// beside it is marked with their address, in either language, and that
// other figures, and images that are not figures, are not.
func TestMotionFigures(t *testing.T) {
	body := "{{% en %}}\nAn idea.\n\n{{% augmented %}}\n" +
		"![a walker](fig-1.en.svg \"A walker crosses.\")\n\n" +
		"![still](fig-2.en.svg \"Two nodes.\")\n\n" +
		"An inline ![walker](fig-1.en.svg) image.\n" +
		"{{% /augmented %}}\n{{% /en %}}\n\n" +
		"{{% zh %}}\n一个想法。\n\n{{% augmented %}}\n" +
		"![行者](fig-1.zh.svg \"行者走过。\")\n" +
		"{{% /augmented %}}\n{{% /zh %}}\n"
	links := map[string]string{}
	for _, f := range []string{"fig-1.en.svg", "fig-1.zh.svg", "fig-1.motion.json", "fig-2.en.svg", "fig-3.motion.json"} {
		links[f] = "/ideas/walk/" + f
	}
	p := &Page{Section: "ideas", links: links}
	if err := render(p, []byte(body)); err != nil {
		t.Fatal(err)
	}
	c := string(p.Content)
	for _, want := range []string{
		`<figure data-motion="/blog/ideas/walk/fig-1.motion.json"><a class="figure-zoom" href="/blog/ideas/walk/fig-1.en.svg"><img src="/blog/ideas/walk/fig-1.en.svg" alt="a walker"`,
		`<figure data-motion="/blog/ideas/walk/fig-1.motion.json"><a class="figure-zoom" href="/blog/ideas/walk/fig-1.zh.svg">`,
		`<figure><a class="figure-zoom" href="/blog/ideas/walk/fig-2.en.svg">`,
	} {
		if !strings.Contains(c, want) {
			t.Errorf("the page lacks %q:\n%s", want, c)
		}
	}
	if n := strings.Count(c, "data-motion"); n != 2 {
		t.Errorf("%d figures marked, want 2:\n%s", n, c)
	}
	if !p.HasMotion {
		t.Error("HasMotion = false")
	}

	still := &Page{Section: "ideas", links: map[string]string{"fig-2.en.svg": "/ideas/walk/fig-2.en.svg", "fig-3.motion.json": "/ideas/walk/fig-3.motion.json"}}
	if err := render(still, []byte(body)); err != nil {
		t.Fatal(err)
	}
	if still.HasMotion || strings.Contains(string(still.Content), "data-motion") {
		t.Error("a page without keyframes for its drawings was marked")
	}
}
