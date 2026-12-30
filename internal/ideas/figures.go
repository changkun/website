// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"latere.ai/x/pkg/sanitize"
)

// The figures step runs after the deep dive is written. One call plans up
// to three figures for it; each scene or diagram is drawn as SVG, checked
// against a whitelist, and shown to the model as a render to correct; each
// photo is made by OpenAI's Image API. A figure that moves is drawn and
// reviewed as a diagram, its first frame; then the model writes keyframes over it, and
// reviews them from renders of its frames. One call translates the
// figures' texts, and another those that came back missing; and each
// translated drawing is shown to the model as a render to proofread its
// labels. A figure never stops an idea from publishing: a failure drops
// the figure, or all of them, or its motion, and the idea publishes
// without.

// Limits of the figures step. figuresTimeout covers its calls one after
// another: the plan (3 minutes), a drawing (4) and its review (4), the
// keyframes (3) and their review (4), the two calls that translate the
// texts (2 each) and the proofreading (3).
const (
	maxFigures     = 3
	figuresTimeout = 25 * time.Minute
	reviewWidth    = 1120 // pixels, twice the width a figure shows at on a computer
	maxCaption     = 200  // runes
	maxAlt         = 400  // runes
)

// Kinds of figure. A scene draws a real object or place, with a background
// and colours of its own. A figure that moves is a diagram with keyframes.
const (
	kindScene   = "scene"
	kindDiagram = "diagram"
	kindMotion  = "motion"
	kindPhoto   = "photo"
)

// photoNote follows the caption of a photo, which a model made.
var photoNote = bilingual{en: " (generated image)", zh: "（生成图像）"}

// figureSpec is a figure as the plan describes it: figures_plan.tmpl
// explains each field to the model.
type figureSpec struct {
	Kind    string  `json:"kind"`
	After   string  `json:"after"`
	Caption string  `json:"caption"`
	Alt     string  `json:"alt"`
	Brief   string  `json:"brief"`
	Motion  string  `json:"motion,omitempty"`
	Data    []datum `json:"data,omitempty"`
	Source  string  `json:"source,omitempty"`
}

// A datum is a number a chart shows, as its source writes it.
type datum struct {
	Label string  `json:"label"`
	Value numText `json:"value"`
}

// numText is a number as text, which a model may write as a JSON string
// or as a JSON number.
type numText string

func (n *numText) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*n = numText(s)
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(b, &num); err != nil {
		return err
	}
	*n = numText(num.String())
	return nil
}

// A figure is a figure of a deep dive being made, and once made, its files
// and what the page says of it in each language.
type figure struct {
	spec    figureSpec
	n       int       // its number, in its file names
	svg     []byte    // a scene or diagram, labelled in the deep dive's language
	draft   []byte    // a scene or diagram as first drawn, before its review
	caption bilingual // shown under it
	alt     bilingual // for a reader who cannot see it
	files   map[string][]byte

	// A figure that moves has keyframes over its drawing, or none when
	// they failed, and it shows as a still diagram.
	motion      *motion
	motionDraft []byte // the keyframes as first written, before their review
}

// name is the file that shows f in lang. A drawing has a file for each
// language, a photo one for both.
func (f *figure) name(lang string) string {
	if f.spec.Kind == kindPhoto {
		return fmt.Sprintf("fig-%d.webp", f.n)
	}
	return fmt.Sprintf("fig-%d.%s.svg", f.n, lang)
}

// motionName is the file of the keyframes of f, if it moves, for both
// languages.
func (f *figure) motionName() string {
	return fmt.Sprintf("fig-%d.motion.json", f.n)
}

// markdown is the image that shows f in lang, with its caption as the
// title, which the blog draws under the figure.
func (f *figure) markdown(lang string) string {
	return "![" + in(f.alt, lang) + "](" + f.name(lang) + ` "` + in(f.caption, lang) + `")`
}

// in returns the text of b in lang.
func in(b bilingual, lang string) string {
	if lang == "zh" {
		return b.zh
	}
	return b.en
}

