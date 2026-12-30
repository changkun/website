// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"cmp"
	"slices"
)

// section is what a list has on one topic. An edition keeps its items by
// score; its page has them by topic, so that a reader can go to one.
type section struct {
	Name  string
	Items []placed
}

// placed is an item with its place on the page, from 1.
type placed struct {
	N int
	X *scored
}

// The sections of what belongs to none of the topics: discovery has the items
// that are on the list for that reason, otherTopics those of a source whose
// every post is shown.
const (
	otherTopics = "Other"
	discovery   = "Discovery"
)

// sections divides the items by topic and returns the summary with the
// places that they then have. The topics come in the order of the settings,
// so each is found where it was the day before; after them come topics that
// were renamed or removed since the list was made, what belongs to none, and
// discovery.
// Within a topic the best item is first.
func (c *Config) sections(items []*scored, brief []point) ([]section, []point) {
	var out []section
	for _, x := range items {
		name := x.Topic
		if x.Outside {
			name = discovery
		} else if name == "" {
			name = otherTopics
		}
		i := slices.IndexFunc(out, func(s section) bool { return s.Name == name })
		if i < 0 {
			i = len(out)
			out = append(out, section{Name: name})
		}
		out[i].Items = append(out[i].Items, placed{X: x})
	}
	order := func(s section) int {
		switch s.Name {
		case otherTopics:
			return len(c.Topics) + 1
		case discovery:
			return len(c.Topics) + 2
		}
		if i := slices.IndexFunc(c.Topics, func(t *Topic) bool { return t.Name == s.Name }); i >= 0 {
			return i
		}
		return len(c.Topics)
	}
	slices.SortStableFunc(out, func(a, b section) int { return cmp.Compare(order(a), order(b)) })

	n, place := 0, map[*scored]int{}
	for _, s := range out {
		for i := range s.Items {
			n++
			s.Items[i].N, place[s.Items[i].X] = n, n
		}
	}
	points := make([]point, len(brief))
	for i, p := range brief {
		points[i].Text = p.Text
		for _, at := range p.Items {
			if at >= 1 && at <= len(items) {
				points[i].Items = append(points[i].Items, place[items[at-1]])
			}
		}
		slices.Sort(points[i].Items)
	}
	return out, points
}
