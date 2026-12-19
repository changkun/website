// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// baseSVG is the first frame of a figure that moves: a walker in a group,
// a dot, an edge that fades in, a path, a gradient, and two elements that
// share an id.
const baseSVG = `<svg xmlns="http://www.w3.org/2000/svg" id="root" viewBox="0 0 560 300">` +
	`<defs><linearGradient id="grad"><stop offset="0" stop-color="#dbeafe"/></linearGradient></defs>` +
	`<g id="walker" transform="translate(0 0)"><circle r="12" fill="#2563eb"/><text x="0" y="30">Walker</text></g>` +
	`<circle id="dot" cx="100" cy="100" r="8"/>` +
	`<line id="edge" x1="40" y1="200" x2="300" y2="200" stroke="#1a1a1a" opacity="0"/>` +
	`<path id="curve" d="M 40 250 C 100 200 200 200 260 250" fill="none" stroke="#1a1a1a"/>` +
	`<rect id="twin" x="400" y="40" width="40" height="40"/><rect id="twin" x="460" y="40" width="40" height="40"/>` +
	`<text id="step-2" x="400" y="280" opacity="0">Second</text></svg>`

func sanitizedBase(t *testing.T) []byte {
	t.Helper()
	svg, err := sanitizeSVG([]byte(baseSVG))
	if err != nil {
		t.Fatal(err)
	}
	return svg
}

func TestCheckMotion(t *testing.T) {
	svg := sanitizedBase(t)
	play := func(set string) string {
		return `{"control":"play","frames":[{"label":"Start","set":{}},{"label":"Then","set":` + set + `}]}`
	}
	slider := func(slider, frames string) string {
		return `{"control":"slider","slider":` + slider + `,"frames":` + frames + `}`
	}
	const okSlider = `{"label":"Rate","min":0,"max":1,"step":0.1,"unit":"%"}`
	tests := []struct {
		name, motion string
		bad          string // part of the error, or "" for none
	}{
		{"play", play(`{"walker":{"transform":"translate(120 0)"},"edge":{"opacity":"1","stroke":"url(#grad)"},"curve":{"d":"M 40 240 C 90 180 210 180 260 240"},"dot":{"cx":"200","r":"10","fill":"red","visibility":"hidden"},"step-2":{"opacity":"1"}}`), ""},
		{"slider", slider(okSlider, `[{"at":0,"set":{}},{"at":0.5,"set":{"dot":{"cy":"140"}}},{"at":1,"set":{"dot":{"cy":"180"}}}]`), ""},
		{"hex colours", play(`{"dot":{"fill":"#1e40af","stroke":"#2563ebcc"}}`), ""},
		{"a jump", `{"control":"play","frames":[{"set":{}},{"set":{"edge":{"x1":"100"},"dot":{"cx":"1"}},"jump":["edge","edge"]}]}`, ""},
		{"a jump of nothing set", `{"control":"play","frames":[{"set":{}},{"set":{"dot":{"cx":"1"}},"jump":["edge"]}]}`, `makes "edge" jump, but sets nothing on it`},
		{"no control", `{"control":"loop","frames":[{"set":{}},{"set":{}}]}`, `control is "loop"`},
		{"one frame", `{"control":"play","frames":[{"set":{}}]}`, "1 frames"},
		{"too many frames", `{"control":"play","frames":[` + strings.Repeat(`{"set":{}},`, 24) + `{"set":{}}]}`, "25 frames"},
		{"no such element", play(`{"ghost":{"x":"1"}}`), `"ghost", which is no element`},
		{"a shared id", play(`{"twin":{"x":"1"}}`), `"twin", which is no element of the drawing, or not one alone`},
		{"the root", play(`{"root":{"width":"10"}}`), `"root"`},
		{"an event handler", play(`{"dot":{"onclick":"alert(1)"}}`), "onclick is not an attribute"},
		{"a link", play(`{"dot":{"href":"#x"}}`), "href is not an attribute"},
		{"style", play(`{"dot":{"style":"fill:red"}}`), "style is not an attribute"},
		{"text attributes", play(`{"dot":{"font-size":"30"}}`), "font-size is not an attribute"},
		{"an outside url", play(`{"dot":{"fill":"url(https://x.example/a.svg#g)"}}`), "refers outside"},
		{"a missing gradient", play(`{"dot":{"fill":"url(#nothing)"}}`), "#nothing"},
		{"script in a value", play(`{"dot":{"fill":"javascript:alert(1)"}}`), "javascript:"},
		{"not a number", play(`{"dot":{"cx":"left"}}`), "is not a number"},
		{"an infinite number", play(`{"dot":{"cx":"1e999"}}`), "not finite"},
		{"a huge number", play(`{"dot":{"cx":"1e9"}}`), "too large"},
		{"a negative size", play(`{"dot":{"r":"-3"}}`), "not below 0"},
		{"opacity above 1", play(`{"edge":{"opacity":"1.5"}}`), "from 0 to 1"},
		{"odd points", play(`{"dot":{"points":"1 2 3"}}`), "pairs of numbers"},
		{"a bad transform", play(`{"walker":{"transform":"translate(1 2) url(#grad)"}}`), "transform"},
		{"d with other commands", play(`{"curve":{"d":"M 40 240 L 260 240"}}`), "does not keep the commands"},
		{"d on an element without one", play(`{"dot":{"d":"M 0 0"}}`), "without a d"},
		{"bad visibility", play(`{"dot":{"visibility":"collapse"}}`), "visible or hidden"},
		{"a slow move", `{"control":"play","duration":9,"frames":[{"set":{}},{"set":{}}]}`, "duration is 9"},
		{"a slider without one", `{"control":"slider","frames":[{"at":0,"set":{}},{"at":1,"set":{}}]}`, "no slider"},
		{"a slider backwards", slider(`{"label":"Rate","min":1,"max":0,"step":0.1}`, `[{"at":0,"set":{}},{"at":1,"set":{}}]`), "min must be below max"},
		{"a slider of many steps", slider(`{"label":"Rate","min":0,"max":1,"step":0.0001}`, `[{"at":0,"set":{}},{"at":1,"set":{}}]`), "at most 1000 steps"},
		{"a slider without a label", slider(`{"label":" ","min":0,"max":1,"step":0.1}`, `[{"at":0,"set":{}},{"at":1,"set":{}}]`), "no label"},
		{"a frame off the slider", slider(okSlider, `[{"at":0,"set":{}},{"at":2,"set":{}}]`), "outside the slider"},
		{"frames out of order", slider(okSlider, `[{"at":0.5,"set":{}},{"at":0.2,"set":{}}]`), "not after"},
		{"a frame without at", slider(okSlider, `[{"at":0,"set":{}},{"set":{}}]`), "has no at"},
		{"a long value", play(`{"curve":{"d":"M 40 250 C 100 200 200 200 ` + strings.Repeat("1", 5000) + ` 250"}}`), "bytes long"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := parseMotion(tt.motion)
			if err != nil {
				t.Fatal(err)
			}
			err = checkMotion(m, svg, "en")
			switch {
			case tt.bad == "" && err != nil:
				t.Fatalf("checkMotion() = %v, want nil", err)
			case tt.bad != "" && err == nil:
				t.Fatalf("checkMotion() = nil, want an error with %q", tt.bad)
			case tt.bad != "" && !strings.Contains(err.Error(), tt.bad):
				t.Fatalf("checkMotion() = %v, want an error with %q", err, tt.bad)
			}
		})
	}
}

