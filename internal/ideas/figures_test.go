// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"latere.ai/x/pkg/luxsdk"
)

// routedGateway is a fake Lux gateway for the figures step, whose calls
// run side by side: it answers each call by the task its system prompt
// names, not by its position.
type routedGateway struct {
	srv *httptest.Server

	mu   sync.Mutex
	reqs map[string][]map[string]any
}

// Tasks of the figures step, by how their system prompts start.
var figureTasks = map[string]string{
	"plan":          "You plan the figures",
	"draw":          "You draw one figure",
	"review":        "You check a figure",
	"labels":        "You translate the texts of the figures",
	"proofread":     "You proofread the labels of a figure",
	"motion":        "You write the keyframes of a figure",
	"motion review": "You check the keyframes of a figure",
}

// newRoutedGateway answers each call with what reply returns for its task
// and request. A reply's loss, if any, goes into the header that reports
// what the gateway could not carry.
func newRoutedGateway(t *testing.T, reply func(task string, req map[string]any) (text, loss string)) *routedGateway {
	t.Helper()
	g := &routedGateway{reqs: map[string][]map[string]any{}}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		task := "other"
		for k, start := range figureTasks {
			if strings.HasPrefix(systemText(req), start) {
				task = k
			}
		}
		g.mu.Lock()
		g.reqs[task] = append(g.reqs[task], req)
		g.mu.Unlock()
		text, loss := reply(task, req)
		if text == "" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"no reply"}}`))
			return
		}
		if loss != "" {
			w.Header().Set("X-Lux-Compat-Loss", loss)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":  "m",
			"blocks": []map[string]any{{"type": "text", "text": text}},
		})
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *routedGateway) calls(task string) []map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.reqs[task]
}

// systemText is the system prompt of a request.
func systemText(req map[string]any) string {
	system, _ := req["system"].([]any)
	if len(system) == 0 {
		return ""
	}
	b, _ := system[0].(map[string]any)
	s, _ := b["text"].(string)
	return s
}

// userText is the text of a request's first message.
func userText(req map[string]any) string {
	msgs, _ := req["messages"].([]any)
	m, _ := msgs[0].(map[string]any)
	blocks, _ := m["blocks"].([]any)
	var b strings.Builder
	for _, x := range blocks {
		blk, _ := x.(map[string]any)
		s, _ := blk["text"].(string)
		b.WriteString(s)
	}
	return b.String()
}

func newFigureService(t *testing.T, lux string) *Service {
	t.Helper()
	return &Service{
		log: log.New(io.Discard, "", 0),
		llm: &llmClient{
			lux:        luxsdk.New(lux, luxsdk.WithAPIKey("lux_test")),
			model:      "test/model",
			titleModel: "test/title-model",
			log:        log.New(io.Discard, "", 0),
		},
	}
}

// fakeRender stands in for resvg.
func fakeRender(ctx context.Context, svg []byte, width int) ([]byte, error) {
	return []byte("\x89PNG render"), nil
}

const (
	deepDiveEn = "**Context**\n\nByzantine fault tolerance asks how honest nodes agree.\n\n" +
		"**Key Insights**\n\nAgreement dropped from 46.6% at N=4 to 33.3% at N=16, as [Berdoz et al.](https://arxiv.org/abs/2603.01213) report.\n\n" +
		"**Open Questions**\n\nCan disagreement be a signal?"
	draftSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300">` +
		`<text x="40" y="60" font-size="22">Honest node</text><text x="300" y="60" font-size="22">Liar</text></svg>`
	fixedSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 320">` +
		`<text x="40" y="60" font-size="22">Honest node</text><text x="320" y="60" font-size="22">Liar</text></svg>`
)

func planReply(t *testing.T, specs ...figureSpec) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"figures": specs})
	if err != nil {
		t.Fatal(err)
	}
	return "Here is the plan:\n```json\n" + string(b) + "\n```"
}

// labelsRequestOf decodes the user message of a labels request.
func labelsRequestOf(t *testing.T, req map[string]any) labelsRequest {
	t.Helper()
	var r labelsRequest
	if err := json.Unmarshal([]byte(userText(req)), &r); err != nil {
		t.Fatalf("the labels request is not a JSON object of texts: %v", err)
	}
	return r
}

