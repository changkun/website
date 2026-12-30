// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// rankConfig has two topics and three sources, a, b and c.
func rankConfig() *Config {
	c := defaultConfig()
	c.Topics = []*Topic{{ID: "go", Name: "Go", About: "golang, compiler", Weight: 1}, {ID: "art", Name: "Art", About: "painting, 绘画", Weight: 0.5}}
	c.Sources, c.Block = nil, []string{"sponsored"}
	for _, n := range []string{"a", "b", "c"} {
		c.Sources = append(c.Sources, &Source{Name: n, URL: "https://" + n + ".example/feed", Kind: kindFeed, Trust: 0.5})
	}
	c.Daily = Edition{At: "06:30", Size: 5, PerSource: 2, Outside: 1}
	c.Weekly.Media = 0
	if err := c.check(); err != nil {
		panic(err)
	}
	return c
}

// thing is an item of source n in rankConfig, rated by the model.
func thing(c *Config, id string, n int, topic string, relevance, depth float64, hours int) *item {
	at := testNow.Add(-time.Duration(hours) * time.Hour)
	return &item{ID: id, Title: "Item " + id, URL: "https://x.example/" + id, Time: at, Found: at, Media: media{Kind: mediaArticle},
		Seen: []sighting{{Source: c.Sources[n].ID, Points: none}}, Label: &label{Asked: c.asked(), Topic: topic, Relevance: relevance, Depth: depth, From: fromFeed}}
}

func ids(xs []*scored) string {
	var out []string
	for _, x := range xs {
		out = append(out, x.Item.ID)
	}
	return strings.Join(out, " ")
}

func reasonOf(xs []*scored, id string) string {
	for _, x := range xs {
		if x.Item.ID == id {
			return x.Reason
		}
	}
	return "not there"
}