// figures plans, makes and translates the figures of deepDive, a deep
// dive in lang on the idea enriched with the pages it links to. taken are
// the names of the files beside the idea already. It logs why it drops a
// figure, and returns none when what failed concerns them all.
func (s *Service) figures(ctx context.Context, lang, title, enriched, deepDive string, taken []string) []*figure {
	ctx, cancel := context.WithTimeout(ctx, figuresTimeout)
	defer cancel()

	s.log.Printf("figures: planning...")
	specs, err := s.llm.planFigures(ctx, lang, title, enriched, deepDive, s.photos != nil)
	if err != nil {
		s.log.Printf("figures: none, planning failed: %v", err)
		return nil
	}
	specs = s.checkPlan(specs, enriched+"\n"+deepDive)
	if len(specs) == 0 {
		s.log.Printf("figures: none planned")
		return nil
	}
	figs := numbered(specs, taken)

	// The figures are made side by side: a drawing and its review take
	// minutes each.
	errs := make([]error, len(figs))
	var wg sync.WaitGroup
	for i, f := range figs {
		wg.Go(func() { errs[i] = s.makeFigure(ctx, f, lang, deepDive) })
	}
	wg.Wait()
	var made []*figure
	for i, f := range figs {
		if errs[i] != nil {
			s.log.Printf("figures: figure %d dropped: %v", f.n, errs[i])
			continue
		}
		made = append(made, f)
	}
	if len(made) == 0 {
		return nil
	}
	made = s.translateFigures(ctx, made, lang)
	s.log.Printf("figures: %d made", len(made))
	return made
}

// checkPlan returns the figures of the plan that can be made, at most
// maxFigures of them, with their texts made safe for markdown. known is
// the text a chart's numbers and source must be found in.
func (s *Service) checkPlan(specs []figureSpec, known string) []figureSpec {
	var out []figureSpec
	for i, f := range specs {
		f.Kind = strings.ToLower(strings.TrimSpace(f.Kind))
		f.After = strings.TrimSpace(f.After)
		f.Brief = strings.TrimSpace(f.Brief)
		f.Source = strings.TrimSpace(f.Source)
		f.Motion = strings.TrimSpace(f.Motion)
		if f.Kind != kindMotion {
			f.Motion = ""
		}
		f.Caption = figureText(f.Caption, maxCaption)
		f.Alt = figureText(f.Alt, maxAlt)
		if f.Alt == "" {
			f.Alt = f.Caption
		}
		var why string
		switch {
		case len(out) == maxFigures:
			why = fmt.Sprintf("a deep dive has at most %d figures", maxFigures)
		case f.Kind != kindScene && f.Kind != kindDiagram && f.Kind != kindMotion && f.Kind != kindPhoto:
			why = fmt.Sprintf("its kind %q is not scene, diagram, motion or photo", f.Kind)
		case f.Kind == kindMotion && strings.TrimSpace(f.Motion) == "":
			why = "a figure that moves needs its motion described"
		case f.Kind == kindPhoto && s.photos == nil:
			why = "photos need OPENAI_API_KEY"
		case f.Kind == kindPhoto && len(f.Data) > 0:
			why = "a photo cannot show data"
		case f.Caption == "" || f.Brief == "":
			why = "it has no caption or no brief"
		default:
			why = checkData(f, known)
		}
		if why != "" {
			s.log.Printf("figures: figure %d of the plan dropped: %s", i+1, why)
			continue
		}
		out = append(out, f)
	}
	return out
}

var numberRe = regexp.MustCompile(`\d+(?:[.,]\d+)*`)

// checkData returns why the numbers or the source of f cannot be trusted,
// or "" if they can: every number a chart shows, and its source, must be
// written in the idea, its linked pages or the deep dive. The same holds
// for the measured numbers written in a scene.
func checkData(f figureSpec, known string) string {
	if len(f.Data) > 0 && f.Source == "" {
		return "its data has no source"
	}
	if f.Source != "" {
		src := strings.TrimRight(f.Source, ".,;:)")
		if !strings.Contains(strings.ToLower(known), strings.ToLower(src)) {
			return fmt.Sprintf("its source %q is not in the idea, its links or the deep dive", f.Source)
		}
	}
	have := map[string]bool{}
	for _, n := range numberRe.FindAllString(known, -1) {
		have[n] = true
	}
	for _, d := range f.Data {
		ns := numberRe.FindAllString(string(d.Value), -1)
		if len(ns) == 0 {
			return fmt.Sprintf("its value %q is not a number", d.Value)
		}
		for _, n := range ns {
			if !have[n] {
				return fmt.Sprintf("its number %s is not in the idea, its links or the deep dive", n)
			}
		}
	}
	return ""
}