// labelsReply translates each text of a labels request by a table, run
// by run, or marks each run as translated.
func labelsReply(t *testing.T, req map[string]any, table map[string]string) string {
	t.Helper()
	out := map[string][]string{}
	for k, text := range labelsRequestOf(t, req).Texts {
		for _, s := range text.Runs {
			if zh, ok := table[s]; ok {
				out[k] = append(out[k], zh)
			} else {
				out[k] = append(out[k], "译"+s)
			}
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// TestFiguresMakesAndTranslates runs the figures step on a plan of four
// figures: the fourth goes over the limit, a chart of measured numbers is
// drawn and corrected by its review, a drawing with a script is refused,
// and a photo is made.
func TestFiguresMakesAndTranslates(t *testing.T) {
	chart := figureSpec{Kind: "diagram", After: "Agreement dropped from 46.6%", Caption: `Agreement falls as groups grow. Source: "Berdoz et al."`,
		Alt: "Two bars.", Brief: "Two bars.", Source: "https://arxiv.org/abs/2603.01213",
		Data: []datum{{Label: "N=4", Value: "46.6%"}, {Label: "N=16", Value: "33.3"}}}
	bad := figureSpec{Kind: "diagram", After: "Byzantine fault tolerance asks", Caption: "Bad.", Brief: "Bad."}
	photo := figureSpec{Kind: "Photo", After: "Can disagreement", Caption: "A general's tent.", Alt: "A tent.", Brief: "A tent at dusk."}
	extra := figureSpec{Kind: "diagram", After: "Context", Caption: "One too many.", Brief: "x"}

	g := newRoutedGateway(t, func(task string, req map[string]any) (string, string) {
		switch task {
		case "plan":
			return planReply(t, chart, bad, photo, extra), ""
		case "draw":
			if strings.Contains(userText(req), "Bad.") {
				return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300"><script>alert(1)</script></svg>`, ""
			}
			return "```svg\n" + draftSVG + "\n```", ""
		case "review":
			return "The label is too close; here is the fix:\n" + fixedSVG, ""
		case "labels":
			return labelsReply(t, req, map[string]string{"Honest node": "诚实节点"}), ""
		}
		return "", ""
	})
	var photoPrompt string
	photos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		photoPrompt, _ = req["prompt"].(string)
		if req["model"] != photoModel || req["output_format"] != "webp" || r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("photo request = %v", req)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"b64_json": base64.StdEncoding.EncodeToString([]byte("RIFF0000WEBPVP8 data"))}}})
	}))
	defer photos.Close()

	svc := newFigureService(t, g.srv.URL)
	svc.photos = &photoClient{key: "sk-test", baseURL: photos.URL}
	svc.render = fakeRender
	figs := svc.figures(context.Background(), "en", "Byzantine agents", "An idea.", deepDiveEn, []string{"fig-2.webp"})

	if len(figs) != 2 {
		t.Fatalf("made %d figures, want the chart and the photo", len(figs))
	}
	c, p := figs[0], figs[1]
	if c.n != 1 || p.n != 3 {
		t.Errorf("numbers = %d, %d, want 1 and 3: the refused drawing keeps 2, and fig-2.webp is taken", c.n, p.n)
	}
	if got := string(c.files["fig-1.en.svg"]); !strings.Contains(got, `viewBox="0 0 560 320"`) {
		t.Errorf("fig-1.en.svg is not the corrected drawing:\n%s", got)
	}
	if got := string(c.files["fig-1.zh.svg"]); !strings.Contains(got, ">诚实节点</text>") || !strings.Contains(got, ">译Liar</text>") {
		t.Errorf("fig-1.zh.svg is not translated:\n%s", got)
	}
	if string(c.draft) == string(c.files["fig-1.en.svg"]) {
		t.Error("the draft is the corrected drawing")
	}
	if want := "![Two bars.](fig-1.en.svg \"Agreement falls as groups grow. Source: 'Berdoz et al.'\")"; c.markdown("en") != want {
		t.Errorf("markdown = %s, want %s", c.markdown("en"), want)
	}
	if !strings.HasPrefix(c.caption.zh, "译Agreement") {
		t.Errorf("the zh caption = %q", c.caption.zh)
	}
	if string(p.files["fig-3.webp"]) != "RIFF0000WEBPVP8 data" || len(p.files) != 1 {
		t.Errorf("the photo's files = %v", p.files)
	}
	if p.caption.en != "A general's tent. (generated image)" || p.caption.zh != "译A general's tent.（生成图像）" {
		t.Errorf("the photo's caption = %+v", p.caption)
	}
	if !strings.Contains(photoPrompt, "A tent at dusk.") || !strings.Contains(photoPrompt, "No text") {
		t.Errorf("photo prompt = %q", photoPrompt)
	}

	review := g.calls("review")
	if len(review) != 1 {
		t.Fatalf("%d reviews, want 1", len(review))
	}
	msgs := review[0]["messages"].([]any)
	blocks := msgs[0].(map[string]any)["blocks"].([]any)
	img, _ := blocks[1].(map[string]any)["image"].(map[string]any)
	if img["media_type"] != "image/png" || img["data"] != base64.StdEncoding.EncodeToString([]byte("\x89PNG render")) {
		t.Errorf("the review did not carry the render: %v", blocks[1])
	}
	plan := g.calls("plan")[0]
	if plan["model"] != "test/model" || !strings.Contains(userText(plan), deepDiveEn) || !strings.Contains(systemText(plan), `"photo"`) {
		t.Errorf("the plan request lacks the capable model, the deep dive or photos")
	}
	if got := g.calls("labels")[0]["model"]; got != "test/title-model" {
		t.Errorf("labels model = %v", got)
	}
}

