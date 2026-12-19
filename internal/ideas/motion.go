// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"latere.ai/x/pkg/sanitize"
)

// A figure that moves is a diagram, its base drawing, and keyframes that
// change attributes of the drawing's elements, addressed by id. The base
// drawing is made, checked, reviewed and translated as any diagram, and
// is what feeds, readers without script and the zoom view show. The
// keyframes are data, never code: the model writes them, Go checks them
// against a whitelist and writes them out again, and the blog's own
// script, motion.js, plays them in the reader's browser. Both languages
// share one keyframes file, fig-N.motion.json, since the Chinese drawing
// is the English one with its labels translated, ids and all.

// A motion is the keyframes file of a figure that moves.
type motion struct {
	// Control is "play", which plays the frames in a loop, with play,
	// pause and step buttons, or "slider", which sets them from a
	// slider the reader drags.
	Control string `json:"control"`
	// Duration is, for play, the seconds a move from one frame to the
	// next takes; Hold the seconds each frame is held.
	Duration float64       `json:"duration,omitempty"`
	Hold     float64       `json:"hold,omitempty"`
	Slider   *motionSlider `json:"slider,omitempty"`
	Frames   []motionFrame `json:"frames"`
}

// A motionSlider is the quantity a reader varies: its name, range, step
// and unit. The frames sit along it at their At.
type motionSlider struct {
	Label motionText `json:"label"`
	Min   float64    `json:"min"`
	Max   float64    `json:"max"`
	Step  float64    `json:"step"`
	Unit  string     `json:"unit,omitempty"`
}

// A motionFrame is one keyframe: where it sits on the slider, its step
// label, and the attributes it sets, by element id. What a frame does not
// set keeps the value the frames before it gave, or the base drawing's.
// Jump lists elements whose settings in this frame take effect at once,
// when the frame's label does, rather than moving there from the frame
// before: what goes to another place instead of travelling, such as a
// highlight that moves to another edge.
type motionFrame struct {
	At    *float64                      `json:"at,omitempty"`
	Label *motionText                   `json:"label,omitempty"`
	Set   map[string]map[string]numText `json:"set"`
	Jump  []string                      `json:"jump,omitempty"`
}

// A motionText is a text shown as text beside a figure that moves, in
// both languages. A model writes it as one string, in the deep dive's
// language, which stands for both until the figure's texts are
// translated.
type motionText struct {
	En string `json:"en"`
	Zh string `json:"zh"`
}

func (t *motionText) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		t.En, t.Zh = s, s
		return nil
	}
	var o struct {
		En string `json:"en"`
		Zh string `json:"zh"`
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return err
	}
	t.En, t.Zh = o.En, o.Zh
	return nil
}

// Limits on keyframes.
const (
	maxMotionBytes   = 64 << 10 // of the file as written
	minMotionFrames  = 2
	maxMotionFrames  = 24
	maxMotionTargets = 40   // elements changed
	maxMotionSets    = 1200 // attributes set, over all frames
	maxMotionValue   = 4096 // bytes of a value
	maxMotionNumber  = 1e6  // magnitude of a number in a value
	maxStepLabel     = 120  // runes
	maxSliderLabel   = 60   // runes
	maxSliderUnit    = 12   // runes
	maxSliderSteps   = 1000
	defaultDuration  = 0.8 // seconds
	defaultHold      = 1.5 // seconds
	minDuration      = 0.2
	maxDuration      = 5
	maxHold          = 10
)

// Kinds of value an attribute of a keyframe takes.
const (
	valueLength     = iota // a number, perhaps negative, with px or %
	valueSize              // a number not below 0, with px or %
	valueOpacity           // a number from 0 to 1
	valueNumbers           // numbers, as points
	valuePath              // path data
	valueTransform         // a list of transform functions
	valuePaint             // a color, none, or url(#id)
	valueDashes            // numbers, or none
	valueVisibility        // visible or hidden
)

// motionAttrs are the attributes a keyframe may set, and their kinds.
var motionAttrs = map[string]int{
	"transform": valueTransform,
	"x":         valueLength, "y": valueLength, "cx": valueLength, "cy": valueLength,
	"x1": valueLength, "y1": valueLength, "x2": valueLength, "y2": valueLength,
	"stroke-dashoffset": valueLength,
	"r":                 valueSize, "rx": valueSize, "ry": valueSize, "width": valueSize, "height": valueSize,
	"stroke-width": valueSize,
	"opacity":      valueOpacity, "fill-opacity": valueOpacity, "stroke-opacity": valueOpacity,
	"points":           valueNumbers,
	"d":                valuePath,
	"fill":             valuePaint,
	"stroke":           valuePaint,
	"stroke-dasharray": valueDashes,
	"visibility":       valueVisibility,
}

