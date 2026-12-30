// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
)

// relevant is the least relevance times topic weight with which an item
// counts as one of the owner's topics.
const relevant = 0.3

// maxDropped is how many items an edition remembers leaving out.
const maxDropped = 150

// scored is an item with its place in an edition and how it came about.
type scored struct {
	Item    item     `json:"item"`
	Label   label    `json:"label"`
	Topic   string   `json:"topic,omitempty"`   // the topic's name
	Source  string   `json:"source"`            // the source's name
	Also    []outlet `json:"also,omitempty"`    // where else it is
	Score   float64  `json:"score"`             // 0 to 100
	Parts   []part   `json:"parts"`             // what the score is made of
	Fresh   float64  `json:"fresh"`             // what age leaves of it, 0 to 1
	Kind    float64  `json:"kind"`              // what its kind counts, 0 to 1
	Always  bool     `json:"always,omitempty"`  // its source's posts are all wanted
	Outside bool     `json:"outside,omitempty"` // here for discovery
	Reason  string   `json:"reason,omitempty"`  // why it was left out
	Earlier string   `json:"earlier,omitempty"` // weekly: the daily edition that had it
	from    string   // the source's id
	at      time.Time
	wide    bool    // one of its sources is read for discovery
	pull    float64 // outside the topics: what decides who gets a place
}

// outlet is a source's page about an item, such as a discussion.
type outlet struct {
	Name   string `json:"name"`
	URL    string `json:"url,omitempty"`
	Points int    `json:"points"`
}

// Own reports whether the item's own source has a discussion of it, so its
// name is on the page already.
func (x *scored) Own() bool {
	return slices.ContainsFunc(x.Also, func(o outlet) bool { return o.Name == x.Source && o.URL != "" })
}

// part is one signal of a score.
type part struct {
	Name   string  `json:"name"`
	Value  float64 `json:"value"`  // 0 to 1
	Weight float64 `json:"weight"` // its share of the score, 0 to 1
	Note   string  `json:"note,omitempty"`
}

// ranking is what a list is made from.
type ranking struct {
	cfg    *Config
	shape  Edition
	weekly bool
	from   time.Time // the oldest item considered
	to     time.Time
	shown  map[string]string    // items of earlier editions, and which
	daily  map[string]string    // weekly: items the daily editions had
	turns  map[string]time.Time // when a source last had a place for discovery
	drafts []*Topic             // a preview: topics the model has not rated by yet
}

// leastKept is the lowest score with which an item may take a place that is
// kept for its kind.
const leastKept = 20

// rank decides which items an edition has. It has no memory of what the
// owner opened: only the settings and the items decide.
func rank(r ranking, items []*item, states map[string]*sourceState) (picked, dropped []*scored) {
	crowd := crowds(items)
	var inside, outside []*scored
	for _, it := range items {
		at := it.when()
		if at.Before(r.from) || it.Found.After(r.to) || at.After(r.to) {
			continue
		}
		x := r.score(it, crowd[it.ID], states)
		if x == nil { // of a source that is off or gone
			continue
		}
		switch b := blocked(r.cfg.Block, it.Title); {
		case b != "":
			x.Reason = fmt.Sprintf("the title has “%s”", b)
		case r.shown[it.ID] != "":
			x.Reason = "in the edition of " + r.shown[it.ID]
		case x.Kind == 0:
			x.Reason = "its kind is off"
		case x.Always, x.Topic != "" && x.Label.Relevance*r.cfg.topic(x.Label.Topic).Weight >= relevant:
			inside = append(inside, x)
			continue
		case x.Topic != "" && x.Label.Relevance >= relevant:
			// Turning a topic down must not bring its items back through
			// the places for what is outside the topics.
			x.Reason = x.Topic + " counts too little"
		default:
			x.Reason = "outside your topics"
			_, x.pull = x.free()
			x.pull *= r.rested(x.from)
			outside = append(outside, x)
			continue
		}
		dropped = append(dropped, x)
	}
	byScore := func(a, b *scored) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), b.at.Compare(a.at), cmp.Compare(a.Item.ID, b.Item.ID))
	}
	slices.SortFunc(inside, byScore)
	slices.SortFunc(outside, func(a, b *scored) int { return cmp.Or(cmp.Compare(b.pull, a.pull), byScore(a, b)) })

	// The places that are kept are given first, then the best of the rest
	// take what is left.
	used, in := map[string]int{}, map[*scored]bool{}
	take := func(from []*scored, room int, good func(*scored) bool) {
		for _, x := range from {
			if room > 0 && !in[x] && used[x.from] < r.shape.PerSource && good(x) {
				in[x] = true
				used[x.from]++
				room--
			}
		}
	}
	take(inside, r.shape.Size/2, func(x *scored) bool { return x.Always })
	media := r.shape.Media
	watch := func(x *scored) bool { return x.media() && x.Score >= leastKept }
	for x := range in {
		if watch(x) {
			media--
		}
	}
	// One of each source first, so a channel that posts daily does not take
	// the places of the others.
	media = min(media, r.shape.Size-len(in))
	before := len(in)
	take(inside, media, func(x *scored) bool { return watch(x) && used[x.from] == 0 })
	take(inside, media-(len(in)-before), watch)
	// The same for discovery, or a forum with many votes would have it all.
	room := min(r.shape.Outside, r.shape.Size-len(in)-1)
	before = len(in)
	take(outside, room, func(x *scored) bool { return worthALook(x) && used[x.from] == 0 })
	take(outside, room-(len(in)-before), worthALook)
	take(inside, r.shape.Size-len(in), func(*scored) bool { return true })

	for _, x := range inside {
		switch {
		case in[x]:
			picked = append(picked, x)
			continue
		case used[x.from] >= r.shape.PerSource:
			x.Reason = fmt.Sprintf("%s has its %d already", x.Source, r.shape.PerSource)
		default:
			x.Reason = "below the last place"
		}
		dropped = append(dropped, x)
	}
	for _, x := range outside {
		if in[x] {
			x.Outside, x.Reason = true, ""
			x.Parts, x.Score = x.free()
			picked = append(picked, x)
			continue
		}
		dropped = append(dropped, x)
	}
	slices.SortFunc(dropped, byScore)
	return picked, dropped[:min(maxDropped, len(dropped))]
}