// TestFiguresScene checks that a scene is drawn and reviewed by the rules
// of scenes, and that its drawing keeps its background and is marked as a
// scene in both languages, through a correction that lost the mark; and
// that a diagram gets neither the rules nor the mark, though its drawing
// carries it.
func TestFiguresScene(t *testing.T) {
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 320"%s><rect width="560" height="320" fill="#ffffff"/><text x="20" y="40">Parcel</text></svg>`
	g := newRoutedGateway(t, func(task string, req map[string]any) (string, string) {
		switch task {
		case "plan":
			return planReply(t,
				figureSpec{Kind: "scene", After: "Context", Caption: "A sorting belt.", Brief: "A belt."},
				figureSpec{Kind: "diagram", After: "Context", Caption: "Nodes.", Brief: "Two nodes."}), ""
		case "draw":
			return fmt.Sprintf(svg, ` data-scene="true"`), ""
		case "review":
			return fmt.Sprintf(svg, ""), ""
		case "labels":
			return labelsReply(t, req, map[string]string{"Parcel": "包裹"}), ""
		case "proofread":
			return `{"1": ["邮包"]}`, ""
		}
		return "", ""
	})
	svc := newFigureService(t, g.srv.URL)
	svc.render = fakeRender
	figs := svc.figures(context.Background(), "en", "T", "I", deepDiveEn, nil)
	if len(figs) != 2 {
		t.Fatalf("made %d figures, want 2", len(figs))
	}
	for _, f := range figs {
		scene := f.spec.Kind == kindScene
		drawings := map[string][]byte{"the draft": f.draft}
		for name, b := range f.files {
			drawings[name] = b
		}
		if len(drawings) != 3 {
			t.Errorf("the %s has %d drawings, want 3", f.spec.Kind, len(drawings))
		}
		for name, b := range drawings {
			if IsScene(b) != scene || strings.Contains(string(b), "#ffffff") != scene {
				t.Errorf("the %s's %s: marked or with a background, want %v:\n%s", f.spec.Kind, name, scene, b)
			}
		}
		if zh := string(f.files[f.name("zh")]); !strings.Contains(zh, "邮包") {
			t.Errorf("the %s was not translated and proofread:\n%s", f.spec.Kind, zh)
		}
	}
	for _, task := range []string{"draw", "review"} {
		calls := g.calls(task)
		if len(calls) != 2 {
			t.Fatalf("%d calls to %s, want 2", len(calls), task)
		}
		for _, req := range calls {
			scene := strings.Contains(userText(req), "A belt.")
			if got := strings.Contains(systemText(req), "It is a scene"); got != scene {
				t.Errorf("%s: the rules of scenes = %v, want %v", task, got, scene)
			}
			if got := strings.Contains(systemText(req), "no background rectangle"); got == scene {
				t.Errorf("%s: the rules of diagrams = %v, want %v", task, got, !scene)
			}
		}
	}
}

// TestFiguresKeepDraft checks that a figure keeps its first drawing when
// its review cannot help: no renderer, a render that fails, an image the
// gateway could not carry, a model that finds it right, and a correction
// that is refused.
func TestFiguresKeepDraft(t *testing.T) {
	failing := func(ctx context.Context, svg []byte, width int) ([]byte, error) {
		return nil, errors.New("no fonts")
	}
	tests := []struct {
		name   string
		render renderer
		review string
		loss   string
		calls  int
	}{
		{name: "no renderer"},
		{name: "render fails", render: failing},
		{name: "image lost", render: fakeRender, review: fixedSVG, loss: "messages.image", calls: 1},
		{name: "found right", render: fakeRender, review: "OK", calls: 1},
		{name: "correction refused", render: fakeRender, review: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300" onload="x()"></svg>`, calls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newRoutedGateway(t, func(task string, req map[string]any) (string, string) {
				switch task {
				case "plan":
					return planReply(t, figureSpec{Kind: "diagram", After: "Context", Caption: "Nodes.", Brief: "Two nodes."}), ""
				case "draw":
					return draftSVG, ""
				case "review":
					return tt.review, tt.loss
				case "labels":
					return labelsReply(t, req, nil), ""
				}
				return "", ""
			})
			svc := newFigureService(t, g.srv.URL)
			svc.render = tt.render
			figs := svc.figures(context.Background(), "en", "T", "I", deepDiveEn, nil)
			if len(figs) != 1 {
				t.Fatalf("made %d figures, want 1", len(figs))
			}
			if got := string(figs[0].files["fig-1.en.svg"]); !strings.Contains(got, `viewBox="0 0 560 300"`) {
				t.Errorf("the figure is not its first drawing:\n%s", got)
			}
			if got := len(g.calls("review")); got != tt.calls {
				t.Errorf("%d reviews, want %d", got, tt.calls)
			}
		})
	}
}

