// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// A FigureTrial is what the figures step makes of an idea already
// published, for a look before it runs on ideas to come.
type FigureTrial struct {
	Markdown string            // the idea's markdown with the figures in its deep dives
	Files    map[string][]byte // the figure files, by their name beside the idea
	Drafts   map[string][]byte // each diagram as first drawn, and keyframes as first written, before their review
}

// TryFigures runs the figures step on md, the markdown of an idea as the
// pipeline commits it, whose deep dive was written in lang and translated
// into the other language. It commits nothing.
//
// The pipeline places the figures in the deep dive before translating it,
// so that the translation places them too. md's deep dive is translated
// already, so TryFigures places each figure in the translation after as
// many blocks as in the source, or at the end if the two do not have as
// many blocks; the rest of both texts stays as it is.
func (s *Service) TryFigures(ctx context.Context, md, lang string) (*FigureTrial, error) {
	if lang != "en" && lang != "zh" {
		return nil, fmt.Errorf("the language is %q, not en or zh", lang)
	}
	other := otherLang(lang)
	title := frontMatter(md, "title")
	if lang == "zh" {
		title = frontMatter(md, "title_zh")
	}
	content, src, err := ideaBlock(md, lang)
	if err != nil {
		return nil, err
	}
	_, translated, err := ideaBlock(md, other)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(src) == "" {
		return nil, fmt.Errorf("the idea has no deep dive in %s", languageName(lang))
	}

	enriched := content + s.references(ctx, content)
	var taken []string
	for _, f := range figureRefRe.FindAllStringSubmatch(md, -1) {
		taken = append(taken, f[1])
	}
	figs := s.figures(ctx, lang, title, enriched, src, taken)
	t := &FigureTrial{Markdown: md, Files: map[string][]byte{}, Drafts: map[string][]byte{}}
	if len(figs) == 0 {
		return t, nil
	}
	placed, pos := placeFigures(src, figs, lang)
	t.Markdown = strings.Replace(t.Markdown, src, placed, 1)
	if strings.TrimSpace(translated) != "" {
		blocks := splitBlocks(translated)
		p := pos
		if len(blocks) != len(splitBlocks(src)) {
			p = make([]int, len(figs))
			for i := range p {
				p[i] = -1
			}
		}
		t.Markdown = strings.Replace(t.Markdown, translated, placeAt(blocks, figs, p, other), 1)
	}
	for _, f := range figs {
		for name, data := range f.files {
			t.Files[name] = data
		}
		if f.draft != nil {
			t.Drafts[f.name(lang)] = f.draft
		}
		if f.motionDraft != nil {
			t.Drafts[f.motionName()] = f.motionDraft
		}
	}
	return t, nil
}

// frontMatter returns the value of key in md's front matter, unquoted.
func frontMatter(md, key string) string {
	front, _, ok := strings.Cut(strings.TrimPrefix(md, "---\n"), "\n---")
	if !ok {
		return ""
	}
	for l := range strings.SplitSeq(front, "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok || strings.TrimSpace(k) != key {
			continue
		}
		v = strings.TrimSpace(v)
		if u, err := strconv.Unquote(v); err == nil {
			return u
		}
		return v
	}
	return ""
}

var augmentedRe = regexp.MustCompile(`(?s)\{\{% augmented %\}\}\n(.*?)\n\{\{% /augmented %\}\}`)

// ideaBlock returns the idea and its deep dive in lang, as buildMarkdown
// writes them: the deep dive without its disclaimer.
func ideaBlock(md, lang string) (content, deepDive string, err error) {
	_, rest, ok := strings.Cut(md, "{{% "+lang+" %}}\n")
	if !ok {
		return "", "", fmt.Errorf("the idea has no %s block", languageName(lang))
	}
	block, _, ok := strings.Cut(rest, "{{% /"+lang+" %}}")
	if !ok {
		return "", "", errors.New("the idea has a block without its end")
	}
	loc := augmentedRe.FindStringSubmatchIndex(block)
	if loc == nil {
		return block, "", nil
	}
	deepDive = block[loc[2]:loc[3]]
	if d := in(disclaimers, lang) + "\n\n"; strings.HasPrefix(deepDive, d) {
		deepDive = deepDive[len(d):]
	}
	return block[:loc[0]], deepDive, nil
}