// figureText is s as one line of at most max runes that markdown keeps as
// it is in an image's description or title: without quotation marks,
// brackets or backslashes, which would end them, and without the braces
// and comment marks the blog reads as shortcodes and summary dividers.
func figureText(s string, max int) string {
	s = strings.NewReplacer(
		`"`, "'", `\`, "", "[", "(", "]", ")", "{{", "", "}}", "", "<!--", "", "-->", "",
	).Replace(s)
	return sanitize.Truncate(strings.Join(strings.Fields(s), " "), max)
}

// numbered gives each figure the lowest free number, so that its files
// take no name of the files beside the idea.
func numbered(specs []figureSpec, taken []string) []*figure {
	used := map[string]bool{}
	for _, t := range taken {
		used[t] = true
	}
	var figs []*figure
	n := 0
	for _, spec := range specs {
		f := &figure{spec: spec}
		for {
			n++
			f.n = n
			if !used[f.name("en")] && !used[f.name("zh")] && !used[f.motionName()] {
				break
			}
		}
		figs = append(figs, f)
	}
	return figs
}

// makeFigure draws the scene or diagram f, or makes the photo f.
func (s *Service) makeFigure(ctx context.Context, f *figure, lang, deepDive string) error {
	if f.spec.Kind == kindPhoto {
		prompt, err := renderPrompt(promptFigurePhoto, f.spec)
		if err != nil {
			return err
		}
		s.log.Printf("figures: making photo %d...", f.n)
		img, err := s.photos.generate(ctx, prompt)
		if err != nil {
			return err
		}
		f.files = map[string][]byte{f.name(lang): img}
		return nil
	}

	spec, err := json.MarshalIndent(f.spec, "", "  ")
	if err != nil {
		return err
	}
	s.log.Printf("figures: drawing %s %d...", f.spec.Kind, f.n)
	reply, err := s.llm.drawFigure(ctx, lang, string(spec), deepDive, f.spec.Kind)
	if err != nil {
		return err
	}
	draft, err := sanitizeDrawing(svgOf(reply), f.spec.Kind == kindScene)
	if err != nil {
		return fmt.Errorf("the drawing was refused: %w", err)
	}
	f.draft = draft
	f.svg = s.review(ctx, f, lang, string(spec))
	if f.spec.Kind == kindMotion {
		s.animate(ctx, f, lang, string(spec))
	}
	return nil
}

// review shows the model its drawing as a render and returns the drawing
// it corrects, or the drawing as it was if the model finds nothing to
// correct, there is no renderer, or any step fails. A correction is
// checked as the drawing was, and rendered once to be sure it draws; a
// correction that fails either keeps the drawing as it was, which passed.
func (s *Service) review(ctx context.Context, f *figure, lang, spec string) []byte {
	if s.render == nil {
		s.log.Printf("figures: drawing %d not reviewed, no SVG renderer is installed", f.n)
		return f.draft
	}
	png, err := s.render(ctx, f.draft, reviewWidth)
	if err != nil {
		s.log.Printf("figures: drawing %d not reviewed, rendering failed: %v", f.n, err)
		return f.draft
	}
	s.log.Printf("figures: reviewing drawing %d...", f.n)
	reply, err := s.llm.reviewFigure(ctx, lang, spec, f.draft, png, f.spec.Kind)
	if err != nil {
		s.log.Printf("figures: drawing %d not reviewed: %v", f.n, err)
		return f.draft
	}
	if !strings.Contains(reply, "<svg") {
		return f.draft // the model found it right
	}
	fixed, err := sanitizeDrawing(svgOf(reply), f.spec.Kind == kindScene)
	if err == nil {
		_, err = s.render(ctx, fixed, reviewWidth)
	}
	if err != nil {
		s.log.Printf("figures: drawing %d keeps its first drawing, the correction failed: %v", f.n, err)
		return f.draft
	}
	s.log.Printf("figures: drawing %d corrected", f.n)
	return fixed
}

// svgOf is the SVG document in a model's reply, from its first <svg to its
// last </svg>.
func svgOf(reply string) []byte {
	i := strings.Index(reply, "<svg")
	j := strings.LastIndex(reply, "</svg>")
	if i < 0 || j < i {
		return []byte(reply)
	}
	return []byte(reply[i : j+len("</svg>")])
}

// A labelItem is one text of a figure to translate: its caption, its
// description, a label drawn in it, or for a figure that moves, the label
// of a step or of its slider.
type labelItem struct {
	fig   *figure
	kind  string   // itemCaption, itemAlt, itemLabel, itemStep or itemSlider
	index int      // a label's index in its drawing, or a step's frame
	runs  []string // the text, in runs: a label may have several
}

// Kinds of labelItem, as figure_labels.tmpl names them.
const (
	itemCaption = "caption"
	itemAlt     = "alt"
	itemLabel   = "label"
	itemStep    = "step"
	itemSlider  = "slider"
)

// ofMotion reports whether it is a text of a figure's keyframes, whose
// failure leaves the figure still rather than dropping it.
func (it labelItem) ofMotion() bool {
	return it.kind == itemStep || it.kind == itemSlider
}

// labelsRequest is the user message of figure_labels.tmpl: each figure's
// caption and brief, for the sense of its texts, and the texts by key.
type labelsRequest struct {
	Figures []labelsFigure        `json:"figures"`
	Texts   map[string]labelsText `json:"texts"`
}

type labelsFigure struct {
	Figure  int    `json:"figure"`
	Caption string `json:"caption"`
	Brief   string `json:"brief"`
}

type labelsText struct {
	Figure int      `json:"figure"`
	Kind   string   `json:"kind"`
	Runs   []string `json:"runs"`
}

// labelItems returns the texts of figs to translate. A figure whose
// labels cannot be read is logged and left out.
func (s *Service) labelItems(figs []*figure) []labelItem {
	var items []labelItem
	for _, f := range figs {
		var labels []label
		if f.svg != nil {
			var err error
			if labels, err = svgLabels(f.svg); err != nil {
				s.log.Printf("figures: figure %d dropped, its labels cannot be read: %v", f.n, err)
				continue
			}
		}
		items = append(items,
			labelItem{fig: f, kind: itemCaption, runs: []string{f.spec.Caption}},
			labelItem{fig: f, kind: itemAlt, runs: []string{f.spec.Alt}})
		for _, l := range labels {
			items = append(items, labelItem{fig: f, kind: itemLabel, index: l.index, runs: l.runs})
		}
		if m := f.motion; m != nil {
			if m.Slider != nil {
				items = append(items, labelItem{fig: f, kind: itemSlider, runs: []string{m.Slider.Label.En}})
			}
			for i, fr := range m.Frames {
				if fr.Label != nil {
					items = append(items, labelItem{fig: f, kind: itemStep, index: i, runs: []string{fr.Label.En}})
				}
			}
		}
	}
	return items
}

// checkItem returns the translation of it in got, cleaned, or false if
// got does not hold a usable one: one run for each of it, not all of
// them empty, and a caption that changed.
func checkItem(it labelItem, got []string) ([]string, bool) {
	if len(got) != len(it.runs) {
		return nil, false
	}
	out := make([]string, len(got))
	some := false
	for i, r := range got {
		out[i] = labelKey(r)
		some = some || out[i] != ""
	}
	if !some || it.kind != itemLabel && out[0] == "" {
		return nil, false
	}
	if it.kind == itemCaption && out[0] == labelKey(it.runs[0]) {
		return nil, false // untranslated
	}
	return out, true
}

// translateFigures translates the captions, descriptions and labels of
// figs, written in lang, and gives each figure its texts in both
// languages and its files: its drawing in lang, and a copy with
// its labels translated, proofread once. It asks for every text in one
// call, and once more for those that came back missing or unusable. A
// figure whose texts stay incomplete is dropped; it returns the rest.
func (s *Service) translateFigures(ctx context.Context, figs []*figure, lang string) []*figure {
	items := s.labelItems(figs)
	target := otherLang(lang)
	done := make(map[int][]string, len(items))
	pending := make([]int, len(items))
	for i := range pending {
		pending[i] = i
	}
	for try := 0; try < 2 && len(pending) > 0; try++ {
		req := labelsRequest{Texts: map[string]labelsText{}}
		seen := map[*figure]bool{}
		for _, i := range pending {
			it := items[i]
			if !seen[it.fig] {
				seen[it.fig] = true
				req.Figures = append(req.Figures, labelsFigure{Figure: it.fig.n, Caption: it.fig.spec.Caption, Brief: it.fig.spec.Brief})
			}
			req.Texts[strconv.Itoa(i+1)] = labelsText{Figure: it.fig.n, Kind: it.kind, Runs: it.runs}
		}
		s.log.Printf("figures: translating %d of their texts to %s...", len(pending), languageName(target))
		got, err := s.llm.translateLabels(ctx, req, target)
		if err != nil {
			s.log.Printf("figures: translating their texts failed: %v", err)
			continue
		}
		var still []int
		for _, i := range pending {
			if runs, ok := checkItem(items[i], got[strconv.Itoa(i+1)]); ok {
				done[i] = runs
			} else {
				still = append(still, i)
			}
		}
		pending = still
	}

	missing := map[*figure][]string{}
	for _, i := range pending {
		it := items[i]
		if it.ofMotion() && it.fig.motion != nil {
			s.log.Printf("figures: figure %d stays still, the texts of its motion came back incomplete", it.fig.n)
			it.fig.motion = nil
		}
		if it.ofMotion() {
			continue
		}
		what := it.kind
		if it.kind == itemLabel {
			what = fmt.Sprintf("label %q", strings.Join(it.runs, " / "))
		}
		missing[it.fig] = append(missing[it.fig], what)
	}
	var made []*figure
	for _, f := range figs {
		if !slices.ContainsFunc(items, func(it labelItem) bool { return it.fig == f }) {
			continue // its labels could not be read
		}
		if m := missing[f]; len(m) > 0 {
			s.log.Printf("figures: figure %d dropped, its texts came back incomplete: %s", f.n, strings.Join(m, ", "))
			continue
		}
		labels := map[int][]string{}
		for i, it := range items {
			if it.fig != f {
				continue
			}
			switch it.kind {
			case itemCaption:
				f.caption = inLang(lang, f.spec.Caption, figureText(done[i][0], maxCaption))
			case itemAlt:
				f.alt = inLang(lang, f.spec.Alt, figureText(done[i][0], maxAlt))
			case itemLabel:
				labels[it.index] = done[i]
			case itemSlider:
				if m := f.motion; m != nil {
					m.Slider.Label = motionInLang(lang, m.Slider.Label, done[i][0], maxSliderLabel)
				}
			case itemStep:
				if m := f.motion; m != nil {
					l := motionInLang(lang, *m.Frames[it.index].Label, done[i][0], maxStepLabel)
					m.Frames[it.index].Label = &l
				}
			}
		}
		if f.spec.Kind == kindPhoto {
			f.caption = bilingual{en: f.caption.en + photoNote.en, zh: f.caption.zh + photoNote.zh}
			made = append(made, f)
			continue
		}
		other, err := translateSVG(f.svg, labels)
		if err != nil {
			s.log.Printf("figures: figure %d dropped, its drawing in %s failed: %v", f.n, languageName(target), err)
			continue
		}
		f.files = map[string][]byte{f.name(lang): f.svg, f.name(target): other}
		if f.motion != nil {
			b, err := json.MarshalIndent(f.motion, "", "  ")
			if err != nil {
				s.log.Printf("figures: figure %d stays still, its keyframes failed: %v", f.n, err)
			} else {
				f.files[f.motionName()] = b
			}
		}
		made = append(made, f)
	}

	// The translated drawings are proofread side by side.
	var wg sync.WaitGroup
	for _, f := range made {
		if f.spec.Kind == kindPhoto {
			continue
		}
		wg.Go(func() {
			name := f.name(target)
			f.files[name] = s.proofread(ctx, f, target, f.files[name])
		})
	}
	wg.Wait()
	return made
}

// proofread shows the model svg, the drawing of f with its labels
// translated into lang, as a render, and returns it with the labels the
// model changes, or as it was if the model finds it right, there is no
// renderer, or any step fails. The model may change only the text of
// labels and their lines, so a drawing keeps its shapes, positions and
// ids. A change it cannot make is logged and skipped; a drawing that
// then fails to render keeps the translation as it was.
func (s *Service) proofread(ctx context.Context, f *figure, lang string, svg []byte) []byte {
	if s.render == nil {
		return svg
	}
	png, err := s.render(ctx, svg, reviewWidth)
	if err != nil {
		s.log.Printf("figures: figure %d in %s not proofread, rendering failed: %v", f.n, languageName(lang), err)
		return svg
	}
	marked, labels, err := markLabels(svg)
	if err != nil {
		s.log.Printf("figures: figure %d in %s not proofread: %v", f.n, languageName(lang), err)
		return svg
	}
	spec, err := json.MarshalIndent(f.spec, "", "  ")
	if err != nil {
		return svg
	}
	s.log.Printf("figures: proofreading figure %d in %s...", f.n, languageName(lang))
	reply, err := s.llm.proofreadFigure(ctx, lang, string(spec), marked, labels, png)
	if err != nil {
		s.log.Printf("figures: figure %d in %s not proofread: %v", f.n, languageName(lang), err)
		return svg
	}
	if !strings.Contains(reply, "{") {
		return svg // the model found it right
	}
	var changes map[string]runs
	if err := decodeJSON(reply, &changes); err != nil {
		s.log.Printf("figures: figure %d in %s keeps its labels, the proofreading did not parse: %v", f.n, languageName(lang), err)
		return svg
	}
	lines := map[int][]string{}
	for k, v := range changes {
		i, err := strconv.Atoi(k)
		if err != nil || i < 1 {
			s.log.Printf("figures: figure %d in %s: the proofreading names no label %q", f.n, languageName(lang), k)
			continue
		}
		lines[i-1] = v
	}
	fixed, errs := relineSVG(svg, lines)
	for _, err := range errs {
		s.log.Printf("figures: figure %d in %s: %v", f.n, languageName(lang), err)
	}
	if fixed != nil {
		_, err = s.render(ctx, fixed, reviewWidth)
	}
	if fixed == nil || err != nil {
		s.log.Printf("figures: figure %d in %s keeps its labels, the proofread drawing failed: %v", f.n, languageName(lang), err)
		return svg
	}
	s.log.Printf("figures: figure %d in %s proofread, %d labels changed", f.n, languageName(lang), len(lines)-len(errs))
	return fixed
}

// markLabels returns svg with each of its labels marked data-label="k",
// for the model to find it, and the labels as JSON by k: each label's
// lines, which may change in number, or, for a label not set in lines,
// its pieces, which may not. The marked drawing is shown to the model
// only, never published.
func markLabels(svg []byte) (marked, labels string, err error) {
	root, err := parseSVG(svg)
	if err != nil {
		return "", "", err
	}
	type entry struct {
		Lines  []string `json:"lines,omitempty"`
		Pieces []string `json:"pieces,omitempty"`
	}
	out := map[string]entry{}
	for i, t := range textElements(root) {
		var rs []string
		letters := false
		for _, r := range runsOf(t) {
			rs = append(rs, labelKey(r.text))
			letters = letters || strings.IndexFunc(r.text, unicode.IsLetter) >= 0
		}
		if !letters {
			continue
		}
		k := strconv.Itoa(i + 1)
		t.setAttr("data-label", k)
		if _, ok := layoutOf(t); ok {
			out[k] = entry{Lines: rs}
		} else {
			out[k] = entry{Pieces: rs}
		}
	}
	b, err := json.MarshalIndent(out, "", "  ")
	return string(root.bytes()), string(b), err
}

// placeFigures puts the image of each figure, in lang, after the block of
// text whose words start as the figure's anchor does, or at the end when
// none does. It returns the text and, for each figure, how many of the
// text's blocks come before it, or -1 at the end.
func placeFigures(text string, figs []*figure, lang string) (string, []int) {
	if len(figs) == 0 {
		return text, nil
	}
	blocks := splitBlocks(text)
	pos := make([]int, len(figs))
	for i, f := range figs {
		pos[i] = anchorBlock(blocks, f.spec.After) + 1
		if pos[i] == 0 {
			pos[i] = -1
		}
	}
	return placeAt(blocks, figs, pos, lang), pos
}

// placeAt puts the image of each figure, in lang, after the number of
// blocks pos gives for it, or at the end for -1.
func placeAt(blocks []string, figs []*figure, pos []int, lang string) string {
	var out []string
	for i, b := range blocks {
		out = append(out, b)
		for j, f := range figs {
			if pos[j] == i+1 {
				out = append(out, f.markdown(lang))
			}
		}
	}
	for j, f := range figs {
		if pos[j] < 1 || pos[j] > len(blocks) {
			out = append(out, f.markdown(lang))
		}
	}
	return strings.Join(out, "\n\n")
}

var mdLinkRe = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)

// anchorWords is s as plain words in lower case, without markdown's marks
// for emphasis, headings, quotes, code, list items and links.
func anchorWords(s string) []string {
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("*", " ", "_", " ", "#", " ", ">", " ", "`", " ",
		"“", `"`, "”", `"`, "‘", "'", "’", "'").Replace(strings.ToLower(s))
	w := strings.Fields(s)
	if len(w) > 0 && (w[0] == "-" || w[0] == "+" || strings.TrimRight(w[0], ".)") != w[0] && numberRe.MatchString(w[0])) {
		w = w[1:]
	}
	return w
}