// media reports whether an item is something to watch, listen to or look at.
func (x *scored) media() bool {
	k := x.Item.Media.Kind
	return k == mediaVideo || k == mediaAudio || k == mediaPictures
}

// worthALook reports whether an item from outside the topics may take one of
// the places for discovery: it is deep or, if that is unknown, many people
// voted for it. Of a source that is read for discovery anything will do but
// what the model finds empty.
func worthALook(x *scored) bool {
	least := 0.6
	if x.wide {
		least = 0.2
	}
	for _, p := range x.Parts {
		if p.Name == "depth" {
			return p.Value >= least
		}
	}
	if x.wide {
		return true
	}
	for _, p := range x.Parts {
		if p.Name == "crowd" {
			return p.Value >= 0.9
		}
	}
	return false
}

// free returns the parts of x and its score without relevance. What is from
// outside the topics fits none of them, so that says nothing about it.
func (x *scored) free() ([]part, float64) {
	var out []part
	var sum, all float64
	for _, p := range x.Parts {
		if p.Name != "relevance" {
			out = append(out, p)
			sum += p.Value * p.Weight
			all += p.Weight
		}
	}
	if all == 0 {
		all = 1
	}
	for i := range out {
		out[i].Weight /= all
	}
	return out, 100 * sum / all * x.Fresh * x.Kind
}

// restFor is in how many days a source has half its pull back after it had a
// place for discovery.
const restFor = 3

// rested is what counts of a source's items for discovery, from 0 to 1.
// Right after it had a place that is nothing, so others have their turn.
func (r ranking) rested(source string) float64 {
	last, ok := r.turns[source]
	if !ok {
		return 1
	}
	return 1 - math.Pow(0.5, max(0, r.to.Sub(last).Hours()/24)/restFor)
}

// score rates an item. A signal that is unknown is left out of the sum
// rather than counted as 0, so a blog without votes is not behind a forum.
func (r ranking) score(it *item, crowd float64, states map[string]*sourceState) *scored {
	x := &scored{Item: *it, Fresh: 1, at: it.when()}
	var src *Source
	for _, see := range it.Seen {
		s := r.cfg.source(see.Source)
		if s == nil || s.Off {
			continue
		}
		if src == nil || s.Trust > src.Trust {
			src = s
		}
		x.Always, x.wide = x.Always || s.Always, x.wide || s.Discover
		if see.Discuss != "" || see.Points > 0 {
			x.Also = append(x.Also, outlet{s.Name, see.Discuss, see.Points})
		}
	}
	if src == nil {
		return nil
	}
	x.Source, x.from = src.Name, src.ID
	x.Kind = r.cfg.Kinds.Of(it.Media.Kind)
	// A label given under other topics still says more than words do, until
	// the model has rated the item again.
	if l := it.Label; l != nil && (l.Topic == "" || r.cfg.topic(l.Topic) != nil) {
		x.Label = *it.Label
	} else {
		x.Label = labelByWords(r.cfg.Topics, r.cfg.asked(), it)
		if x.wide && x.Label.Relevance < titleWord {
			// These sources write about anything, and a word in passing does
			// not make a piece on birds one on compilers.
			x.Label.Topic, x.Label.Relevance = "", 0
		}
	}
	weight := 0.0
	if t := r.cfg.topic(x.Label.Topic); t != nil {
		x.Topic, weight = t.Name, t.Weight
	}
	if d := labelByWords(r.drafts, "", it); d.Topic != "" {
		if t := r.cfg.topic(d.Topic); d.Relevance*t.Weight > x.Label.Relevance*weight {
			x.Label.Topic, x.Label.Relevance, x.Topic, weight = t.ID, d.Relevance, t.Name, t.Weight
		}
	}
	w := r.cfg.Weights
	x.Parts = append(x.Parts, part{Name: "relevance", Value: x.Label.Relevance * weight, Weight: w.Relevance, Note: fmt.Sprintf("%.2f × topic weight %.1f", x.Label.Relevance, weight)})
	if x.Label.Depth >= 0 {
		x.Parts = append(x.Parts, part{Name: "depth", Value: x.Label.Depth, Weight: w.Depth})
	}
	x.Parts = append(x.Parts, part{Name: "trust", Value: src.Trust, Weight: w.Trust, Note: src.Name})
	if crowd >= 0 {
		x.Parts = append(x.Parts, part{Name: "crowd", Value: crowd, Weight: w.Crowd, Note: "among its source's own items"})
	}
	var sum, all float64
	for _, p := range x.Parts {
		sum += p.Value * p.Weight
		all += p.Weight
	}
	if all == 0 { // only signals that are unknown here have a weight
		all = 1
	}
	for i := range x.Parts {
		x.Parts[i].Weight /= all
	}
	if !r.weekly {
		x.Fresh = math.Pow(0.5, max(0, r.to.Sub(x.at).Hours()/24)/halfLife(src, states[src.ID]))
	}
	x.Score = 100 * sum / all * x.Fresh * x.Kind
	// A source whose every post is wanted has a past when it is added; only
	// what is new is meant.
	x.Always = x.Always && (r.weekly || r.to.Sub(x.at) < 3*24*time.Hour)
	return x
}

