// Copyright 2025 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func newPipeline(t *testing.T, g *scriptedGateway) (*Service, *fakeGitHub) {
	t.Helper()

	gh := newFakeGitHub(t)
	return &Service{
		log: log.New(io.Discard, "", 0),
		llm: g.client(),
		github: &githubClient{
			token:   "t",
			owner:   "changkun",
			repo:    "blog",
			name:    "test",
			email:   "test@changkun.de",
			baseURL: gh.srv.URL,
		},
	}, gh
}

const zhIdea = "最近整理自己的经历，推断出下面几条适用于目前阶段的公理。"

// TestProcessIdeaWithholdsOnGatewayOutage reproduces the 2026-09-01 incident:
// every model call failed, each fallback kept the source text, and a post
// titled "Untitled" with Chinese in its English block was published.
func TestProcessIdeaWithholdsOnGatewayOutage(t *testing.T) {
	g := newScriptedGateway(t) // no replies: every call answers 500
	svc, gh := newPipeline(t, g)

	svc.processIdea(idea{Content: zhIdea}, nil)

	if got := gh.got(); len(got) != 0 {
		t.Fatalf("committed %d file(s) during an outage, want none: %+v", len(got), got)
	}
}

// TestProcessIdeaWithholdsOnEchoedTranslation covers a model that echoes the
// source as its translation, which isUsableTranslateResult accepts.
func TestProcessIdeaWithholdsOnEchoedTranslation(t *testing.T) {
	echoed, err := json.Marshal(translateResult{
		Lang:              "zh",
		PolishedTitle:     "公理",
		PolishedContent:   zhIdea,
		TranslatedTitle:   "公理",
		TranslatedContent: zhIdea,
	})
	if err != nil {
		t.Fatalf("marshal reply: %v", err)
	}

	g := newScriptedGateway(t, string(echoed))
	svc, gh := newPipeline(t, g)

	svc.processIdea(idea{Title: "公理", Content: zhIdea}, nil)

	if got := gh.got(); len(got) != 0 {
		t.Fatalf("committed %d untranslated file(s), want none: %+v", len(got), got)
	}
}

// TestProcessIdeaWithholdsWithoutTitle checks that the run stops when no title
// can be generated.
func TestProcessIdeaWithholdsWithoutTitle(t *testing.T) {
	g := newScriptedGateway(t) // no replies: the title call fails
	svc, gh := newPipeline(t, g)

	svc.processIdea(idea{Content: zhIdea}, nil)

	if got := g.count(); got != 1 {
		t.Errorf("made %d gateway calls, want 1: the run must stop at the title", got)
	}
	if got := gh.got(); len(got) != 0 {
		t.Fatalf("committed %d file(s) without a title, want none: %+v", len(got), got)
	}
}

// TestProcessIdeaPublishesBilingual runs the combined translation path for a
// Chinese idea and checks the committed post.
func TestProcessIdeaPublishesBilingual(t *testing.T) {
	translated, err := json.Marshal(translateResult{
		Lang:              "zh",
		PolishedTitle:     "三条公理",
		PolishedContent:   zhIdea,
		TranslatedTitle:   "Three Axioms",
		TranslatedContent: "Three axioms drawn from my own experience.",
	})
	if err != nil {
		t.Fatalf("marshal reply: %v", err)
	}

	g := newScriptedGateway(t,
		string(translated), // detect, polish and translate
		"three-axioms",     // slug
		"这是补充说明。{{% /zh %}}<script>", // the deep dive, with a shortcode
		`{"figures":[]}`, // the figures: none helps
		"An English rendering {{< x >}} of the note.", // the deep dive, translated
	)
	svc, gh := newPipeline(t, g)

	svc.processIdea(idea{Title: "三条公理", Content: zhIdea}, nil)

	got := gh.got()
	if len(got) != 1 {
		t.Fatalf("committed %d file(s), want 1: %+v", len(got), got)
	}
	if !strings.HasSuffix(got[0].path, "-three-axioms.md") {
		t.Errorf("path = %q, want the generated slug", got[0].path)
	}
	if got[0].message != "ideas: Three Axioms" {
		t.Errorf("message = %q, want the English title", got[0].message)
	}
	en, zh := splitLanguages(t, got[0].content)
	assertContains(t, "front matter", got[0].content, `title: "Three Axioms"`, `title_zh: "三条公理"`)
	assertContains(t, "the en block", en, "Three axioms drawn", "An English rendering { {< x >}} of the note.")
	assertContains(t, "the zh block", zh, zhIdea, "这是补充说明。{ {% /zh %}}<script>")
}