// anchorBlock returns the index of the first block whose words start with
// the anchor's, or with its first five words, or -1.
func anchorBlock(blocks []string, anchor string) int {
	a := anchorWords(anchor)
	if len(a) == 0 {
		return -1
	}
	for _, n := range []int{len(a), min(len(a), 5)} {
		want := strings.Join(a[:n], " ")
		for i, b := range blocks {
			if w := anchorWords(b); strings.HasPrefix(strings.Join(w, " "), want) {
				return i
			}
		}
	}
	return -1
}

// figureRefRe matches an image whose file is one of a figure's.
var figureRefRe = regexp.MustCompile(`!\[[^\]\n]*\]\(\s*<?(?:\./)?(fig-\d+\.(?:en\.svg|zh\.svg|webp))>?[^)\n]*\)`)

// bareFigures replaces the image of each figure in text, in lang, with one
// that has neither description nor caption, for a translation to carry
// through unchanged; keepFigures gives it back its texts.
func bareFigures(text string, figs []*figure, lang string) string {
	for _, f := range figs {
		text = strings.ReplaceAll(text, f.markdown(lang), "![]("+f.name(lang)+")")
	}
	return text
}

// keepFigures makes each figure's image in text, a translation into lang
// of a text bareFigures wrote, the image of that figure in lang: its file,
// description and caption in lang. A figure the translation dropped goes
// at the end, as keepFiles does for the idea's own files.
func keepFigures(text string, figs []*figure, lang string) string {
	byName := map[string]*figure{}
	for _, f := range figs {
		byName[f.name("en")] = f
		byName[f.name("zh")] = f
	}
	shown := map[*figure]bool{}
	text = figureRefRe.ReplaceAllStringFunc(text, func(m string) string {
		f, ok := byName[figureRefRe.FindStringSubmatch(m)[1]]
		switch {
		case !ok:
			return m
		case shown[f]:
			return "" // a copy the translation made
		}
		shown[f] = true
		return f.markdown(lang)
	})
	for _, f := range figs {
		if !shown[f] {
			text = strings.TrimRight(text, "\n") + "\n\n" + f.markdown(lang)
		}
	}
	return text
}