func TestRank(t *testing.T) {
	daily := func(c *Config) ranking {
		return ranking{cfg: c, shape: c.Daily, from: testNow.Add(-30 * 24 * time.Hour), to: testNow}
	}

	t.Run("order, limits and reasons", func(t *testing.T) {
		c := rankConfig()
		sponsored := thing(c, "ad", 1, "go", 1, 1, 1)
		sponsored.Title = "Sponsored: buy Go"
		off := thing(c, "off", 2, "go", 1, 1, 1)
		c.Sources[2].Off = true
		items := []*item{
			thing(c, "a1", 0, "go", 1, 0.9, 1), thing(c, "a2", 0, "go", 1, 0.8, 1), thing(c, "a3", 0, "go", 1, 0.7, 1),
			thing(c, "b1", 1, "art", 1, 0.9, 1),     // the topic counts half
			thing(c, "weak", 1, "art", 0.5, 0.9, 1), // 0.5 × 0.5 is below the least
			thing(c, "deep", 1, "", 0, 0.95, 1),     // outside, and worth a look
			thing(c, "shallow", 1, "", 0, 0.2, 1),   // outside, and not
			thing(c, "seen", 1, "go", 1, 1, 1), sponsored, off,
			thing(c, "old", 1, "go", 1, 1, 24*31),
		}
		r := daily(c)
		r.shown = map[string]string{"seen": "2026-12-28"}
		picked, dropped := rank(r, items, nil)
		if got := ids(picked); got != "a1 a2 b1 deep" {
			t.Errorf("picked %q", got)
		}
		if !picked[3].Outside {
			t.Error("the item from outside is not marked")
		}
		for id, want := range map[string]string{"a3": "a has its 2 already", "weak": "Art counts too little", "shallow": "outside your topics", "seen": "in the edition of 2026-12-28", "ad": "the title has “sponsored”", "off": "not there", "old": "not there"} {
			if got := reasonOf(dropped, id); got != want {
				t.Errorf("%s: %q, want %q", id, got, want)
			}
		}
	})

	t.Run("age counts in the daily, not in the weekly", func(t *testing.T) {
		c := rankConfig()
		items := []*item{thing(c, "new", 0, "go", 0.8, 0.5, 1), thing(c, "older", 1, "go", 0.8, 0.6, 6*24)}
		r := daily(c)
		if picked, _ := rank(r, items, nil); ids(picked) != "new older" {
			t.Errorf("daily: %q", ids(picked))
		}
		r.weekly = true
		if picked, _ := rank(r, items, nil); ids(picked) != "older new" {
			t.Errorf("weekly: %q", ids(picked))
		}
	})

	t.Run("places are kept", func(t *testing.T) {
		c := rankConfig()
		c.Daily.Size, c.Daily.Outside = 4, 0
		song := thing(c, "song", 1, "go", 0.7, 0.3, 1)
		song.Media.Kind = mediaAudio
		film := thing(c, "film", 1, "art", 0.1, 0.1, 1) // not in the topics
		film.Media.Kind = mediaVideo
		comic := thing(c, "comic", 2, "", 0, 0, 1)
		items := []*item{song, film, comic}
		for i := range 4 {
			items = append(items, thing(c, fmt.Sprint("text", i), i%2, "go", 1, 0.9, i))
		}
		c.Daily.PerSource = 4
		if picked, _ := rank(daily(c), items, nil); ids(picked) != "text0 text1 text2 text3" {
			t.Errorf("no place kept: %q", ids(picked))
		}
		c.Daily.Media, c.Sources[2].Always = 2, true
		if picked, _ := rank(daily(c), items, nil); ids(picked) != "text0 text1 song comic" {
			t.Errorf("places kept: %q", ids(picked))
		}
		two, three := thing(c, "film2", 0, "go", 0.9, 0.5, 1), thing(c, "film3", 0, "go", 0.9, 0.4, 1)
		two.Media.Kind, three.Media.Kind = mediaVideo, mediaVideo
		c.Sources[2].Always = false
		if picked, _ := rank(daily(c), append(items, two, three), nil); !strings.Contains(ids(picked), "song") || !strings.Contains(ids(picked), "film2") {
			t.Errorf("one source took the places of the others: %q", ids(picked))
		}
		c.Sources[2].Always = true
		if picked, _ := rank(daily(c), append(items, thing(c, "oldcomic", 2, "", 0, 0, 24*9)), nil); strings.Contains(ids(picked), "oldcomic") {
			t.Errorf("a post from before the source was added: %q", ids(picked))
		}
		c.Kinds.Audio = 0
		picked, dropped := rank(daily(c), items, nil)
		if ids(picked) != "text0 text1 text2 comic" || reasonOf(dropped, "song") != "its kind is off" {
			t.Errorf("without audio: %q, %s", ids(picked), reasonOf(dropped, "song"))
		}
	})

	t.Run("discovery", func(t *testing.T) {
		c := rankConfig()
		c.Daily.Size, c.Daily.Outside = 8, 3
		c.Sources = append(c.Sources, &Source{Name: "d", URL: "https://d.example/feed", Kind: kindFeed, Trust: 0.5})
		c.check()
		c.Sources[1].Discover, c.Sources[2].Discover = true, true
		byWords := func(id string, n int, title string) *item {
			it := thing(c, id, n, "", 0, 0, 1)
			it.Label, it.Title = nil, title
			return it
		}
		items := []*item{
			thing(c, "in1", 0, "go", 1, 0.9, 1), thing(c, "in2", 1, "go", 1, 0.9, 1),
			thing(c, "b1", 1, "", 0, 0.9, 1), thing(c, "b2", 1, "art", 0.2, 0.8, 1), // fits a topic too little
			thing(c, "c1", 2, "", 0, 0.3, 1), thing(c, "ad", 2, "", 0, 0.1, 1),
			thing(c, "d1", 3, "", 0, 0.5, 1), thing(c, "d2", 3, "", 0, 0.7, 1),
		}
		picked, dropped := rank(daily(c), items, nil)
		if got := ids(picked); got != "in1 in2 b1 d2 c1" {
			t.Errorf("one of each source, the best first: %q", got)
		}
		for _, x := range picked {
			sum, all := 0.0, 0.0
			for _, p := range x.Parts {
				sum, all = sum+p.Value*p.Weight, all+p.Weight
				if x.Outside && p.Name == "relevance" {
					t.Errorf("%s: relevance counts for discovery", x.Item.ID)
				}
			}
			if d := x.Score - 100*sum*x.Fresh; d > 0.001 || d < -0.001 || all < 0.999 || all > 1.001 {
				t.Errorf("%s: the score %f is not the sum of %+v", x.Item.ID, x.Score, x.Parts)
			}
		}
		for id, want := range map[string]string{"b2": "outside your topics", "ad": "outside your topics", "d1": "outside your topics"} {
			if got := reasonOf(dropped, id); got != want {
				t.Errorf("%s: %q, want %q", id, got, want)
			}
		}

		// b had a place yesterday, so it waits behind the others.
		r := daily(c)
		r.turns = map[string]time.Time{c.Sources[1].ID: testNow.Add(-24 * time.Hour)}
		if picked, _ := rank(r, items, nil); ids(picked) != "in1 in2 d2 c1 b1" {
			t.Errorf("a source that had its turn: %q", ids(picked))
		}

		// Without a model a source for discovery needs no votes, and only a
		// word in the title makes its item one of a topic.
		passing, title := byWords("passing", 1, "Birds of the north"), byWords("title", 2, "A compiler from 1957")
		passing.Text = "They sing like a compiler."
		other := byWords("other", 0, "Fish of the south")
		picked, dropped = rank(daily(c), []*item{passing, title, other}, nil)
		if ids(picked) != "title passing" || picked[0].Outside || !picked[1].Outside || reasonOf(dropped, "other") != "outside your topics" {
			t.Errorf("by words: %q, %+v", ids(picked), dropped)
		}
	})

	t.Run("the weights decide", func(t *testing.T) {
		c := rankConfig()
		items := []*item{thing(c, "fits", 0, "go", 1, 0.3, 1), thing(c, "deep", 1, "go", 0.4, 1, 1)}
		c.Weights = Weights{Relevance: 100}
		if picked, _ := rank(daily(c), items, nil); ids(picked) != "fits deep" {
			t.Errorf("by relevance: %q", ids(picked))
		}
		c.Weights = Weights{Depth: 100}
		if picked, _ := rank(daily(c), items, nil); ids(picked) != "deep fits" {
			t.Errorf("by depth: %q", ids(picked))
		}
		c.Topics[0].Weight = 0
		if picked, _ := rank(daily(c), items, nil); len(picked) > 0 {
			t.Errorf("a topic of weight 0 is shown: %q", ids(picked))
		}
	})

	t.Run("votes count within their own source", func(t *testing.T) {
		c := rankConfig()
		var items []*item
		for i := range 12 {
			big, small := thing(c, fmt.Sprintf("big%02d", i), 0, "go", 1, 0.5, 1), thing(c, fmt.Sprintf("small%02d", i), 1, "go", 1, 0.5, 1)
			big.Seen[0].Points, small.Seen[0].Points = 100*(i+1), i+1
			items = append(items, big, small)
		}
		got := crowds(items)
		if got["big11"] != 1 || got["small11"] != 1 || got["big00"] != 0 || got["small00"] != 0 {
			t.Errorf("crowds = %v", got)
		}
	})

	t.Run("a score is the sum of its parts", func(t *testing.T) {
		c := rankConfig()
		picked, _ := rank(daily(c), []*item{thing(c, "x", 0, "go", 0.8, 0.6, 30)}, nil)
		x, sum, all := picked[0], 0.0, 0.0
		for _, p := range x.Parts {
			sum += p.Value * p.Weight
			all += p.Weight
		}
		if d := x.Score - 100*sum*x.Fresh; d > 0.001 || d < -0.001 || all < 0.999 || all > 1.001 || len(x.Parts) != 3 {
			t.Errorf("score %f, parts %+v, fresh %f", x.Score, x.Parts, x.Fresh)
		}
	})
}