// halfLife is in how many days an item of src counts half. Unless it is set,
// it follows how often the source posts: news ages in days, while an essay
// from someone who writes monthly may wait two weeks.
func halfLife(src *Source, st *sourceState) float64 {
	if src.HalfLife > 0 {
		return float64(src.HalfLife)
	}
	if st == nil || st.Every == 0 {
		return 7
	}
	return min(14, max(2, 3*st.Every))
}

// crowds returns where each item's votes stand among those of its own
// source, from 0 to 1, or none. 300 votes on Hacker News and 30 on Lobsters
// may be the same.
func crowds(items []*item) map[string]float64 {
	points := map[string][]int{}
	for _, it := range items {
		for _, see := range it.Seen {
			if see.Points >= 0 {
				points[see.Source] = append(points[see.Source], see.Points)
			}
		}
	}
	for _, p := range points {
		slices.Sort(p)
	}
	out := make(map[string]float64, len(items))
	for _, it := range items {
		out[it.ID] = none
		for _, see := range it.Seen {
			if p := points[see.Source]; see.Points >= 0 && len(p) >= 10 {
				below, _ := slices.BinarySearch(p, see.Points)
				out[it.ID] = max(out[it.ID], float64(below)/float64(len(p)-1))
			}
		}
		out[it.ID] = min(1, out[it.ID])
	}
	return out
}

func blocked(words []string, title string) string {
	for _, w := range words {
		if hasWord(strings.ToLower(title), strings.ToLower(strings.TrimSpace(w))) {
			return w
		}
	}
	return ""
}

// hasWord reports whether text has word as a word: "go" is not in "good".
// Chinese is not divided into words, so there any place will do.
func hasWord(text, word string) bool {
	if word == "" {
		return false
	}
	edge := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) || isHan(r) }
	for from := 0; ; {
		i := strings.Index(text[from:], word)
		if i < 0 {
			return false
		}
		i += from
		before, after := ' ', ' '
		for _, r := range text[:i] {
			before = r
		}
		for _, r := range text[i+len(word):] {
			after = r
			break
		}
		first, last := []rune(word)[0], []rune(word)[len([]rune(word))-1]
		if (isHan(first) || edge(before)) && (isHan(last) || edge(after) || after == 's') {
			return true
		}
		from = i + len(word)
	}
}

// titleWord is how well an item fits a topic that has a word of its title.
const titleWord = 0.65

// labelByWords rates an item without a model, by the words of the topics.
// It cannot tell how deep an item is, and says so.
func labelByWords(topics []*Topic, asked string, it *item) label {
	title, text := strings.ToLower(it.Title), strings.ToLower(it.Text)
	best := label{Asked: asked, Depth: none, From: fromWords, Line: firstSentences(it.Text, 220)}
	for _, t := range topics {
		miss := 1.0
		for _, w := range strings.FieldsFunc(strings.ToLower(t.Name+","+t.About), func(r rune) bool { return strings.ContainsRune(",，、;；\n", r) }) {
			switch w = strings.TrimSpace(w); {
			case hasWord(title, w):
				miss *= 1 - titleWord
			case hasWord(text, w):
				miss *= 0.65
			}
		}
		if r := 1 - miss; r > best.Relevance+0.001 {
			best.Topic, best.Relevance = t.ID, r
		}
	}
	return best
}

// firstSentences shortens a text to whole sentences of at most max
// characters if it can.
func firstSentences(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	for i := max - 1; i > max/3; i-- {
		if strings.ContainsRune("。！？", r[i]) || strings.ContainsRune(".!?", r[i]) && r[i+1] == ' ' {
			return string(r[:i+1])
		}
	}
	return cut(s, max)
}