const numPattern = `[-+]?(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?`

var (
	motionNumRe     = regexp.MustCompile(numPattern)
	lengthValueRe   = regexp.MustCompile(`^\s*` + numPattern + `(?:px|%)?\s*$`)
	numbersValueRe  = regexp.MustCompile(`^[\d\s,.eE+-]*$`)
	pathValueRe     = regexp.MustCompile(`^[MmZzLlHhVvCcSsQqTtAa\d\s,.eE+-]*$`)
	pathCommandRe   = regexp.MustCompile(`[MmZzLlHhVvCcSsQqTtAa]`)
	transformItemRe = regexp.MustCompile(`^\s*(?:(?:translate|scale|rotate|skewX|skewY|matrix)\s*\(\s*[\d\s,.eE+-]*\)\s*,?\s*)+$`)
	hexColorRe      = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	rgbColorRe      = regexp.MustCompile(`^rgba?\(\s*[\d\s,.%+-]*\)$`)
	namedColorRe    = regexp.MustCompile(`^[a-zA-Z]{3,20}$`)
	localURLRe      = regexp.MustCompile(`^url\(\s*['"]?#([A-Za-z_][\w.:-]*)['"]?\s*\)$`)
)

// parseMotion decodes keyframes from a model's reply.
func parseMotion(reply string) (*motion, error) {
	var m motion
	if err := decodeJSON(reply, &m); err != nil {
		return nil, fmt.Errorf("the keyframes are not JSON: %w", err)
	}
	return &m, nil
}

// svgIndex returns the elements of a sanitized drawing by id, leaving
// out ids that more than one element has, and the root.
func svgIndex(root *svgNode) map[string]*svgNode {
	ids := map[string]*svgNode{}
	twice := map[string]bool{}
	var walk func(n *svgNode)
	walk = func(n *svgNode) {
		if id, ok := n.attr("id"); ok && n != root {
			if _, seen := ids[id]; seen {
				twice[id] = true
			}
			ids[id] = n
		}
		for _, c := range n.children {
			if c.name != "" {
				walk(c)
			}
		}
	}
	walk(root)
	for id := range twice {
		delete(ids, id)
	}
	return ids
}