// TestCheckMotionCleans checks the defaults and the plain texts that
// checkMotion writes, and what a control does not use, dropped.
func TestCheckMotionCleans(t *testing.T) {
	svg := sanitizedBase(t)
	m, err := parseMotion("Here:\n```json\n" + `{"control":"play","slider":{"label":"x","min":0,"max":1,"step":1},"frames":[` +
		`{"at":3,"label":"  The walker\nstarts\u0007 <b>here</b>  ","set":{}},{"label":"","set":{"dot":{"cx":"200"}}}]}` + "\n```")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkMotion(m, svg, "en"); err != nil {
		t.Fatal(err)
	}
	if m.Duration != defaultDuration || m.Hold != defaultHold || m.Slider != nil || m.Frames[0].At != nil {
		t.Errorf("not cleaned: %+v", m)
	}
	if l := m.Frames[0].Label; l == nil || l.En != "The walker starts <b>here</b>" || l.Zh != l.En {
		t.Errorf("label = %+v, want the text on one line, in both languages", l)
	}
	if m.Frames[1].Label != nil {
		t.Errorf("an empty label was kept: %+v", m.Frames[1].Label)
	}

	jumpy, err := parseMotion(`{"control":"play","frames":[{"set":{},"jump":[]},{"set":{"edge":{"x1":"100"},"dot":{"cx":"1"}},"jump":["edge","dot","edge"]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkMotion(jumpy, svg, "en"); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(jumpy.Frames); string(b) != `[{"set":{}},{"set":{"dot":{"cx":"1"},"edge":{"x1":"100"}},"jump":["dot","edge"]}]` {
		t.Errorf("jumps are written as %s", b)
	}

	bare, err := parseMotion(`{"control":"play","frames":[{"label":"Start"},{"set":{"dot":null,"edge":{"opacity":"1"}}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkMotion(bare, svg, "en"); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(bare.Frames); string(b) != `[{"label":{"en":"Start","zh":"Start"},"set":{}},{"set":{"edge":{"opacity":"1"}}}]` {
		t.Errorf("frames without sets are written as %s", b)
	}
	b, _ := json.Marshal(m)
	want := `{"control":"play","duration":0.8,"hold":1.5,"frames":[{"label":{"en":"The walker starts \u003cb\u003ehere\u003c/b\u003e","zh":"The walker starts \u003cb\u003ehere\u003c/b\u003e"},"set":{}},{"set":{"dot":{"cx":"200"}}}]}`
	if string(b) != want {
		t.Errorf("written as\n%s\nwant\n%s", b, want)
	}
}

func TestCheckMotionLimits(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 560 300">`
	set := map[string]map[string]string{}
	for i := range maxMotionTargets + 1 {
		svg += fmt.Sprintf(`<circle id="c%d" cx="10" cy="10" r="2"/>`, i)
		set[fmt.Sprintf("c%d", i)] = map[string]string{"cx": "20"}
	}
	base, err := sanitizeSVG([]byte(svg + `</svg>`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"control": "play", "frames": []any{map[string]any{"set": map[string]any{}}, map[string]any{"set": set}}})
	m, err := parseMotion(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkMotion(m, base, "en"); err == nil || !strings.Contains(err.Error(), "41 elements") {
		t.Errorf("checkMotion() = %v, want too many elements", err)
	}
}

// TestMotionStates checks that a frame carries what earlier frames set
// until a frame sets it again, and that frameSVG draws each state over the
// base drawing.
func TestMotionStates(t *testing.T) {
	svg := sanitizedBase(t)
	m, err := parseMotion(`{"control":"play","frames":[` +
		`{"set":{}},` +
		`{"set":{"dot":{"cx":"200"},"edge":{"opacity":"1"}}},` +
		`{"set":{"dot":{"cy":"150"}}},` +
		`{"set":{"dot":{"cx":"300"},"edge":{"opacity":"0.5"}}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkMotion(m, svg, "en"); err != nil {
		t.Fatal(err)
	}
	states := m.states()
	got := []string{}
	for _, s := range states {
		got = append(got, fmt.Sprintf("%s,%s,%s", s["dot"]["cx"], s["dot"]["cy"], s["edge"]["opacity"]))
	}
	if want := ",,|200,,1|200,150,1|300,150,0.5"; strings.Join(got, "|") != want {
		t.Errorf("states = %s, want %s", strings.Join(got, "|"), want)
	}
	frame, err := frameSVG(svg, states[2])
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`<circle id="dot" cx="200" cy="150" r="8"/>`, `id="edge" x1="40" y1="200" x2="300" y2="200" stroke="#1a1a1a" opacity="1"`} {
		if !strings.Contains(string(frame), w) {
			t.Errorf("frame 3 lacks %q:\n%s", w, frame)
		}
	}
	if _, err := frameSVG(svg, map[string]map[string]string{"ghost": {"x": "1"}}); err == nil {
		t.Error("frameSVG() drew an element the drawing does not have")
	}
}

func TestSample(t *testing.T) {
	for _, tt := range []struct {
		total, n int
		want     string
	}{
		{3, 6, "[0 1 2]"}, {6, 6, "[0 1 2 3 4 5]"}, {10, 6, "[0 2 4 5 7 9]"}, {24, 6, "[0 5 9 14 18 23]"},
	} {
		if got := fmt.Sprint(sample(tt.total, tt.n)); got != tt.want {
			t.Errorf("sample(%d, %d) = %s, want %s", tt.total, tt.n, got, tt.want)
		}
	}
}

func TestSVGIDs(t *testing.T) {
	ids, err := svgIDs(sanitizedBase(t))
	if err != nil {
		t.Fatal(err)
	}
	want := `curve: <path d="M 40 250 C 100 200 200 200 260 250" fill="none" stroke="#1a1a1a">
dot: <circle cx="100" cy="100" r="8">
edge: <line x1="40" y1="200" x2="300" y2="200" stroke="#1a1a1a" opacity="0">
grad: <linearGradient>
step-2: <text x="400" y="280" opacity="0"> Second
walker: <g transform="translate(0 0)"> Walker`
	if ids != want {
		t.Errorf("svgIDs() =\n%s\nwant\n%s", ids, want)
	}
	if _, err := svgIDs([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="1" height="1"/></svg>`)); err == nil {
		t.Error("svgIDs() found ids in a drawing without any")
	}
}

// motionSpec is a figure that moves, as the plan gives it.
var motionSpec = figureSpec{Kind: "motion", After: "Context", Caption: "A walker crosses.", Alt: "A dot walks.", Brief: "A walker and an edge.", Motion: "The walker moves right; the edge fades in."}

const (
	goodMotion  = `{"control":"play","frames":[{"label":"The walker starts","set":{}},{"label":"It moves","set":{"walker":{"transform":"translate(120 0)"}},"jump":["walker"]},{"label":"The edge shows","set":{"edge":{"opacity":"1"}}}]}`
	fixedMotion = `{"control":"play","frames":[{"label":"Start","set":{}},{"label":"Moved","set":{"walker":{"transform":"translate(90 0)"}}}]}`
	badMotion   = `{"control":"play","frames":[{"set":{}},{"set":{"walker":{"onclick":"x()"}}}]}`
)

// imagesIn counts the images of a request's first message.
func imagesIn(req map[string]any) int {
	msgs, _ := req["messages"].([]any)
	m, _ := msgs[0].(map[string]any)
	blocks, _ := m["blocks"].([]any)
	n := 0
	for _, x := range blocks {
		if b, _ := x.(map[string]any); b["type"] == "image" {
			n++
		}
	}
	return n
}

// TestFiguresMotion runs the figures step on a figure that moves, through
// its keyframes and their review, to the files it publishes.
func TestFiguresMotion(t *testing.T) {
	tests := []struct {
		name           string
		render         renderer
		write, review  string
		labels         func(t *testing.T, req map[string]any) string
		want           string // the frames' English labels in fig-1.motion.json, or "" for none
		reviews, image int    // the reviews of the keyframes, and the images the review gets
	}{
		{name: "found right", render: fakeRender, write: goodMotion, review: "OK", want: "The walker starts|It moves|The edge shows", reviews: 1, image: 3},
		{name: "corrected", render: fakeRender, write: goodMotion, review: "```json\n" + fixedMotion + "\n```", want: "Start|Moved", reviews: 1, image: 3},
		{name: "refused, then corrected", render: fakeRender, write: badMotion, review: fixedMotion, want: "Start|Moved", reviews: 1, image: 1},
		{name: "refused, then found right", render: fakeRender, write: badMotion, review: "OK", reviews: 1, image: 1},
		{name: "not JSON, then not corrected", render: fakeRender, write: "I cannot.", review: "OK", reviews: 1, image: 1},
		{name: "correction refused", render: fakeRender, write: goodMotion, review: badMotion, reviews: 1, image: 3},
		{name: "no renderer", write: goodMotion, review: "OK"},
		{name: "labels lost", render: fakeRender, write: goodMotion, review: "OK", reviews: 1, image: 3,
			labels: func(t *testing.T, req map[string]any) string {
				out := map[string][]string{}
				for k, x := range labelsRequestOf(t, req).Texts {
					if x.Kind != itemStep {
						out[k] = []string{"译" + x.Runs[0]}
					}
				}
				b, _ := json.Marshal(out)
				return string(b)
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newRoutedGateway(t, func(task string, req map[string]any) (string, string) {
				switch task {
				case "plan":
					return planReply(t, motionSpec), ""
				case "draw":
					if !strings.Contains(systemText(req), "This figure moves.") {
						t.Error("the drawing prompt does not say the figure moves")
					}
					return baseSVG, ""
				case "review":
					if !strings.Contains(systemText(req), "keep the ids as they are") {
						t.Error("the review prompt does not keep the ids")
					}
					return "OK", ""
				case "motion":
					u := userText(req)
					if !strings.Contains(u, `walker: <g transform="translate(0 0)">`) || !strings.Contains(u, motionSpec.Motion) {
						t.Errorf("the keyframes request lacks the ids or the motion:\n%s", u)
					}
					return tt.write, ""
				case "motion review":
					if tt.write == badMotion && !strings.Contains(userText(req), "onclick is not an attribute") {
						t.Errorf("the review is not told what the checks found:\n%s", userText(req))
					}
					if n := imagesIn(req); n != tt.image {
						t.Errorf("the review got %d images, want %d", n, tt.image)
					}
					return tt.review, ""
				case "labels":
					if tt.labels != nil {
						return tt.labels(t, req), ""
					}
					return labelsReply(t, req, nil), ""
				case "proofread":
					return "OK", ""
				}
				return "", ""
			})
			svc := newFigureService(t, g.srv.URL)
			svc.render = tt.render
			figs := svc.figures(context.Background(), "en", "T", "I", deepDiveEn, nil)
			if len(figs) != 1 {
				t.Fatalf("made %d figures, want 1: a figure whose motion fails stays, still", len(figs))
			}
			f := figs[0]
			if f.files["fig-1.en.svg"] == nil || f.files["fig-1.zh.svg"] == nil {
				t.Fatalf("files = %v", f.files)
			}
			if n := len(g.calls("motion review")); n != tt.reviews {
				t.Errorf("%d reviews of the keyframes, want %d", n, tt.reviews)
			}
			b, ok := f.files["fig-1.motion.json"]
			if tt.want == "" {
				if ok {
					t.Errorf("fig-1.motion.json was written:\n%s", b)
				}
				return
			}
			if !ok {
				t.Fatal("fig-1.motion.json was not written")
			}
			var m motion
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			var en []string
			for _, fr := range m.Frames {
				en = append(en, fr.Label.En)
				if fr.Label.Zh != "译"+fr.Label.En {
					t.Errorf("label %+v is not translated", fr.Label)
				}
			}
			if strings.Join(en, "|") != tt.want {
				t.Errorf("labels = %s, want %s", strings.Join(en, "|"), tt.want)
			}
			if tt.write == goodMotion && tt.review == "OK" && !slices.Equal(m.Frames[1].Jump, []string{"walker"}) {
				t.Errorf("the jump of frame 2 was lost: %+v", m.Frames[1])
			}
			if err := checkMotion(&m, f.files["fig-1.zh.svg"], "zh"); err != nil {
				t.Errorf("the keyframes do not fit the Chinese drawing: %v", err)
			}
			if string(f.motionDraft) == "" {
				t.Error("the keyframes as first written were not kept")
			}
		})
	}
}

// TestFiguresMotionSlider checks that a slider's label goes to the
// translator with the steps, and comes back in the file.
func TestFiguresMotionSlider(t *testing.T) {
	g := newRoutedGateway(t, func(task string, req map[string]any) (string, string) {
		switch task {
		case "plan":
			return planReply(t, motionSpec), ""
		case "draw":
			return baseSVG, ""
		case "motion":
			return `{"control":"slider","slider":{"label":"Noise","min":0,"max":1,"step":0.1,"unit":"%"},"frames":[{"at":0,"set":{}},{"at":1,"set":{"dot":{"cx":"300"}}}]}`, ""
		case "labels":
			kinds := map[string]bool{}
			for _, x := range labelsRequestOf(t, req).Texts {
				kinds[x.Kind] = true
			}
			if !kinds[itemSlider] || kinds[itemStep] {
				t.Errorf("the texts are of kinds %v, want a slider and no steps", kinds)
			}
			return labelsReply(t, req, map[string]string{"Noise": "噪声"}), ""
		}
		return "OK", ""
	})
	svc := newFigureService(t, g.srv.URL)
	svc.render = fakeRender
	figs := svc.figures(context.Background(), "en", "T", "I", deepDiveEn, nil)
	if len(figs) != 1 {
		t.Fatalf("made %d figures", len(figs))
	}
	got := string(figs[0].files["fig-1.motion.json"])
	if !strings.Contains(got, `"label": {
      "en": "Noise",
      "zh": "噪声"
    }`) || !strings.Contains(got, `"unit": "%"`) {
		t.Errorf("fig-1.motion.json =\n%s", got)
	}
}

func TestShownInMotion(t *testing.T) {
	atts := []Attachment{{Name: "fig-1.en.svg"}, {Name: "fig-1.zh.svg"}, {Name: "fig-1.motion.json"}, {Name: "fig-2.en.svg"}, {Name: "fig-2.motion.json"}}
	got := shownIn(atts, bilingual{zh: "![a](fig-1.zh.svg \"c\")"})
	var names []string
	for _, a := range got {
		names = append(names, a.Name)
	}
	if strings.Join(names, " ") != "fig-1.zh.svg fig-1.motion.json" {
		t.Errorf("shownIn() = %v, want the Chinese drawing and its keyframes", names)
	}
}

func TestNumberedSkipsMotionFiles(t *testing.T) {
	figs := numbered([]figureSpec{motionSpec}, []string{"fig-1.motion.json"})
	if figs[0].n != 2 {
		t.Errorf("number = %d, want 2: fig-1.motion.json is taken", figs[0].n)
	}
}
