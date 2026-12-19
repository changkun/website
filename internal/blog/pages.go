// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package blog

import (
	"log"
	"path/filepath"
)

// Pages reads the pages of the checkout at dir and renders those keep
// accepts, newest first, as the blog serves them: drafts are left out,
// and of two pages that want one address the one served is kept. keep
// sees a page as its front matter has it, before its content is
// rendered, so that work apart from serving, such as reading the posts
// aloud, renders only the pages it needs; nil keeps every page. It
// builds nothing the handler serves.
func Pages(dir string, keep func(*Page) bool, l *log.Logger) ([]*Page, error) {
	pages, _, err := load(filepath.Join(dir, "content"), l)
	if err != nil {
		return nil, err
	}
	sortPages(pages)
	seen := make(map[string]bool)
	var out []*Page
	for _, p := range pages {
		if seen[p.Path] {
			continue
		}
		seen[p.Path] = true
		if keep != nil && !keep(p) {
			continue
		}
		if err := render(p, p.body); err != nil {
			l.Printf("blog: %s: %v", p.File, err)
		}
		p.body = nil
		out = append(out, p)
	}
	return out, nil
}

// State is a key that changes whenever the checkout at dir does, as the
// handler tells when to build the blog again.
func State(dir string) (string, error) {
	return stateOf(dir, filepath.Join(dir, "content"))
}