// checkMotion checks the keyframes m against the base drawing svg, a
// sanitized drawing labelled in lang, and cleans them: it sets the
// defaults, drops what a control does not use, and makes the texts plain,
// with lang's text standing for both languages until they are
// translated. It returns every problem it finds, for the model to
// correct, up to a dozen.
func checkMotion(m *motion, svg []byte, lang string) error {
	root, err := parseSVG(svg)
	if err != nil {
		return err
	}
	ids := svgIndex(root)
	var errs []error
	fail := func(format string, a ...any) bool {
		if len(errs) < 12 {
			errs = append(errs, fmt.Errorf(format, a...))
		}
		return false
	}

	switch m.Control {
	case "play":
		m.Slider = nil
		if m.Duration == 0 {
			m.Duration = defaultDuration
		}
		if m.Hold == 0 {
			m.Hold = defaultHold
		}
		if !(m.Duration >= minDuration && m.Duration <= maxDuration) {
			fail("duration is %v seconds, not from %v to %v", m.Duration, minDuration, maxDuration)
		}
		if !(m.Hold >= 0 && m.Hold <= maxHold) {
			fail("hold is %v seconds, not from 0 to %v", m.Hold, maxHold)
		}
		for i := range m.Frames {
			m.Frames[i].At = nil
		}
	case "slider":
		m.Duration, m.Hold = 0, 0
		s := m.Slider
		if s == nil {
			fail("a slider figure has no slider")
			break
		}
		s.Label = plainMotionText(s.Label, lang, maxSliderLabel)
		s.Unit = motionPlain(s.Unit, maxSliderUnit)
		if s.Label.En == "" {
			fail("the slider has no label")
		}
		if !finite(s.Min, s.Max, s.Step) || !(s.Min < s.Max) || !(s.Step > 0) || (s.Max-s.Min)/s.Step > maxSliderSteps {
			fail("the slider runs from %v to %v in steps of %v: min must be below max, and at most %d steps between them", s.Min, s.Max, s.Step, maxSliderSteps)
		}
		last := math.Inf(-1)
		for i, f := range m.Frames {
			switch {
			case f.At == nil:
				fail("frame %d has no at", i+1)
			case !finite(*f.At) || *f.At < s.Min || *f.At > s.Max:
				fail("frame %d is at %v, outside the slider's %v to %v", i+1, *f.At, s.Min, s.Max)
			case *f.At <= last:
				fail("frame %d is at %v, not after the frame before it", i+1, *f.At)
			default:
				last = *f.At
			}
		}
	default:
		fail("control is %q, not play or slider", m.Control)
	}

	if n := len(m.Frames); n < minMotionFrames || n > maxMotionFrames {
		fail("there are %d frames, not from %d to %d", n, minMotionFrames, maxMotionFrames)
	}
	targets := map[string]bool{}
	sets := 0
	for i := range m.Frames {
		f := &m.Frames[i]
		// A frame that sets nothing, or nothing on an element, is written
		// as an empty set, which motion.js reads as such.
		if f.Set == nil {
			f.Set = map[string]map[string]numText{}
		}
		for id, attrs := range f.Set {
			if attrs == nil {
				delete(f.Set, id)
			}
		}
		if f.Label != nil {
			l := plainMotionText(*f.Label, lang, maxStepLabel)
			f.Label = &l
			if l.En == "" {
				f.Label = nil
			}
		}
		for _, id := range slices.Sorted(maps.Keys(f.Set)) {
			el, ok := ids[id]
			if !ok {
				fail("frame %d sets %q, which is no element of the drawing, or not one alone", i+1, id)
				continue
			}
			targets[id] = true
			for _, attr := range slices.Sorted(maps.Keys(f.Set[id])) {
				sets++
				if err := checkMotionValue(attr, string(f.Set[id][attr]), el, ids); err != nil {
					fail("frame %d, %s: %v", i+1, id, err)
				}
			}
		}
		slices.Sort(f.Jump)
		f.Jump = slices.Compact(f.Jump)
		for _, id := range f.Jump {
			if _, ok := f.Set[id]; !ok {
				fail("frame %d makes %q jump, but sets nothing on it", i+1, id)
			}
		}
		if len(f.Jump) == 0 {
			f.Jump = nil
		}
	}
	if len(targets) > maxMotionTargets {
		fail("the frames change %d elements, more than %d", len(targets), maxMotionTargets)
	}
	if sets > maxMotionSets {
		fail("the frames set %d attributes, more than %d", sets, maxMotionSets)
	}
	if len(errs) == 0 {
		if b, err := json.Marshal(m); err != nil || len(b) > maxMotionBytes {
			fail("the keyframes are %d bytes, more than %d", len(b), maxMotionBytes)
		}
	}
	return errors.Join(errs...)
}

// checkMotionValue returns why v cannot be the value of attr on the
// element el of a drawing whose elements by id are ids, or nil.
func checkMotionValue(attr, v string, el *svgNode, ids map[string]*svgNode) error {
	kind, ok := motionAttrs[attr]
	if !ok {
		return fmt.Errorf("%s is not an attribute keyframes may set", attr)
	}
	if len(v) > maxMotionValue {
		return fmt.Errorf("%s is %d bytes long, more than %d", attr, len(v), maxMotionValue)
	}
	if err := checkValue(attr, v); err != nil {
		return err
	}
	nums := motionNumRe.FindAllString(v, -1)
	if kind == valuePaint {
		nums = nil // the digits of a hex colour, as #1e40af, are no number
	}
	for _, n := range nums {
		x, err := strconv.ParseFloat(n, 64)
		if err != nil || !finite(x) || math.Abs(x) > maxMotionNumber {
			return fmt.Errorf("%s has the number %s, which is not finite or too large", attr, n)
		}
	}
	shape := func(ok bool, what string) error {
		if !ok {
			return fmt.Errorf("%s %q is not %s", attr, v, what)
		}
		return nil
	}
	switch kind {
	case valueLength:
		return shape(lengthValueRe.MatchString(v), "a number")
	case valueSize:
		return shape(lengthValueRe.MatchString(v) && !strings.Contains(v, "-"), "a number not below 0")
	case valueOpacity:
		x, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return shape(err == nil && x >= 0 && x <= 1, "a number from 0 to 1")
	case valueNumbers:
		return shape(numbersValueRe.MatchString(v) && len(nums) > 0 && len(nums)%2 == 0, "pairs of numbers")
	case valueDashes:
		return shape(strings.TrimSpace(v) == "none" || numbersValueRe.MatchString(v) && len(nums) > 0 && !strings.Contains(v, "-"), "numbers not below 0, or none")
	case valueVisibility:
		return shape(v == "visible" || v == "hidden", "visible or hidden")
	case valueTransform:
		return shape(transformItemRe.MatchString(v), "a list of translate, scale, rotate, skewX, skewY or matrix")
	case valuePaint:
		v = strings.TrimSpace(v)
		if m := localURLRe.FindStringSubmatch(v); m != nil {
			if _, ok := ids[m[1]]; !ok {
				return fmt.Errorf("%s names #%s, which is no element of the drawing", attr, m[1])
			}
			return nil
		}
		return shape(v == "none" || hexColorRe.MatchString(v) || rgbColorRe.MatchString(v) || namedColorRe.MatchString(v), "a color, none, or url(#id)")
	case valuePath:
		if !pathValueRe.MatchString(v) {
			return fmt.Errorf("d %q is not path data", v)
		}
		base, ok := el.attr("d")
		if !ok {
			return errors.New("d is set on an element without a d of its own")
		}
		if strings.Join(pathCommandRe.FindAllString(v, -1), "") != strings.Join(pathCommandRe.FindAllString(base, -1), "") ||
			len(nums) != len(motionNumRe.FindAllString(base, -1)) {
			return fmt.Errorf("d %q does not keep the commands and the count of numbers of the element's own d, %q", v, base)
		}
	}
	return nil
}