// TestProcessIdeaFallbackPlacesEnglishSource runs the fallback translation path
// for an English idea and checks that each language lands in its own block.
func TestProcessIdeaFallbackPlacesEnglishSource(t *testing.T) {
	const enIdea = "Three axioms drawn from my own experience."

	g := newScriptedGateway(t,
		"not json", // detect, polish and translate: unusable
		"三条公理",     // title, translated
		"从我自己的经历中总结出的三条公理。", // content, translated
		"three-axioms",   // slug
		"A deep dive.",   // the deep dive
		`{"figures":[]}`, // the figures: none helps
		"这是对补充说明的中文翻译。", // the deep dive, translated
	)
	svc, gh := newPipeline(t, g)

	svc.processIdea(idea{Title: "Three Axioms", Content: enIdea}, nil)

	got := gh.got()
	if len(got) != 1 {
		t.Fatalf("committed %d file(s), want 1: %+v", len(got), got)
	}
	if got[0].message != "ideas: Three Axioms" {
		t.Errorf("message = %q, want the English title", got[0].message)
	}
	en, zh := splitLanguages(t, got[0].content)
	assertContains(t, "front matter", got[0].content, `title: "Three Axioms"`, `title_zh: "三条公理"`)
	assertContains(t, "the en block", en, enIdea, "A deep dive.", "generated by LLMs")
	assertContains(t, "the zh block", zh, "从我自己的经历中总结出的三条公理。", "这是对补充说明的中文翻译。")
}

// splitLanguages returns the en and zh blocks of a post.
func splitLanguages(t *testing.T, md string) (en, zh string) {
	t.Helper()
	_, rest, ok := strings.Cut(md, "{{% en %}}")
	if !ok {
		t.Fatalf("no en block in:\n%s", md)
	}
	en, zh, ok = strings.Cut(rest, "{{% zh %}}")
	if !ok {
		t.Fatalf("no zh block in:\n%s", md)
	}
	return en, zh
}

func assertContains(t *testing.T, where, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("%s is missing %q:\n%s", where, w, s)
		}
	}
}

// TestFetchURLKeepsWholeRunes checks that neither byte limit on a page splits a
// character.
func TestFetchURLKeepsWholeRunes(t *testing.T) {
	const han = "标" // 3 bytes, so a limit not divisible by 3 splits one

	tests := []struct {
		name string
		page string
		want string
	}{
		{
			// 4096 bytes is 1365 characters and one byte of the next.
			name: "cut at maxPageText",
			page: strings.Repeat(han, 2000),
			want: strings.Repeat(han, maxPageText/3),
		},
		{
			// Markup fills the read limit, leaving 4061 bytes of text: 1353
			// characters and two bytes. maxPageText does not cut.
			name: "cut at the read limit",
			page: strings.Repeat("<i></i>", 4101) + strings.Repeat(han, 2000),
			want: strings.Repeat(han, 1353),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, tt.page)
			}))
			defer srv.Close()

			got, err := fetchURL(context.Background(), srv.URL)
			if err != nil {
				t.Fatalf("fetchURL() error: %v", err)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("fetchURL() returned invalid UTF-8, ending %q", got[len(got)-4:])
			}
			if got != tt.want {
				t.Fatalf("fetchURL() = %d bytes, want %d", len(got), len(tt.want))
			}
		})
	}
}

