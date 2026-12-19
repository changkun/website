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
	"strings"
	"sync"
	"time"

	"latere.ai/x/pkg/sanitize"
)

// The figures step runs after the deep dive is written. One call plans up
// to three figures for it; each diagram is drawn as SVG, checked against a
// whitelist, and shown to the model as a render to correct; each photo is
// made by OpenAI's Image API; and one call translates the figures' texts.
// A figure never stops an idea from publishing: a failure drops the figure,
// or all of them, and the idea publishes without.

// Limits of the figures step. figuresTimeout covers its calls one after
// another: the plan, a drawing, its two renders and its review, and the
// translation of the texts.
const (
	maxFigures     = 3
	figuresTimeout = 15 * time.Minute
	reviewWidth    = 1120 // pixels, twice the width a figure shows at on a computer
	maxCaption     = 200  // runes
	maxAlt         = 400  // runes
)

// Kinds of figure.
const (
	kindDiagram = "diagram"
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
	svg     []byte    // a diagram, labelled in the deep dive's language
	draft   []byte    // a diagram as first drawn, before its review
	caption bilingual // shown under it
	alt     bilingual // for a reader who cannot see it
	files   map[string][]byte
}

// name is the file that shows f in lang. A diagram has a file for each
// language, a photo one for both.
func (f *figure) name(lang string) string {
	if f.spec.Kind == kindPhoto {
		return fmt.Sprintf("fig-%d.webp", f.n)
	}
	return fmt.Sprintf("fig-%d.%s.svg", f.n, lang)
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
	if err := s.translateFigures(ctx, made, lang); err != nil {
		s.log.Printf("figures: none, translating their texts failed: %v", err)
		return nil
	}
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
		f.Caption = figureText(f.Caption, maxCaption)
		f.Alt = figureText(f.Alt, maxAlt)
		if f.Alt == "" {
			f.Alt = f.Caption
		}
		var why string
		switch {
		case len(out) == maxFigures:
			why = fmt.Sprintf("a deep dive has at most %d figures", maxFigures)
		case f.Kind != kindDiagram && f.Kind != kindPhoto:
			why = fmt.Sprintf("its kind %q is neither diagram nor photo", f.Kind)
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
// written in the idea, its linked pages or the deep dive.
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
			if !used[f.name("en")] && !used[f.name("zh")] {
				break
			}
		}
		figs = append(figs, f)
	}
	return figs
}

// makeFigure draws the diagram or makes the photo f.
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
	s.log.Printf("figures: drawing diagram %d...", f.n)
	reply, err := s.llm.drawFigure(ctx, lang, string(spec), deepDive)
	if err != nil {
		return err
	}
	draft, err := sanitizeSVG(svgOf(reply))
	if err != nil {
		return fmt.Errorf("the drawing was refused: %w", err)
	}
	f.draft = draft
	f.svg = s.review(ctx, f, lang, string(spec))
	return nil
}

// review shows the model its drawing as a render and returns the drawing
// it corrects, or the drawing as it was if the model finds nothing to
// correct, there is no renderer, or any step fails. A correction is
// checked as the drawing was, and rendered once to be sure it draws; a
// correction that fails either keeps the drawing as it was, which passed.
func (s *Service) review(ctx context.Context, f *figure, lang, spec string) []byte {
	if s.render == nil {
		s.log.Printf("figures: diagram %d not reviewed, no SVG renderer is installed", f.n)
		return f.draft
	}
	png, err := s.render(ctx, f.draft, reviewWidth)
	if err != nil {
		s.log.Printf("figures: diagram %d not reviewed, rendering failed: %v", f.n, err)
		return f.draft
	}
	s.log.Printf("figures: reviewing diagram %d...", f.n)
	reply, err := s.llm.reviewFigure(ctx, lang, spec, f.draft, png)
	if err != nil {
		s.log.Printf("figures: diagram %d not reviewed: %v", f.n, err)
		return f.draft
	}
	if !strings.Contains(reply, "<svg") {
		return f.draft // the model found it right
	}
	fixed, err := sanitizeSVG(svgOf(reply))
	if err == nil {
		_, err = s.render(ctx, fixed, reviewWidth)
	}
	if err != nil {
		s.log.Printf("figures: diagram %d keeps its first drawing, the correction failed: %v", f.n, err)
		return f.draft
	}
	s.log.Printf("figures: diagram %d corrected", f.n)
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

// translateFigures translates the captions, descriptions and labels of
// figs, written in lang, in one call, and gives each figure its texts in
// both languages and its files: a diagram's drawing in lang, and a copy
// with its labels translated.
func (s *Service) translateFigures(ctx context.Context, figs []*figure, lang string) error {
	var texts []string
	seen := map[string]bool{}
	add := func(t string) {
		if t != "" && !seen[t] {
			seen[t] = true
			texts = append(texts, t)
		}
	}
	for _, f := range figs {
		add(f.spec.Caption)
		add(f.spec.Alt)
		if f.svg != nil {
			labels, err := svgLabels(f.svg)
			if err != nil {
				return err
			}
			for _, l := range labels {
				add(l)
			}
		}
	}
	target := otherLang(lang)
	s.log.Printf("figures: translating their texts to %s...", target)
	out, err := s.llm.translateLabels(ctx, texts, target)
	if err != nil {
		return err
	}
	tr := make(map[string]string, len(texts))
	for i, t := range texts {
		o := labelKey(out[i])
		if o == "" {
			return fmt.Errorf("%q came back empty", t)
		}
		tr[t] = o
	}
	if !slices.ContainsFunc(figs, func(f *figure) bool { return tr[f.spec.Caption] != f.spec.Caption }) {
		return fmt.Errorf("the captions came back untranslated")
	}

	for _, f := range figs {
		f.caption = inLang(lang, f.spec.Caption, figureText(tr[f.spec.Caption], maxCaption))
		f.alt = inLang(lang, f.spec.Alt, figureText(tr[f.spec.Alt], maxAlt))
		if f.spec.Kind == kindPhoto {
			f.caption = bilingual{en: f.caption.en + photoNote.en, zh: f.caption.zh + photoNote.zh}
			continue
		}
		other, err := translateSVG(f.svg, tr)
		if err != nil {
			return fmt.Errorf("diagram %d in %s: %w", f.n, languageName(target), err)
		}
		f.files = map[string][]byte{f.name(lang): f.svg, f.name(target): other}
	}
	return nil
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
	}
	return atts, nil
}

// shownIn returns the attachments a text of dd shows, leaving out the
// files of a language whose translation failed.
func shownIn(atts []Attachment, dd bilingual) []Attachment {
	return slices.DeleteFunc(slices.Clone(atts), func(a Attachment) bool {
		return !strings.Contains(dd.en, "]("+a.Name) && !strings.Contains(dd.zh, "]("+a.Name)
	})
}