// finite reports whether every x is a finite number.
func finite(xs ...float64) bool {
	for _, x := range xs {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return false
		}
	}
	return true
}

// motionPlain is s as one line of plain text of at most max runes,
// without control characters.
func motionPlain(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return sanitize.Truncate(strings.Join(strings.Fields(s), " "), max)
}

// plainMotionText is t's text in lang as plain text, standing for both
// languages until it is translated.
func plainMotionText(t motionText, lang string, max int) motionText {
	p := motionPlain(t.in(lang), max)
	return motionText{En: p, Zh: p}
}

// states returns, for each frame of m, the attributes set by it and by
// the frames before it, the last value for each element and attribute:
// what the drawing shows at that frame, over the base drawing.
func (m *motion) states() []map[string]map[string]string {
	out := make([]map[string]map[string]string, len(m.Frames))
	cur := map[string]map[string]string{}
	for i, f := range m.Frames {
		for id, attrs := range f.Set {
			if cur[id] == nil {
				cur[id] = map[string]string{}
			}
			for a, v := range attrs {
				cur[id][a] = strings.TrimSpace(string(v))
			}
		}
		state := make(map[string]map[string]string, len(cur))
		for id, attrs := range cur {
			state[id] = make(map[string]string, len(attrs))
			for a, v := range attrs {
				state[id][a] = v
			}
		}
		out[i] = state
	}
	return out
}

// frameSVG returns the base drawing svg with the attributes of state
// set, checked again as any drawing is.
func frameSVG(svg []byte, state map[string]map[string]string) ([]byte, error) {
	root, err := parseSVG(svg)
	if err != nil {
		return nil, err
	}
	ids := svgIndex(root)
	for id, attrs := range state {
		el, ok := ids[id]
		if !ok {
			return nil, fmt.Errorf("the drawing has no element %q", id)
		}
		for a, v := range attrs {
			el.setAttr(a, v)
		}
	}
	return sanitizeSVG(root.bytes())
}

// sample returns the indices of up to n frames of total, spread evenly,
// the first and the last among them.
func sample(total, n int) []int {
	if total <= n {
		out := make([]int, total)
		for i := range out {
			out[i] = i
		}
		return out
	}
	var out []int
	for i := range n {
		k := int(math.Round(float64(i) * float64(total-1) / float64(n-1)))
		if len(out) == 0 || out[len(out)-1] != k {
			out = append(out, k)
		}
	}
	return out
}

// svgIDs lists the ids of a sanitized drawing that keyframes may set,
// one a line with its element, for the model that writes them.
func svgIDs(svg []byte) (string, error) {
	root, err := parseSVG(svg)
	if err != nil {
		return "", err
	}
	ids := svgIndex(root)
	var lines []string
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		el := ids[id]
		line := id + ": <" + el.name
		for _, a := range el.attrs {
			if _, ok := motionAttrs[a.name]; ok && len(a.value) <= 120 {
				line += " " + a.name + `="` + a.value + `"`
			}
		}
		if rs := runsOf(el); len(rs) > 0 {
			line += "> " + labelKey(rs[0].text)
		} else {
			line += ">"
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "", errors.New("the drawing has no element with an id of its own")
	}
	return strings.Join(lines, "\n"), nil
}

// in returns the text of t in lang.
func (t motionText) in(lang string) string {
	if lang == "zh" {
		return t.Zh
	}
	return t.En
}

// motionInLang returns t, written in lang, with translated as its text in
// the other language.
func motionInLang(lang string, t motionText, translated string, max int) motionText {
	tr := motionPlain(translated, max)
	if lang == "zh" {
		return motionText{En: tr, Zh: t.Zh}
	}
	return motionText{En: t.En, Zh: tr}
}