// storeFigures uploads the files of figs as blobs, to be committed with
// the idea, and returns them as its attachments, in the order of figs.
func (s *Service) storeFigures(ctx context.Context, figs []*figure) ([]Attachment, error) {
	var atts []Attachment
	for _, f := range figs {
		for _, lang := range []string{"en", "zh"} {
			name := f.name(lang)
			if lang == "zh" && name == f.name("en") {
				continue // a photo's one file
			}
			data, ok := f.files[name]
			if !ok {
				continue
			}
			sha, err := s.github.upload(ctx, data)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			atts = append(atts, Attachment{Name: name, SHA: sha})
		}
		if data, ok := f.files[f.motionName()]; ok {
			sha, err := s.github.upload(ctx, data)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f.motionName(), err)
			}
			atts = append(atts, Attachment{Name: f.motionName(), SHA: sha})
		}
	}
	return atts, nil
}

// shownIn returns the attachments a text of dd shows, leaving out the
// files of a language whose translation failed. The keyframes of a figure
// that moves go with its drawing in either language.
func shownIn(atts []Attachment, dd bilingual) []Attachment {
	shown := func(name string) bool {
		return strings.Contains(dd.en, "]("+name) || strings.Contains(dd.zh, "]("+name)
	}
	return slices.DeleteFunc(slices.Clone(atts), func(a Attachment) bool {
		if base, ok := strings.CutSuffix(a.Name, ".motion.json"); ok {
			return !shown(base+".en.svg") && !shown(base+".zh.svg")
		}
		return !shown(a.Name)
	})
}