// TestProcessIdeaWithFiles checks that an idea with files goes into a folder
// beside them, and that a file the translation dropped is still shown.
func TestProcessIdeaWithFiles(t *testing.T) {
	const withFig = zhIdea + "\n\n![](fig.png)"
	translated, err := json.Marshal(translateResult{
		Lang:              "zh",
		PolishedTitle:     "三条公理",
		PolishedContent:   withFig,
		TranslatedTitle:   "Three Axioms",
		TranslatedContent: "Three axioms drawn from my own experience.", // the figure is gone
	})
	if err != nil {
		t.Fatalf("marshal reply: %v", err)
	}
	g := newScriptedGateway(t, string(translated), "three-axioms", "这是补充说明。", `{"figures":[]}`, "An English rendering of the note.")
	svc, gh := newPipeline(t, g)
	sha, err := svc.Upload(context.Background(), []byte("PNG"))
	if err != nil {
		t.Fatal(err)
	}

	svc.processIdea(idea{Title: "三条公理", Content: withFig},
		[]Attachment{{Name: "fig.png", SHA: sha}})

	got := gh.got()
	if len(got) != 2 {
		t.Fatalf("committed %d file(s), want 2: %+v", len(got), got)
	}
	if !strings.HasSuffix(got[0].path, "-three-axioms/index.md") || !strings.HasSuffix(got[1].path, "-three-axioms/fig.png") {
		t.Errorf("paths = %q, %q, want a folder with index.md and the file", got[0].path, got[1].path)
	}
	if got[1].content != "PNG" {
		t.Errorf("file = %q, want the upload", got[1].content)
	}
	en, zh := splitLanguages(t, got[0].content)
	assertContains(t, "the en block", en, "Three axioms drawn", "![](fig.png)")
	assertContains(t, "the zh block", zh, "![](fig.png)")
	if strings.Count(zh, "fig.png") != 1 {
		t.Errorf("the zh block shows the figure %d times, want once", strings.Count(zh, "fig.png"))
	}
}

// TestProcessIdeaWithFigure checks that a diagram the figures step makes is
// committed beside the idea in both languages and shown in both deep dives,
// in place of the figure the translation carried.
func TestProcessIdeaWithFigure(t *testing.T) {
	const deepDive = "**背景**\n\n诚实节点必须达成一致。\n\n**开放问题**\n\n分歧能否成为信号？"
	translated, err := json.Marshal(translateResult{
		Lang:              "zh",
		PolishedTitle:     "三条公理",
		PolishedContent:   zhIdea,
		TranslatedTitle:   "Three Axioms",
		TranslatedContent: "Three axioms drawn from my own experience.",
	})
	if err != nil {
		t.Fatalf("marshal reply: %v", err)
	}
	g := newScriptedGateway(t,
		string(translated), // detect, polish and translate
		"three-axioms",     // slug
		deepDive,           // the deep dive
		`{"figures":[{"kind":"diagram","after":"诚实节点必须","caption":"两个节点。","alt":"两个方框。","brief":"两个方框。"}]}`,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300"><text x="40" y="60" font-size="22">诚实节点</text></svg>`,
		`{"1":["Two nodes."],"2":["Two boxes."],"3":["Honest node"]}`, // the figure's texts, translated
		"**Context**\n\nHonest nodes must agree.\n\n![](fig-1.zh.svg)\n\n**Open Questions**\n\nCan disagreement be a signal?",
	)
	svc, gh := newPipeline(t, g)

	svc.processIdea(idea{Title: "三条公理", Content: zhIdea}, nil)

	got := gh.got()
	if len(got) != 3 {
		t.Fatalf("committed %d file(s), want index.md and two drawings: %+v", len(got), got)
	}
	for i, want := range []string{"-three-axioms/index.md", "-three-axioms/fig-1.en.svg", "-three-axioms/fig-1.zh.svg"} {
		if !strings.HasSuffix(got[i].path, want) {
			t.Errorf("path %d = %q, want …%s", i, got[i].path, want)
		}
	}
	if !strings.Contains(got[1].content, ">Honest node</text>") || !strings.Contains(got[2].content, ">诚实节点</text>") {
		t.Errorf("the drawings are not labelled in their languages:\n%s\n%s", got[1].content, got[2].content)
	}
	en, zh := splitLanguages(t, got[0].content)
	assertContains(t, "the zh block", zh, "诚实节点必须达成一致。\n\n![两个方框。](fig-1.zh.svg \"两个节点。\")\n\n**开放问题**")
	assertContains(t, "the en block", en, "Honest nodes must agree.\n\n![Two boxes.](fig-1.en.svg \"Two nodes.\")\n\n**Open Questions**")
	if strings.Contains(en, "zh.svg") {
		t.Errorf("the en block shows the Chinese drawing:\n%s", en)
	}
}