func TestLabelByWords(t *testing.T) {
	c := rankConfig()
	for title, want := range map[string]string{"A new golang release": "go", "Good news for all": "", "Goals": "", "一种新的绘画方法": "art", "Compilers and paintings": "go"} {
		if got := labelByWords(c.Topics, "", &item{Title: title}); got.Topic != want || got.Depth != none {
			t.Errorf("%q: %+v, want topic %q", title, got, want)
		}
	}
}

// TestAdd joins what several sources say about one item.
func TestAdd(t *testing.T) {
	c := rankConfig()
	s := testService(t, &fakeWeb{}, c)
	at := testNow.Add(-2 * time.Hour)
	s.add(c.Sources[0], []entry{{Title: "How the new scheduler of Go works", URL: "https://go.example/sched?utm_source=x", Time: at, Points: none}}, true, testNow)
	s.add(c.Sources[1], []entry{{Title: "The Go scheduler", URL: "http://www.go.example/sched/", Time: at, Points: 12, Discuss: "https://b.example/1", Media: media{Image: "https://go.example/i.png"}}}, true, testNow)
	s.add(c.Sources[2], []entry{{Title: "How the New Scheduler of Go works!", URL: "https://copy.example/9", Time: at, Points: none}}, true, testNow)
	if len(s.items) != 1 {
		t.Fatalf("%d items, want 1", len(s.items))
	}
	for _, it := range s.items {
		if len(it.Seen) != 3 || it.Seen[1].Points != 12 || it.Media.Image == "" {
			t.Errorf("got %+v", it)
		}
	}
	s.add(c.Sources[0], []entry{{Title: "Ancient", URL: "https://go.example/old", Time: testNow.AddDate(0, -3, 0)}, {Title: "From the future", URL: "https://go.example/f", Time: testNow.AddDate(1, 0, 0)}}, false, testNow)
	if len(s.items) != 2 || s.items[hash("go.example/f")].Time.After(testNow) {
		t.Errorf("old or future items are kept as they are: %d", len(s.items))
	}
}

