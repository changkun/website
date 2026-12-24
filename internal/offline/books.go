// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package offline

import (
	"path"
	"strings"
)

// way are the copies kept with the first book a reader saves: the books page
// and the homepage, so that a reader without a connection finds the book from
// where they usually come in. Their files are the embedded site's.
var way = []struct {
	id, scope string
	files     []string // files and folders of the site
}{
	{id: "books", scope: "/books/", files: []string{"books"}},
	{id: "home", scope: "/", files: []string{"index.html", "logo.png"}},
}

// edition is what a reader saves with one button: one book in one language,
// or in all its languages when it has a single edition.
type edition struct {
	folder string // the book's folder in WWW_DIR
	lang   string // the last part of the copy's ID; empty for a single edition
	start  string // where the edition opens, relative to the folder
	// skip names what in the folder belongs to another edition only. A
	// pattern of path.Match with a trailing slash is for the folders at the
	// top of the book, one without is for the files there.
	skip []string
	// also names folders under what is skipped that this edition shows.
	also []string
}

func (e edition) id() string {
	if e.lang == "" {
		return e.folder
	}
	return e.folder + "." + e.lang
}

// editions are the books of the books page that this server has. A book
// whose editions are folders side by side shares the rest of its folder
// between them; one whose first edition is the folder itself names what the
// second edition does without.
var editions = concat(
	sideBySide("agent-eval"),
	sideBySide("alignbook"),
	sideBySide("consensus-theories"),
	sideBySide("enacted-selves"),
	sideBySide("public-relations"),
	sideBySide("running-a-business"),
	sideBySide("scalable-oversight"),
	sideBySide("structural-limits"),
	sideBySide("unverifiable-world"),
	[]edition{
		{folder: "bobook", lang: "en", start: "en/", skip: []string{"zh/", "*.html"}},
		{folder: "bobook", lang: "zh", start: "zh/", skip: []string{"en/", "*.html"}, also: []string{"en/images/"}},
		{folder: "axiom-of-choice", lang: "zh", skip: []string{"en/"}},
		{folder: "axiom-of-choice", lang: "en", start: "en/", skip: []string{"src/", "*.html"}},
		{folder: "minterp", lang: "en", skip: []string{"zh/"}},
		{folder: "minterp", lang: "zh", start: "zh/", skip: []string{"src/", "*.html"}},
		{folder: "minllm", lang: "en", skip: []string{"zh/"}},
		{folder: "minllm", lang: "zh", start: "zh/", skip: []string{"[0-9]*/", "changelog/", "films/", "interactive/", "*.html"}},
		{folder: "bazel-for-go", lang: "en", skip: []string{"zh/", "zh.*"}},
		{folder: "bazel-for-go", lang: "zh", start: "zh/", skip: []string{"[0-9]*/", "part[0-9]*/", "a-measurements/", "appendix/", "en/", "en.*", "*.html"}},
		{folder: "modern-cpp", lang: "zh", skip: []string{"en/", "en-us/"}},
		{folder: "modern-cpp", lang: "en", start: "en/", skip: []string{"zh-cn/", "*.html"}},
		{folder: "swedish-tutorial"},
		{folder: "german-tutorial"},
	},
)

// sideBySide are the editions of a book that has them in en/ and zh/, and at
// its top only pages that send a reader on to one of them.
func sideBySide(folder string) []edition {
	return []edition{
		{folder: folder, lang: "en", start: "en/", skip: []string{"zh/", "*.html"}},
		{folder: folder, lang: "zh", start: "zh/", skip: []string{"en/", "*.html"}},
	}
}

func concat(lists ...[]edition) []edition {
	var all []edition
	for _, l := range lists {
		all = append(all, l...)
	}
	return all
}

// download reports whether the file at name, a slash-separated path relative
// to the book's folder, is one a page only offers to keep, such as a book as
// a PDF or the film of a chapter as a video. Those are not part of a copy:
// the pages read in full without them, and the films of the books are drawn
// by script on the page, not played from the video.
func download(name string) bool {
	switch path.Ext(name) {
	case ".pdf", ".epub", ".zip":
		return true
	case ".mp4":
		return strings.HasPrefix(name, "films/")
	}
	return false
}

// keeps reports whether the edition's copy holds the file at name, a
// slash-separated path relative to the book's folder.
func (e edition) keeps(name string) bool {
	if download(name) {
		return false
	}
	for _, p := range e.also {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	top, _, nested := strings.Cut(name, "/")
	for _, p := range e.skip {
		dir, isDir := strings.CutSuffix(p, "/")
		if isDir != nested {
			continue
		}
		if ok, _ := path.Match(dir, top); ok {
			return false
		}
	}
	return true
}