// Limits of the review of keyframes.
const (
	maxMotionShots = 6   // frames rendered for the review
	motionShotSide = 800 // pixels wide
)

// animate writes the keyframes of f, a figure that moves, over its
// reviewed drawing in lang, and has the model check them, once, from
// renders of its frames. It leaves f.motion nil, and f a still diagram,
// when there is no renderer to check them, when they cannot be written,
// or when they still fail the checks after the review. spec is the
// figure of the plan as JSON.
func (s *Service) animate(ctx context.Context, f *figure, lang, spec string) {
	still := func(format string, a ...any) {
		s.log.Printf("figures: figure %d stays still, %s", f.n, fmt.Sprintf(format, a...))
	}
	if s.render == nil {
		still("no SVG renderer is installed to check its motion")
		return
	}
	ids, err := svgIDs(f.svg)
	if err != nil {
		still("%v", err)
		return
	}
	s.log.Printf("figures: writing the keyframes of figure %d...", f.n)
	reply, err := s.llm.writeMotion(ctx, lang, spec, string(f.svg), ids)
	if err != nil {
		still("writing its keyframes failed: %v", err)
		return
	}

	in := motionInputData{Figure: spec, SVG: string(f.svg), IDs: ids}
	var shots []motionShot
	m, problems := parseMotion(reply)
	if problems == nil {
		problems = checkMotion(m, f.svg, lang)
	}
	if problems == nil {
		shots, problems = s.shootMotion(ctx, f.svg, m, lang)
	}
	if b, err := json.MarshalIndent(m, "", "  "); m != nil && err == nil {
		in.Motion = string(b)
	} else {
		in.Motion = strings.TrimSpace(reply)
	}
	f.motionDraft = []byte(in.Motion)
	if problems != nil {
		in.Problems = problems.Error()
		if png, err := s.render(ctx, f.svg, motionShotSide); err == nil {
			shots = []motionShot{{about: "The drawing, as drawn:", png: png}}
		}
	}
	for i, sh := range shots {
		in.Frames += fmt.Sprintf("Image %d: %s\n", i+1, sh.about)
	}

	s.log.Printf("figures: reviewing the keyframes of figure %d...", f.n)
	reply, err = s.llm.reviewMotion(ctx, lang, in, shots)
	switch {
	case err != nil && problems == nil:
		s.log.Printf("figures: the keyframes of figure %d not reviewed: %v", f.n, err)
		f.motion = m
		return
	case err != nil:
		still("its keyframes failed the checks and their review failed: %v; %v", problems, err)
		return
	case !strings.Contains(reply, "{") && problems == nil:
		f.motion = m // the model found them right
		return
	case !strings.Contains(reply, "{"):
		still("its keyframes failed the checks and the review did not correct them: %v", problems)
		return
	}
	fixed, err := parseMotion(reply)
	if err == nil {
		err = checkMotion(fixed, f.svg, lang)
	}
	if err == nil {
		_, err = s.shootMotion(ctx, f.svg, fixed, lang)
	}
	if err != nil {
		still("its corrected keyframes failed the checks: %v", err)
		return
	}
	s.log.Printf("figures: the keyframes of figure %d corrected", f.n)
	f.motion = fixed
}

// shootMotion renders up to maxMotionShots frames of m over svg, spread
// over all of them, for a review, each with a line that says which frame
// it is and its label in lang. It fails if any frame cannot be drawn.
func (s *Service) shootMotion(ctx context.Context, svg []byte, m *motion, lang string) ([]motionShot, error) {
	states := m.states()
	frames := make([][]byte, len(states))
	for i, st := range states {
		b, err := frameSVG(svg, st)
		if err != nil {
			return nil, fmt.Errorf("frame %d: %w", i+1, err)
		}
		frames[i] = b
	}
	var shots []motionShot
	for _, i := range sample(len(frames), maxMotionShots) {
		png, err := s.render(ctx, frames[i], motionShotSide)
		if err != nil {
			return nil, fmt.Errorf("frame %d does not render: %w", i+1, err)
		}
		about := fmt.Sprintf("frame %d of %d", i+1, len(frames))
		if at := m.Frames[i].At; at != nil {
			about += fmt.Sprintf(", with the slider at %v%s", *at, m.Slider.Unit)
		}
		if l := m.Frames[i].Label; l != nil {
			about += fmt.Sprintf(", labelled %q", l.in(lang))
		}
		shots = append(shots, motionShot{about: about, png: png})
	}
	return shots, nil
}