// TestFiguresNone checks the failures that leave a deep dive without
// figures.
func TestFiguresNone(t *testing.T) {
	spec := figureSpec{Kind: "diagram", After: "Context", Caption: "Nodes.", Brief: "Two nodes."}
	tests := []struct {
		name   string
		plan   string
		labels func(t *testing.T, req map[string]any) string
	}{
		{name: "the plan fails"},
		{name: "the plan is not JSON", plan: "I would draw two nodes."},
		{name: "no figure helps", plan: `{"figures":[]}`},
		{name: "the labels fail", plan: planReply(t, spec), labels: func(*testing.T, map[string]any) string { return "" }},
		{name: "the labels come back short", plan: planReply(t, spec), labels: func(*testing.T, map[string]any) string { return `["节点"]` }},
		{name: "the labels come back untranslated", plan: planReply(t, spec), labels: func(t *testing.T, req map[string]any) string { return userText(req) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newRoutedGateway(t, func(task string, req map[string]any) (string, string) {
				switch task {
				case "plan":
					return tt.plan, ""
				case "draw":
					return draftSVG, ""
				case "labels":
					return tt.labels(t, req), ""
				}
				return "", ""
			})
			svc := newFigureService(t, g.srv.URL)
			if figs := svc.figures(context.Background(), "en", "T", "I", deepDiveEn, nil); len(figs) != 0 {
				t.Fatalf("made %d figures, want none", len(figs))
			}
		})
	}
}

func TestCheckPlan(t *testing.T) {
	const known = "Agreement fell from 46.6% to 33.3%, see https://arxiv.org/abs/2603.01213 and Lamport 1982."
	diagram := func(f func(*figureSpec)) figureSpec {
		s := figureSpec{Kind: "diagram", Caption: "C", Brief: "B"}
		f(&s)
		return s
	}
	tests := []struct {
		name   string
		spec   figureSpec
		photos bool
		keep   bool
	}{
		{name: "a concept", spec: diagram(func(*figureSpec) {}), keep: true},
		{name: "a chart of known numbers", keep: true, spec: diagram(func(s *figureSpec) {
			s.Source = "https://arxiv.org/abs/2603.01213."
			s.Data = []datum{{Value: "46.6%"}, {Value: "33.3"}}
		})},
		{name: "a source named in words", keep: true, spec: diagram(func(s *figureSpec) { s.Source = "lamport 1982" })},
		{name: "an invented number", spec: diagram(func(s *figureSpec) {
			s.Source = "https://arxiv.org/abs/2603.01213"
			s.Data = []datum{{Value: "46.6%"}, {Value: "40"}}
		})},
		{name: "data without a source", spec: diagram(func(s *figureSpec) { s.Data = []datum{{Value: "46.6"}} })},
		{name: "an invented source", spec: diagram(func(s *figureSpec) { s.Source = "https://example.com/study" })},
		{name: "a value that is no number", spec: diagram(func(s *figureSpec) {
			s.Source = "https://arxiv.org/abs/2603.01213"
			s.Data = []datum{{Value: "high"}}
		})},
		{name: "no caption", spec: diagram(func(s *figureSpec) { s.Caption = " " })},
		{name: "no brief", spec: diagram(func(s *figureSpec) { s.Brief = "" })},
		{name: "an unknown kind", spec: diagram(func(s *figureSpec) { s.Kind = "video" })},
		{name: "a scene", keep: true, spec: diagram(func(s *figureSpec) { s.Kind = "Scene" })},
		{name: "a scene with an invented number", spec: diagram(func(s *figureSpec) {
			s.Kind = "scene"
			s.Source = "https://arxiv.org/abs/2603.01213"
			s.Data = []datum{{Value: "40"}}
		})},
		{name: "a figure that moves", keep: true, spec: diagram(func(s *figureSpec) { s.Kind = "Motion"; s.Motion = "It plays." })},
		{name: "a figure that moves, without its motion", spec: diagram(func(s *figureSpec) { s.Kind = "motion"; s.Motion = " " })},
		{name: "a photo without a key", spec: diagram(func(s *figureSpec) { s.Kind = "photo" })},
		{name: "a photo", photos: true, keep: true, spec: diagram(func(s *figureSpec) { s.Kind = "photo" })},
		{name: "a photo with data", photos: true, spec: diagram(func(s *figureSpec) {
			s.Kind = "photo"
			s.Source = "lamport 1982"
			s.Data = []datum{{Value: "1982"}}
		})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &Service{log: log.New(io.Discard, "", 0)}
			if tt.photos {
				svc.photos = &photoClient{}
			}
			if got := len(svc.checkPlan([]figureSpec{tt.spec}, known)); got != map[bool]int{true: 1}[tt.keep] {
				t.Fatalf("kept %d figures, want keep=%v", got, tt.keep)
			}
		})
	}

	svc := &Service{log: log.New(io.Discard, "", 0)}
	five := make([]figureSpec, 5)
	for i := range five {
		five[i] = figureSpec{Kind: "diagram", Caption: "C", Brief: "B"}
	}
	if got := len(svc.checkPlan(five, known)); got != maxFigures {
		t.Errorf("kept %d of five figures, want %d", got, maxFigures)
	}
}