// TestPace is what a source's half-life follows.
func TestPace(t *testing.T) {
	var day, spread []entry
	for i := range 50 {
		day = append(day, entry{Time: testNow})
		spread = append(spread, entry{Time: testNow.AddDate(0, 0, -7*i)})
	}
	if d, _ := pace(day, testNow); d != 1.0/50 {
		t.Errorf("50 on one day: one in %f days", d)
	}
	var dates []entry // ten a day, dated without a time
	for i := range 50 {
		dates = append(dates, entry{Time: testNow.AddDate(0, 0, -i/10)})
	}
	if d, _ := pace(dates, testNow); d != 4.0/49 {
		t.Errorf("ten a day: one in %f days", d)
	}
	if d, last := pace(spread, testNow); d != 7 || !last.Equal(testNow) {
		t.Errorf("weekly: %f, %v", d, last)
	}
	var talks []entry
	for i := range 15 {
		talks = append(talks, entry{Time: testNow.AddDate(0, 0, -80).Add(-time.Duration(i) * time.Minute)})
	}
	if d, _ := pace(talks, testNow); d < 10 || d > 10.1 {
		t.Errorf("the talks of a conference, all of one day 80 days ago: one in %f days", d)
	}
	if got := halfLife(&Source{}, &sourceState{Every: 30}); got != 14 {
		t.Errorf("half-life of a monthly source = %f", got)
	}
	if got := halfLife(&Source{HalfLife: 3}, &sourceState{Every: 30}); got != 3 {
		t.Errorf("a half-life that is set = %f", got)
	}
}

func TestConfig(t *testing.T) {
	c := defaultConfig()
	if err := c.check(); err != nil {
		t.Fatal(err)
	}
	if again := c.clone(); hash(string(again.encode())) != hash(string(c.encode())) {
		t.Error("the settings change when they are written and read")
	}
	got, err := parseConfig([]byte("sources:\n  - url: https://a.example\n  - url: 机器之心\n    trust: 0.2\n"))
	if err != nil || len(got.Sources) != 2 || got.Sources[0].Trust != defaultTrust || got.Sources[1].Trust != 0.2 || got.Daily.Size != c.Daily.Size {
		t.Errorf("sources with only a url: %+v, %v", got, err)
	}
	for body, want := range map[string]string{
		"dialy: {size: 3}":                 "dialy",
		"timezone: Mars/Base":              "time zone",
		"daily: {at: '25:00', size: 5}":    "daily.at",
		"language: fr":                     "language",
		"weights: {relevance: -1}":         "weights",
		"topics: [{name: A, weight: 2}]":   "weight of A",
		"sources: [{url: x, kind: fax}]":   "unknown kind",
		"sources: [{url: x}, {url: x}]":    "listed twice",
		"sources: [{url: x, trsut: 1}]":    "trsut",
		"kinds: {video: 2}":                "kinds",
		"weekly: {day: someday, size: 5}":  "weekly.day",
		"daily: {at: '06:00', size: 0}":    "size",
		"sources: [{url: x, trust: .nan}]": "trust",
	} {
		if _, err := parseConfig([]byte(body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want an error about %q", body, err, want)
		}
	}
}

// TestAdvice checks that votes only suggest, and only when they agree.
func TestAdvice(t *testing.T) {
	c := rankConfig()
	marks := map[string]*mark{}
	vote := func(id, topic string, src, n int) {
		marks[id] = &mark{Vote: n, Item: *thing(c, id, src, topic, 1, 1, 1)}
	}
	vote("1", "art", 0, 1)
	vote("2", "art", 1, 1)
	if got := adviceOf(c, marks); len(got) != 0 {
		t.Errorf("two votes suggest %+v", got)
	}
	vote("3", "art", 2, 1)
	vote("4", "go", 1, -1)
	vote("5", "", 1, -1)
	vote("6", "", 1, -1)
	vote("7", "", 1, -1)
	got := adviceOf(c, marks)
	if len(got) != 2 || got[0].ID != "art" || got[0].To != 0.7 || got[1].Name != "b" || got[1].To != 0.4 {
		t.Errorf("got %+v", got)
	}
	if i := slices.IndexFunc(c.Topics, func(t *Topic) bool { return t.ID == "art" }); c.Topics[i].Weight != 0.5 {
		t.Error("votes changed the settings by themselves")
	}
}