// TestProcessIdeaFigureUnstored checks that an idea whose figures cannot be
// stored publishes without them.
// TestProcessIdeaWithMotion checks that the keyframes of a figure that
// moves are committed beside its drawings, with its step labels in both
// languages.
func TestProcessIdeaWithMotion(t *testing.T) {
	const deepDive = "**背景**\n\n诚实节点必须达成一致。\n\n**开放问题**\n\n分歧能否成为信号？"
	translated, err := json.Marshal(translateResult{
		Lang:              "zh",
		PolishedTitle:     "三条公理",
		PolishedContent:   zhIdea,
		TranslatedTitle:   "Three Axioms",
		TranslatedContent: "Three axioms drawn from my own experience.",
	})
	if err != nil {
		t.Fatalf("marshal reply: %v", err)
	}
	g := newScriptedGateway(t,
		string(translated), // detect, polish and translate
		"three-axioms",     // slug
		deepDive,           // the deep dive
		`{"figures":[{"kind":"motion","after":"诚实节点必须","caption":"节点移动。","alt":"一个节点。","brief":"一个节点。","motion":"它向右移动。"}]}`,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300"><circle id="dot" cx="40" cy="100" r="10"/><text x="40" y="60" font-size="22">诚实节点</text></svg>`,
		"OK", // the drawing's review
		`{"control":"play","frames":[{"label":"开始","set":{}},{"label":"移动","set":{"dot":{"cx":"300"}}}]}`,
		"OK", // the keyframes' review
		`{"1":["A node moves."],"2":["A node."],"3":["Honest node"],"4":["Start"],"5":["Moved"]}`, // the figure's texts, translated
		"OK", // the proofreading of the English drawing
		"**Context**\n\nHonest nodes must agree.\n\n![](fig-1.zh.svg)\n\n**Open Questions**\n\nCan disagreement be a signal?",
	)
	svc, gh := newPipeline(t, g)
	svc.render = fakeRender

	svc.processIdea(idea{Title: "三条公理", Content: zhIdea}, nil)

	got := gh.got()
	var paths []string
	for _, f := range got {
		paths = append(paths, f.path[strings.LastIndex(f.path, "/")+1:])
	}
	if strings.Join(paths, " ") != "index.md fig-1.en.svg fig-1.zh.svg fig-1.motion.json" {
		t.Fatalf("committed %v, want index.md, two drawings and the keyframes", paths)
	}
	var m motion
	if err := json.Unmarshal([]byte(got[3].content), &m); err != nil {
		t.Fatal(err)
	}
	if l := m.Frames[1].Label; l == nil || l.Zh != "移动" || l.En != "Moved" {
		t.Errorf("the second step's label is %+v, want 移动 and Moved", l)
	}
	if m.Frames[1].Set["dot"]["cx"] != "300" {
		t.Errorf("the keyframes lost their values: %s", got[3].content)
	}
}

func TestProcessIdeaFigureUnstored(t *testing.T) {
	translated, err := json.Marshal(translateResult{
		Lang: "zh", PolishedTitle: "三条公理", PolishedContent: zhIdea,
		TranslatedTitle: "Three Axioms", TranslatedContent: "Three axioms.",
	})
	if err != nil {
		t.Fatal(err)
	}
	g := newScriptedGateway(t,
		string(translated), "three-axioms", "这是补充说明。",
		`{"figures":[{"kind":"diagram","after":"这是","caption":"节点。","brief":"方框。"}]}`,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300"><text x="40" y="60">节点</text></svg>`,
		`{"1":["Nodes."],"2":["Nodes."],"3":["Node"]}`,
		"An English rendering of the note.",
	)
	svc, gh := newPipeline(t, g)
	gh.failBlobs = true

	svc.processIdea(idea{Title: "三条公理", Content: zhIdea}, nil)

	got := gh.got()
	if len(got) != 1 || strings.Contains(got[0].content, "fig-") {
		t.Fatalf("committed %+v, want the idea alone without figures", got)
	}
}