func TestNumTextTakesNumbers(t *testing.T) {
	var d []datum
	if err := json.Unmarshal([]byte(`[{"label":"a","value":46.6},{"label":"b","value":"33.3%"}]`), &d); err != nil {
		t.Fatal(err)
	}
	if d[0].Value != "46.6" || d[1].Value != "33.3%" {
		t.Fatalf("values = %q, %q", d[0].Value, d[1].Value)
	}
}

func TestFigureText(t *testing.T) {
	got := figureText("A \"quoted\" [caption]\nwith {{% en %}} and \\ <!--more--> marks", 200)
	if want := "A 'quoted' (caption) with % en % and more marks"; got != want {
		t.Fatalf("figureText() = %q, want %q", got, want)
	}
	if got := figureText(strings.Repeat("长", 300), 200); len([]rune(got)) > 201 {
		t.Fatalf("figureText() kept %d runes", len([]rune(got)))
	}
}

func testFigures() []*figure {
	return []*figure{
		{spec: figureSpec{Kind: kindDiagram, After: "Agreement dropped from"}, n: 1,
			caption: bilingual{en: "Agreement falls.", zh: "共识下降。"}, alt: bilingual{en: "Bars.", zh: "柱状图。"}},
		{spec: figureSpec{Kind: kindPhoto, After: "Key Insights"}, n: 2,
			caption: bilingual{en: "A tent.", zh: "帐篷。"}, alt: bilingual{en: "A tent.", zh: "帐篷。"}},
		{spec: figureSpec{Kind: kindDiagram, After: "Nowhere in the text"}, n: 3,
			caption: bilingual{en: "Loose.", zh: "松散。"}, alt: bilingual{en: "Loose.", zh: "松散。"}},
	}
}

func TestPlaceFigures(t *testing.T) {
	text := "**Context**\n\nFirst paragraph.\n\n```\ncode\n\nmore code\n```\n\n**Key Insights**\n\n- Agreement dropped from 46.6% at N=4, as [Berdoz](https://x) report.\n\n**Open Questions**\n\nWhy?"
	got, pos := placeFigures(text, testFigures(), "en")
	want := "**Context**\n\nFirst paragraph.\n\n```\ncode\n\nmore code\n```\n\n**Key Insights**\n\n" +
		"![A tent.](fig-2.webp \"A tent.\")\n\n" +
		"- Agreement dropped from 46.6% at N=4, as [Berdoz](https://x) report.\n\n" +
		"![Bars.](fig-1.en.svg \"Agreement falls.\")\n\n" +
		"**Open Questions**\n\nWhy?\n\n" +
		"![Loose.](fig-3.en.svg \"Loose.\")"
	if got != want {
		t.Errorf("placeFigures() =\n%s\nwant\n%s", got, want)
	}
	if want := []int{5, 4, -1}; len(pos) != 3 || pos[0] != want[0] || pos[1] != want[1] || pos[2] != want[2] {
		t.Errorf("positions = %v, want %v", pos, want)
	}
	if got, _ := placeFigures(text+"\n\n\n", nil, "en"); got != text+"\n\n\n" {
		t.Error("placeFigures() changed a text without figures")
	}
}

func TestKeepFigures(t *testing.T) {
	figs := testFigures()
	source, _ := placeFigures("Agreement dropped from 46.6%.\n\nKey Insights here.", figs, "en")
	bare := bareFigures(source, figs, "en")
	if strings.Contains(bare, "Agreement falls.") || !strings.Contains(bare, "![](fig-1.en.svg)") || !strings.Contains(bare, "![](fig-2.webp)") {
		t.Fatalf("bareFigures() = %s", bare)
	}

	// The translator kept the first, copied it, gave the second a
	// description, dropped the third, and kept a file of the author's.
	translated := "共识从 46.6% 下降。\n\n![](./fig-1.en.svg)\n\n![](fig-1.en.svg)\n\n![一个帐篷](fig-2.webp)\n\n关键洞察。\n\n![](author.png)"
	got := keepFigures(translated, figs, "zh")
	for _, want := range []string{
		"![柱状图。](fig-1.zh.svg \"共识下降。\")",
		"![帐篷。](fig-2.webp \"帐篷。\")",
		"![](author.png)",
	} {
		if strings.Count(got, want) != 1 {
			t.Errorf("keepFigures() has %q %d times, want once:\n%s", want, strings.Count(got, want), got)
		}
	}
	if !strings.HasSuffix(got, "![松散。](fig-3.zh.svg \"松散。\")") {
		t.Errorf("keepFigures() did not put the dropped figure at the end:\n%s", got)
	}
	if strings.Contains(got, ".en.svg") {
		t.Errorf("keepFigures() left an English file in the Chinese text:\n%s", got)
	}
}

