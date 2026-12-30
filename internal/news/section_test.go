// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"fmt"
	"strings"
	"testing"
)

// TestSections checks the order of the topics and of their items, and that
// the summary still points at the items it was written about.
func TestSections(t *testing.T) {
	c := rankConfig() // its topics are Go, then Art
	item := func(id, topic string, outside bool) *scored {
		return &scored{Item: item{ID: id}, Topic: topic, Outside: outside}
	}
	items := []*scored{item("a", "Art", false), item("b", "", false), item("c", "Go", false), item("d", "Was renamed", false), item("e", "Art", false), item("f", "Go", true), item("g", "Go", false)}
	brief := []point{{Text: "one", Items: []int{1, 3}}, {Text: "two", Items: []int{2, 99, 0}}, {Text: "none"}}
	got, points := c.sections(items, brief)
	var out []string
	for _, s := range got {
		for _, p := range s.Items {
			out = append(out, fmt.Sprintf("%s %d%s", s.Name, p.N, p.X.Item.ID))
		}
	}
	if s := strings.Join(out, ", "); s != "Go 1c, Go 2g, Art 3a, Art 4e, Was renamed 5d, Other 6b, Discovery 7f" {
		t.Errorf("sections: %s", s)
	}
	if s := fmt.Sprint(points); s != "[{one [1 3]} {two [6]} {none []}]" {
		t.Errorf("the summary: %s", s)
	}
	if s := fmt.Sprint(brief); s != "[{one [1 3]} {two [2 99 0]} {none []}]" {
		t.Errorf("the edition's own summary was changed: %s", s)
	}
	if got, points := c.sections(nil, nil); len(got) != 0 || len(points) != 0 {
		t.Errorf("an empty list: %v %v", got, points)
	}
}

// TestTopicsOnPage checks that a list has its topics with their places and
// counts, for the owner and for others, and none if all items are of one.
func TestTopicsOnPage(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	s.step(t.Context())
	for _, owner := range []bool{true, false} {
		body := openPage(t, s, "", owner)
		last := -1
		for _, want := range []string{`<nav class="topics"`, `<a href="#topic-1">Go <span class="n">3</span></a>`, `<a href="#topic-2">Art <span class="n">1</span></a>`,
			`id="topic-1"`, `<h2>Go <span class="n">3</span></h2>`, `id="n1"`, `id="n3"`, `id="topic-2"`, `start="4"`, `id="n4"`} {
			at := strings.Index(body, want)
			if at <= last {
				t.Errorf("owner %t: %s is missing or not in its place", owner, want)
			}
			last = max(last, at)
		}
	}
	e := s.edition("2026-12-29")
	e.Items = e.Items[:1]
	s.save("editions/2026-12-29.json", e)
	if body := openPage(t, s, "e/2026-12-29", true); strings.Contains(body, `class="topics"`) || strings.Contains(body, "<h2>Go") || !strings.Contains(body, "<span>Go</span>") {
		t.Error("a list of one topic has a heading for it, or does not name it")
	}
}
