// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package blog

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPagesOfCheckout(t *testing.T) {
	l := log.New(io.Discard, "", 0)
	all, err := Pages("testdata/site", nil, l)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, p := range all {
		paths = append(paths, p.Path)
		if p.Content == "" {
			t.Errorf("%s: not rendered", p.Path)
		}
	}
	// Newest first, without the draft, the tags page or the ideas'
	// introduction.
	if got, want := strings.Join(paths, " "), "/ideas/idea-one/ /posts/a-bundle/ /posts/hello/ /about/"; got != want {
		t.Errorf("pages %s, want %s", got, want)
	}

	var seen []string
	dated, err := Pages("testdata/site", func(p *Page) bool {
		seen = append(seen, p.Path)
		if p.Content != "" {
			t.Errorf("%s: rendered before keep saw it", p.Path)
		}
		return p.Dated() && !p.Date.Before(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	}, l)
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != len(all) {
		t.Errorf("keep saw %d pages, want %d", len(seen), len(all))
	}
	if len(dated) != 1 || dated[0].Path != "/ideas/idea-one/" || dated[0].TitleZh != "想法一" ||
		!strings.Contains(string(dated[0].Content), `class="idea-augmented"`) {
		t.Errorf("kept %+v, want the idea of 2026 rendered", dated)
	}
}

func TestState(t *testing.T) {
	dir := t.TempDir()
	content := filepath.Join(dir, "content", "posts")
	if err := os.MkdirAll(content, 0o755); err != nil {
		t.Fatal(err)
	}
	a, err := State(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(content, "x.md"), []byte("---\ntitle: x\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := State(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Errorf("State did not change with a new file: %q", a)
	}
	if _, err := State(filepath.Join(dir, "missing")); err == nil {
		t.Error("State of a missing checkout did not fail")
	}
}