func TestShownIn(t *testing.T) {
	atts := []Attachment{{Name: "fig-1.en.svg"}, {Name: "fig-1.zh.svg"}, {Name: "fig-2.webp"}}
	got := shownIn(atts, bilingual{en: "![a](fig-1.en.svg \"c\")\n\n![b](fig-2.webp \"d\")"})
	if len(got) != 2 || got[0].Name != "fig-1.en.svg" || got[1].Name != "fig-2.webp" {
		t.Fatalf("shownIn() = %v, want the files the English text shows", got)
	}
}

func TestPhotoClientRefuses(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{"an error", http.StatusBadRequest, `{"error":{"message":"rejected by the safety system"}}`},
		{"not WebP", http.StatusOK, `{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString([]byte("\x89PNG")) + `"}]}`},
		{"no image", http.StatusOK, `{"data":[]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			if _, err := (&photoClient{key: "k", baseURL: srv.URL}).generate(context.Background(), "p"); err == nil {
				t.Fatal("generate() = nil error")
			} else {
				t.Log(err)
			}
		})
	}
}

// TestTryFigures runs the figures step on an idea as committed and checks
// that only the figures are added, in both languages.
func TestTryFigures(t *testing.T) {
	zhDeep := "**背景**\n\n拜占庭容错问诚实节点如何达成一致。\n\n**关键洞察**\n\n共识从 N=4 时的 46.6% 降到 N=16 时的 33.3%。\n\n**开放问题**\n\n分歧能否成为信号？"
	md := buildMarkdown(post{
		slug:      "agents",
		title:     bilingual{en: "Byzantine Agents", zh: "拜占庭代理"},
		content:   bilingual{en: "What if agents lie?", zh: "如果代理说谎呢？"},
		augmented: bilingual{en: deepDiveEn, zh: zhDeep},
	})
	g := newRoutedGateway(t, func(task string, req map[string]any) (string, string) {
		switch task {
		case "plan":
			if !strings.Contains(userText(req), "Title: Byzantine Agents") || !strings.Contains(userText(req), "What if agents lie?") {
				t.Errorf("the plan request lacks the title or the idea:\n%s", userText(req))
			}
			if strings.Contains(userText(req), "generated by LLMs") {
				t.Error("the plan request has the disclaimer in its deep dive")
			}
			return planReply(t, figureSpec{Kind: "diagram", After: "Agreement dropped", Caption: "Nodes.", Brief: "Two nodes."}), ""
		case "draw":
			return draftSVG, ""
		case "labels":
			return labelsReply(t, req, nil), ""
		}
		return "", ""
	})
	svc := newFigureService(t, g.srv.URL)
	tr, err := svc.TryFigures(context.Background(), md, "en")
	if err != nil {
		t.Fatalf("TryFigures() error: %v", err)
	}
	if len(tr.Files) != 2 || tr.Files["fig-1.en.svg"] == nil || tr.Files["fig-1.zh.svg"] == nil {
		t.Fatalf("files = %v", tr.Files)
	}
	if len(tr.Drafts) != 1 {
		t.Errorf("drafts = %d, want 1", len(tr.Drafts))
	}
	en, zh := splitLanguages(t, tr.Markdown)
	assertContains(t, "the en block", en, "report.\n\n![Nodes.](fig-1.en.svg \"Nodes.\")\n\n**Open Questions**")
	assertContains(t, "the zh block", zh, "33.3%。\n\n![译Nodes.](fig-1.zh.svg \"译Nodes.\")\n\n**开放问题**")
	without := strings.NewReplacer("\n\n![Nodes.](fig-1.en.svg \"Nodes.\")", "", "\n\n![译Nodes.](fig-1.zh.svg \"译Nodes.\")", "").Replace(tr.Markdown)
	if without != md {
		t.Errorf("TryFigures() changed more than the figures:\n%s", tr.Markdown)
	}
}

// TestTryFiguresMotion checks that a trial returns the keyframes of a
// figure that moves with its files, and the first keyframes with the
// drafts.
func TestTryFiguresMotion(t *testing.T) {
	md := buildMarkdown(post{
		slug:      "walk",
		title:     bilingual{en: "Walk", zh: "行走"},
		content:   bilingual{en: "A walk.", zh: "一次行走。"},
		augmented: bilingual{en: deepDiveEn, zh: "**背景**\n\n走。"},
	})
	g := newRoutedGateway(t, func(task string, req map[string]any) (string, string) {
		switch task {
		case "plan":
			return planReply(t, motionSpec), ""
		case "draw":
			return baseSVG, ""
		case "motion":
			return goodMotion, ""
		case "motion review":
			return fixedMotion, ""
		case "labels":
			return labelsReply(t, req, nil), ""
		}
		return "OK", ""
	})
	svc := newFigureService(t, g.srv.URL)
	svc.render = fakeRender
	tr, err := svc.TryFigures(context.Background(), md, "en")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tr.Files["fig-1.motion.json"]), `"en": "Moved"`) {
		t.Errorf("the keyframes file is not the corrected one:\n%s", tr.Files["fig-1.motion.json"])
	}
	if d := string(tr.Drafts["fig-1.motion.json"]); !strings.Contains(d, "It moves") || !strings.Contains(d, `"jump": [`) {
		t.Errorf("the drafts lack the first keyframes:\n%s", tr.Drafts["fig-1.motion.json"])
	}
}

// TestFiguresLabelsPerElement checks what the labels request carries:
// each figure's brief, and each label drawn as the runs of its own text
// element, so that the same words in two labels are two texts.
func TestFiguresLabelsPerElement(t *testing.T) {
	const drawing = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300">` +
		`<text x="140" y="80"><tspan x="140">Update GP on</tspan><tspan x="140" dy="1.25em">latent utility f(x)</tspan></text>` +
		`<text x="40" y="280">latent utility f(x)</text><text x="500" y="280">0.5</text></svg>`
	g := newRoutedGateway(t, func(task string, req map[string]any) (string, string) {
		switch task {
		case "plan":
			return planReply(t, figureSpec{Kind: "diagram", After: "Context", Caption: "Updating the GP.", Alt: "A loop.", Brief: "A loop of preference learning."}), ""
		case "draw":
			return drawing, ""
		case "labels":
			r := labelsRequestOf(t, req)
			if len(r.Figures) != 1 || r.Figures[0].Brief != "A loop of preference learning." {
				t.Errorf("the labels request lacks the brief: %+v", r.Figures)
			}
			var got []string
			for _, k := range []string{"1", "2", "3", "4", "5"} {
				x := r.Texts[k]
				got = append(got, x.Kind+":"+strings.Join(x.Runs, "/"))
			}
			want := "caption:Updating the GP. alt:A loop. label:Update GP on/latent utility f(x) label:latent utility f(x) :"
			if strings.Join(got, " ") != want {
				t.Errorf("the texts are %q, want %q", strings.Join(got, " "), want)
			}
			return `{"1":["更新 GP。"],"2":["一个循环。"],"3":["用潜在效用 f(x)","更新 GP"],"4":["潜在效用 f(x)"]}`, ""
		}
		return "", ""
	})
	svc := newFigureService(t, g.srv.URL)
	figs := svc.figures(context.Background(), "en", "T", "I", deepDiveEn, nil)
	if len(figs) != 1 {
		t.Fatalf("made %d figures, want 1", len(figs))
	}
	zh := string(figs[0].files["fig-1.zh.svg"])
	for _, w := range []string{
		`<tspan x="140">用潜在效用 f(x)</tspan><tspan x="140" dy="1.25em">更新 GP</tspan>`,
		`<text x="40" y="280">潜在效用 f(x)</text>`,
		`<text x="500" y="280">0.5</text>`,
	} {
		if !strings.Contains(zh, w) {
			t.Errorf("fig-1.zh.svg lacks %q:\n%s", w, zh)
		}
	}
}

// TestFiguresLabelsRetry checks that texts that come back missing or
// unusable are asked for once more, alone, and that only a figure whose
// texts stay incomplete is dropped.
func TestFiguresLabelsRetry(t *testing.T) {
	specs := []figureSpec{
		{Kind: "diagram", After: "Context", Caption: "One.", Alt: "One.", Brief: "First."},
		{Kind: "diagram", After: "Key Insights", Caption: "Two.", Alt: "Two.", Brief: "Second."},
		{Kind: "diagram", After: "Open Questions", Caption: "Three.", Alt: "Three.", Brief: "Third."},
	}
	var asked [][]string
	var mu sync.Mutex
	g := newRoutedGateway(t, func(task string, req map[string]any) (string, string) {
		switch task {
		case "plan":
			return planReply(t, specs...), ""
		case "draw":
			return draftSVG, ""
		case "labels":
			r := labelsRequestOf(t, req)
			var keys []string
			for k := range r.Texts {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			mu.Lock()
			asked = append(asked, keys)
			first := len(asked) == 1
			mu.Unlock()
			out := map[string][]string{}
			for k, x := range r.Texts {
				var runs []string
				for _, s := range x.Runs {
					runs = append(runs, "译"+s)
				}
				switch {
				case first && x.Figure == 1 && x.Kind == itemAlt:
					continue // missing
				case first && x.Figure == 2 && x.Kind == itemLabel:
					runs = runs[:0] // no runs for labels of one
				case x.Figure == 3 && x.Kind == itemCaption:
					runs = x.Runs // untranslated, twice
				}
				out[k] = runs
			}
			b, _ := json.Marshal(out)
			return string(b), ""
		}
		return "", ""
	})
	svc := newFigureService(t, g.srv.URL)
	figs := svc.figures(context.Background(), "en", "T", "I", deepDiveEn, nil)
	if len(figs) != 2 || figs[0].n != 1 || figs[1].n != 2 {
		t.Fatalf("made %d figures, want figures 1 and 2", len(figs))
	}
	if figs[0].alt.zh != "译One." || !strings.Contains(string(figs[1].files["fig-2.zh.svg"]), ">译Honest node</text>") {
		t.Errorf("the retried texts did not land: %+v\n%s", figs[0].alt, figs[1].files["fig-2.zh.svg"])
	}
	if len(asked) != 2 || len(asked[0]) != 12 {
		t.Fatalf("asked %d times for %v, want twice, first for all 12 texts", len(asked), asked)
	}
	// The second time: figure 1's alt (2), figure 2's two labels (7, 8),
	// figure 3's caption (9).
	if got := strings.Join(asked[1], " "); got != "2 7 8 9" {
		t.Errorf("asked again for %s, want 2 7 8 9", got)
	}
}

// TestFiguresProofread checks that the translated drawing is shown to the
// model as a render with its labels marked, and that the labels it
// changes land, in more lines where it asks for them, while a change it
// cannot make is skipped.
func TestFiguresProofread(t *testing.T) {
	const drawing = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300">` +
		`<rect x="20" y="40" width="160" height="60" fill="#dbeafe"/>` +
		`<text x="100" y="76" text-anchor="middle">Head of the curve</text>` +
		`<text x="300" y="76"><tspan font-style="italic">f</tspan>(x)</text>` +
		`<text x="40" y="280">LLM Applications course</text></svg>`
	tests := []struct {
		name, reply string
		want, not   []string
	}{
		{name: "changes", reply: "Fixed:\n```json\n{\"1\": [\"分布的\", \"头部\"], \"2\": [\"g\"], \"3\": [\"LLM 应用课程\"], \"9\": [\"x\"]}\n```",
			want: []string{`<tspan x="100" dy="-0.63em">分布的</tspan><tspan x="100" dy="1.25em">头部</tspan>`, `>LLM 应用课程</text>`, `<tspan font-style="italic">译f</tspan>`},
			not:  []string{"data-label", ">g<"}},
		{name: "right", reply: "OK", want: []string{`>译Head of the curve</text>`, `>译LLM Applications course</text>`}},
		{name: "not JSON", reply: "The {labels} look fine.", want: []string{`>译Head of the curve</text>`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newRoutedGateway(t, func(task string, req map[string]any) (string, string) {
				switch task {
				case "plan":
					return planReply(t, figureSpec{Kind: "diagram", After: "Context", Caption: "A long tail.", Alt: "A curve.", Brief: "The head and the long tail of a distribution."}), ""
				case "draw":
					return drawing, ""
				case "review":
					return "OK", ""
				case "labels":
					return labelsReply(t, req, nil), ""
				case "proofread":
					u := userText(req)
					for _, w := range []string{`data-label="1"`, `"lines": [`, `"pieces": [`, "The head and the long tail"} {
						if !strings.Contains(u, w) {
							t.Errorf("the proofreading request lacks %q:\n%s", w, u)
						}
					}
					if strings.Contains(systemText(req), "English") || !strings.Contains(systemText(req), "Chinese") {
						t.Errorf("the proofreading prompt names the wrong language")
					}
					return tt.reply, ""
				}
				return "", ""
			})
			svc := newFigureService(t, g.srv.URL)
			svc.render = fakeRender
			figs := svc.figures(context.Background(), "en", "T", "I", deepDiveEn, nil)
			if len(figs) != 1 {
				t.Fatalf("made %d figures, want 1", len(figs))
			}
			zh := string(figs[0].files["fig-1.zh.svg"])
			for _, w := range tt.want {
				if !strings.Contains(zh, w) {
					t.Errorf("fig-1.zh.svg lacks %q:\n%s", w, zh)
				}
			}
			for _, w := range tt.not {
				if strings.Contains(zh, w) {
					t.Errorf("fig-1.zh.svg has %q:\n%s", w, zh)
				}
			}
			if len(g.calls("proofread")) != 1 {
				t.Errorf("%d proofreadings, want 1", len(g.calls("proofread")))
			}
			if string(figs[0].files["fig-1.en.svg"]) != string(figs[0].svg) {
				t.Error("the proofreading changed the English drawing")
			}
		})
	}
}
