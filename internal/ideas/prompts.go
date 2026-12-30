// Copyright 2025 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"embed"
	"fmt"
	"strings"
	"text/template"
)

// Template names in prompts/.
const (
	promptAugment           = "augment.tmpl"
	promptTitle             = "title.tmpl"
	promptDetectTranslate   = "detect_translate.tmpl"
	promptSlug              = "slug.tmpl"
	promptTranslateTitle    = "translate_title.tmpl"
	promptTranslateContent  = "translate_content.tmpl"
	promptIdeaInput         = "idea_input.tmpl"
	promptReference         = "reference.tmpl"
	promptTranslatePost     = "translate_post.tmpl"
	promptFiguresPlan       = "figures_plan.tmpl"
	promptFiguresInput      = "figures_input.tmpl"
	promptFigureRules       = "figure_rules.tmpl"
	promptFigureDraw        = "figure_draw.tmpl"
	promptFigureInput       = "figure_input.tmpl"
	promptFigureReview      = "figure_review.tmpl"
	promptFigureReviewIn    = "figure_review_input.tmpl"
	promptFigureLabels      = "figure_labels.tmpl"
	promptFigureProofread   = "figure_proofread.tmpl"
	promptFigureProofreadIn = "figure_proofread_input.tmpl"
	promptMotionRules       = "figure_motion_rules.tmpl"
	promptMotion            = "figure_motion.tmpl"
	promptMotionInput       = "figure_motion_input.tmpl"
	promptMotionReview      = "figure_motion_review.tmpl"
	promptMotionReviewIn    = "figure_motion_review_input.tmpl"
	promptFigurePhoto       = "figure_photo.tmpl"
)

//go:embed prompts/*.tmpl
var promptFS embed.FS

// prompts are parsed at startup; a template that does not parse panics.
// missingkey=error makes a missing map key an error instead of "<no value>".
var prompts = template.Must(
	template.New("prompts").Option("missingkey=error").ParseFS(promptFS, "prompts/*.tmpl"),
)

// augmentData is the data for augment.tmpl. Lang is the idea's language, "en"
// or "zh". WebTools is set when the request carries web search and fetch.
type augmentData struct {
	Lang     string
	WebTools bool
}

// languageData names a target language in English, such as "Chinese".
type languageData struct {
	Language string
}

// postData is the data for translate_post.tmpl: the post's language and
// the one it is translated into, by their English names.
type postData struct {
	From     string
	Language string
}

// ideaInputData is the data for idea_input.tmpl.
type ideaInputData struct {
	Title   string
	Content string
}

// referenceData is the data for reference.tmpl: a linked page and its text.
type referenceData struct {
	URL  string
	Text string
}

// planData is the data for figures_plan.tmpl: the English name of the
// deep dive's language, and whether photos can be made.
type planData struct {
	Language string
	Photos   bool
}

// figuresInputData is the data for figures_input.tmpl: the idea with the
// pages it links to, and its deep dive.
type figuresInputData struct {
	Title    string
	Idea     string
	DeepDive string
}

// drawData is the data for figure_draw.tmpl, figure_rules.tmpl,
// figure_review.tmpl and the prompts of keyframes: the English name of
// the labels' language, the width in pixels of the render a review sees,
// whether the figure moves, and whether it is a scene.
type drawData struct {
	Language string
	Width    int
	Motion   bool
	Scene    bool
}

// drawDataFor is the drawData of a figure of the given kind with its
// labels in lang.
func drawDataFor(lang, kind string) drawData {
	return drawData{Language: languageName(lang), Width: reviewWidth, Motion: kind == kindMotion, Scene: kind == kindScene}
}

// figureInputData is the data for figure_input.tmpl and
// figure_review_input.tmpl: a figure of the plan as JSON, the deep dive
// it goes into, and the drawing to review.
type figureInputData struct {
	Figure   string
	DeepDive string
	SVG      string
}

// proofreadInputData is the data for figure_proofread_input.tmpl: a
// figure of the plan as JSON, its translated drawing with its labels
// marked, and the labels as JSON.
type proofreadInputData struct {
	Figure string
	SVG    string
	Labels string
}

// motionInputData is the data for figure_motion_input.tmpl and
// figure_motion_review_input.tmpl: a figure of the plan as JSON, its
// drawing, the elements keyframes may change, and for a review the
// keyframes, the problems found in them and the frames rendered.
type motionInputData struct {
	Figure   string
	SVG      string
	IDs      string
	Motion   string
	Problems string
	Frames   string
}

// renderPrompt executes the named template. It drops only the newline that
// ends the template file: idea_input.tmpl and reference.tmpl end with user
// content, whose trailing blank lines must survive.
func renderPrompt(name string, data any) (string, error) {
	var b strings.Builder
	if err := prompts.ExecuteTemplate(&b, name, data); err != nil {
		return "", fmt.Errorf("render prompt %s: %w", name, err)
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

// languageName returns the English name of a language code.
func languageName(code string) string {
	if code == "zh" {
		return "Chinese"
	}
	return "English"
}
