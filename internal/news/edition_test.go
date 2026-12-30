// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"latere.ai/x/pkg/luxsdk"
)

// fakeModel is a Lux gateway whose answers a test writes.
type fakeModel struct {
	mu    sync.Mutex
	asked int
	rate  func(q question) string // "" leaves the item out
	brief string                  // "" fails
	spoil string                  // a question with it in its title gets an answer in prose
	down  bool
}

func (f *fakeModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	var req struct {
		System   []luxsdk.Block
		Messages []luxsdk.Message
	}
	json.NewDecoder(r.Body).Decode(&req)
	if f.down {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"down"}}`)
		return
	}
	var qs []question
	json.Unmarshal([]byte(req.Messages[0].Blocks[0].Text), &qs)
	reply := f.brief
	if strings.Contains(req.System[0].Text, "You sort news") {
		var out []string
		for _, q := range qs {
			if f.spoil != "" && strings.Contains(q.Title, f.spoil) {
				out = []string{"I would rather not"}
				break
			}
			if a := f.rate(q); a != "" {
				out = append(out, a)
			}
		}
		reply = "```json\n{\"items\": [" + strings.Join(out, ",") + "]}\n```"
	}
	json.NewEncoder(w).Encode(map[string]any{"role": "assistant", "stop_reason": "end_turn", "blocks": []map[string]string{{"type": "text", "text": reply}}})
}

func (f *fakeModel) model(t *testing.T, s *Service) *model {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &model{lux: luxsdk.New(srv.URL, luxsdk.WithAPIKey("k")), rate: "small", write: "large", log: s.log}
}

func rated(q question, topic string, relevance, depth float64, line string) string {
	b, _ := json.Marshal(map[string]any{"n": q.N, "title": q.Title[:min(9, len(q.Title))], "topic": topic, "relevance": relevance, "depth": depth, "summary": line})
	return string(b)
}

// newsWeb serves the feeds of rankConfig's sources and the pages of their
// items.
func newsWeb() *fakeWeb {
	var pic bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1600, 900))
	img.Set(5, 5, color.White)
	png.Encode(&pic, img)
	return &fakeWeb{pages: map[string]string{
		"a.example/feed":  rss("A", "Golang scheduler notes | https://a.example/1 | 3", "Golang maps | https://a.example/2 | 20", "Cooking rice | https://a.example/3 | 4"),
		"b.example/feed":  rss("B", "Painting in oil | https://b.example/1 | 5", `Compiler talk | https://b.example/2 | 6 | <enclosure url="https://b.example/2.mp3" type="audio/mpeg"/><itunes:duration>40:00</itunes:duration>`),
		"a.example/1":     `<meta property="og:image" content="/1.png"><article><p>` + strings.Repeat("The scheduler runs goroutines. ", 80) + `</p></article>`,
		"a.example/1.png": pic.String(),
	}}
}

// TestTurns checks that a source which had a place for discovery is known to
// have had it, from the lists of the same kind, and only that source.
func TestTurns(t *testing.T) {
	s := testService(t, &fakeWeb{}, rankConfig())
	place := func(id string, weekly bool, days, source int, outside bool) {
		x := &scored{Item: item{ID: id, Seen: []sighting{{Source: s.cfg.Sources[source].ID}}}, Outside: outside}
		s.save("editions/"+id+".json", &edition{ID: id, Weekly: weekly, To: testNow.AddDate(0, 0, -days), Items: []*scored{x}})
	}
	place("2026-12-25", false, 4, 0, true)
	place("2026-12-27", false, 2, 0, true)
	place("2026-12-28", false, 1, 1, false)
	place("2026-W51", true, 7, 2, true)
	r := s.ranking(s.cfg, job{id: "2026-12-29", to: testNow})
	if len(r.turns) != 1 || !r.turns[s.cfg.Sources[0].ID].Equal(testNow.AddDate(0, 0, -2)) {
		t.Errorf("turns: %v", r.turns)
	}
	if got := r.rested(s.cfg.Sources[0].ID); got < 0.37 || got > 0.38 || r.rested(s.cfg.Sources[1].ID) != 1 {
		t.Errorf("rested after two days: %f", got)
	}
}

// TestNextRead checks when a source is read again: in an hour, also while its
// site has trouble, later and later if it is gone, and seldom if it is quiet.
func TestNextRead(t *testing.T) {
	c := rankConfig()
	web := &fakeWeb{codes: map[string]int{"b.example/feed": 503}, pages: map[string]string{
		"a.example/feed": rss("A", "New | https://a.example/1 | 3"),
	}}
	s := testService(t, web, c)
	read := func(n, times int) time.Duration {
		for range times {
			s.fetchOne(t.Context(), c.Sources[n])
		}
		return s.states[c.Sources[n].ID].Next.Sub(testNow)
	}
	if got := read(0, 1); got != time.Hour {
		t.Errorf("a source that answers: %v", got)
	}
	if got := read(1, 4); got != time.Hour {
		t.Errorf("a site with trouble: %v", got)
	}
	if got := read(2, 4); got != 8*time.Hour {
		t.Errorf("a source that is gone: %v", got)
	}
	web.pages["a.example/feed"] = rss("A", "Old | https://a.example/1 | 1700")
	if got := read(0, 1); got != 12*time.Hour {
		t.Errorf("a quiet source: %v", got)
	}
}

// TestStep reads sources, makes both editions, and does not make them twice
// or show an item twice.
func TestStep(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	now := testNow
	s.now = func() time.Time { return now }
	s.step(t.Context())

	e := s.edition("2026-12-29")
	if e == nil || s.edition("2026-W52") == nil {
		t.Fatalf("editions: %v %v", s.editions(false), s.editions(true))
	}
	if len(e.Items) != 4 || e.Items[0].Item.Title != "Golang scheduler notes" || !e.ByWords || len(e.Brief) == 0 || e.Total != 5 || e.Sources != 2 {
		t.Errorf("the edition: %d items, %+v, total %d of %d", len(e.Items), e.Brief, e.Total, e.Sources)
	}
	if m := e.Items[0].Item.Media; m.Minutes == 0 || m.Image != "https://a.example/1.png" {
		t.Errorf("its page was not read: %+v", m)
	}
	if got := reasonOf(e.Dropped, hash("a.example/3")); got != "outside your topics" {
		t.Errorf("rice: %q", got)
	}
	if st := s.states[s.cfg.Sources[2].ID]; st == nil || st.Err == "" || st.Fails != 1 {
		t.Errorf("the source that is gone: %+v", st)
	}
	made := e.Made
	now = now.Add(time.Minute)
	s.step(t.Context())
	if e := s.edition("2026-12-29"); !e.Made.Equal(made) {
		t.Error("the edition was made twice")
	}

	// The next day has only what is new.
	now = now.Add(24 * time.Hour)
	s.web.client.Transport.(*fakeWeb).pages["a.example/feed"] = rss("A", "Golang generics | https://a.example/4 | -20", "Golang scheduler notes | https://a.example/1 | 3")
	s.step(t.Context())
	if e := s.edition("2026-12-30"); e == nil || len(e.Items) != 1 || e.Items[0].Item.URL != "https://a.example/4" {
		t.Errorf("the next day's: %+v", e)
	}

	// What was kept is there after a restart.
	again := &Service{dir: s.dir, owner: s.owner, log: s.log, web: s.web, now: s.now}
	if err := again.load(); err != nil || len(again.items) != len(s.items) || len(again.editions(false)) != 2 {
		t.Errorf("after a restart: %v, %d items", err, len(again.items))
	}
}

// TestStepAsTimePasses has a clock that runs, as reading the sources takes
// time: what the first reading finds belongs in the first edition.
func TestStepAsTimePasses(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	var mu sync.Mutex
	now := testNow
	s.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(time.Second)
		return now
	}
	s.step(t.Context())
	if e := s.edition("2026-12-29"); e == nil || len(e.Items) != 4 {
		t.Errorf("the first edition: %+v", e)
	}
}

// TestStepByModel checks that the model's words are used where they can be,
// and that its mistakes are not.
func TestStepByModel(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	f := &fakeModel{brief: `{"points":[{"text":"The scheduler was\nexplained.","items":[1,99]}]}`, rate: func(q question) string {
		switch {
		case strings.Contains(q.Title, "rice"):
			return rated(q, "go", 7, 0.9, "Rice compiles.") // out of range
		case strings.Contains(q.Title, "maps"):
			return rated(q, "nonsense", 1, 0.5, "Unknown topic.")
		case strings.Contains(q.Title, "oil"):
			return `{"n": ` + fmt.Sprint(q.N) + `, "title": "Another item", "topic": "go", "relevance": 1, "depth": 1, "summary": "Of its neighbour."}`
		}
		return rated(q, "go", 0.8, 0.7, "Said by the model.")
	}}
	s.model = f.model(t, s)
	s.step(t.Context())
	e := s.edition("2026-12-29")
	if e == nil || e.ByWords || len(e.Brief) != 1 || e.Brief[0].Text != "The scheduler was explained." || fmt.Sprint(e.Brief[0].Items) != "[1]" {
		t.Fatalf("the summary: %+v", e)
	}
	got := map[string]label{}
	for _, it := range s.items {
		if it.Label != nil {
			got[it.Title] = *it.Label
		}
	}
	if l := got["Cooking rice"]; l.Relevance != 1 {
		t.Errorf("a relevance of 7 is kept: %+v", l)
	}
	if l := got["Golang maps"]; l.Topic != "" || l.Relevance != 0 {
		t.Errorf("an unknown topic is kept: %+v", l)
	}
	if l, ok := got["Painting in oil"]; ok {
		t.Errorf("the answer about another item is kept: %+v", l)
	}
	if l := got["Golang scheduler notes"]; l.From != fromPage || l.Line != "Said by the model." {
		t.Errorf("the page was not used: %+v", l)
	}
	// The item without an answer is asked about a few times, not for ever.
	for range 6 {
		s.step(t.Context())
	}
	before := f.asked
	s.step(t.Context())
	if f.asked != before {
		t.Error("the model is asked again and again")
	}
}

// TestModelDown checks that a model that fails is asked less and less often,
// that the edition is made without it, and once more when it is back.
func TestModelDown(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	now := testNow
	s.now = func() time.Time { return now }
	f := &fakeModel{down: true, brief: `{"points":[{"text":"Back.","items":[1]}]}`, rate: func(q question) string { return rated(q, "go", 0.8, 0.7, "Said.") }}
	s.model = f.model(t, s)
	s.step(t.Context())
	if e := s.edition("2026-12-29"); e == nil || !e.ByWords || len(e.Items) == 0 || s.failed == "" {
		t.Fatalf("no edition while the model is down: %+v", e)
	}
	before := f.asked
	for range 60 {
		now = now.Add(time.Minute)
		s.step(t.Context())
	}
	if n := f.asked - before; n == 0 || n > 6 {
		t.Errorf("asked %d times in an hour", n)
	}
	f.mu.Lock()
	f.down = false
	f.mu.Unlock()
	now = now.Add(2 * time.Hour)
	s.step(t.Context())
	s.step(t.Context())
	if e := s.edition("2026-12-29"); e.ByWords || e.Brief[0].Text != "Back." || s.failed != "" {
		t.Errorf("not made again: %+v, %q", e.Brief, s.failed)
	}
}

// TestHandWrittenSource checks that a url in config.yaml is enough.
func TestHandWrittenSource(t *testing.T) {
	s := testService(t, findWeb(), nil)
	if err := os.WriteFile(s.path("config.yaml"), []byte("sources:\n  - url: https://space.bilibili.com/123\n  - url: 机器之心\n    name: JQZX\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(s.path("config.yaml"), testNow, testNow)
	s.step(t.Context())
	raw, _ := os.ReadFile(s.path("config.yaml"))
	for _, want := range []string{"url: rsshub:/bilibili/user/video/123", "url: https://wechat2rss.xlab.app/feed/aa.xml", "name: JQZX", "name: 某人"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("config.yaml has no %q:\n%s", want, raw)
		}
	}
	if len(s.items) != 2 {
		t.Errorf("%d items", len(s.items))
	}
}

func TestLastDue(t *testing.T) {
	c := defaultConfig()
	c.Daily.At, c.Weekly.Day, c.Timezone = "06:30", "sunday", "Europe/Berlin"
	for now, want := range map[string]string{
		"2026-12-29T05:29:00Z": "2026-12-28 2026-W52", // 06:29 in Berlin
		"2026-12-29T05:30:00Z": "2026-12-29 2026-W52",
		"2027-01-03T06:00:00Z": "2027-01-03 2026-W53",
		"2026-03-29T04:30:00Z": "2026-03-29 2026-W13", // the clocks went forward
	} {
		at, _ := time.Parse(time.RFC3339, now)
		d, w := lastDue(c, at)
		if got := dayID(d) + " " + weekID(w); got != want {
			t.Errorf("at %s: %s, want %s", now, got, want)
		}
	}
}

// TestShrink checks that pictures are made small and written anew.
func TestShrink(t *testing.T) {
	out, err := shrink([]byte(newsWeb().pages["a.example/1.png"]))
	if err != nil {
		t.Fatal(err)
	}
	conf, err := jpeg.DecodeConfig(bytes.NewReader(out))
	if err != nil || conf.Width != thumbWidth || conf.Height != 405 {
		t.Errorf("got %+v, %v", conf, err)
	}
	var big bytes.Buffer
	png.Encode(&big, image.NewPaletted(image.Rect(0, 0, 5000, 4000), color.Palette{color.White}))
	for name, raw := range map[string]string{"a script": "<svg onload=alert(1)>", "nothing": "", "what takes too much memory": big.String()} {
		if _, err := shrink([]byte(raw)); err == nil {
			t.Errorf("%s was taken for a picture", name)
		}
	}
}

// TestSpoiledReply checks that an item the model answers about without JSON
// costs neither the others their rating nor the model its turn.
func TestSpoiledReply(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	f := &fakeModel{spoil: "rice", brief: `{"points":[{"text":"Said.","items":[1]}]}`, rate: func(q question) string { return rated(q, "go", 0.8, 0.7, "Said.") }}
	s.model = f.model(t, s)
	for range 5 {
		s.step(t.Context())
	}
	for _, it := range s.items {
		if spoiled := strings.Contains(it.Title, "rice"); (it.Label == nil) != spoiled {
			t.Errorf("%s: %+v", it.Title, it.Label)
		}
	}
	if s.failed != "" || !s.hold.IsZero() {
		t.Errorf("the model is held: %q until %v", s.failed, s.hold)
	}
	before := f.asked
	s.step(t.Context())
	if f.asked != before {
		t.Error("the model is asked about it for ever")
	}
}

// TestUnwritable checks that a list that cannot be written is not paid for
// again every minute, that the pages say so, and that it is made later.
func TestUnwritable(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	now := testNow
	s.now = func() time.Time { return now }
	f := &fakeModel{brief: `{"points":[{"text":"Said.","items":[1]}]}`, rate: func(q question) string { return rated(q, "go", 0.8, 0.7, "Said.") }}
	s.model = f.model(t, s)
	if err := os.Remove(s.path("editions")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path("editions"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.step(t.Context())
	before := f.asked
	for range 30 {
		now = now.Add(time.Minute)
		s.step(t.Context())
	}
	if f.asked != before {
		t.Errorf("asked %d times more in half an hour", f.asked-before)
	}
	if w := visit(s.routes(), "GET", "/news/", nil, true); !strings.Contains(w.Body.String(), "cannot be kept") {
		t.Error("the page does not say so")
	}
	os.Remove(s.path("editions"))
	if err := os.Mkdir(s.path("editions"), 0o700); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	s.step(t.Context())
	if s.edition("2026-12-29") == nil || len(s.disk) != 0 {
		t.Errorf("not made later: %v, %v", s.editions(false), s.disk)
	}
}

// TestTimeMoved checks that a later time for the daily list neither makes one
// for a day before the newest, nor keeps the newest from being made again.
func TestTimeMoved(t *testing.T) {
	s := testService(t, newsWeb(), rankConfig())
	now := testNow
	s.now = func() time.Time { return now }
	s.step(t.Context())
	if err := s.change(func(c *Config) error { c.Daily.At = "22:00"; return nil }); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	s.step(t.Context())
	if got := fmt.Sprint(s.editions(false)); got != "[2026-12-29]" {
		t.Errorf("after the time was moved: %s", got)
	}
	visit(s.routes(), "POST", "/news/e/2026-12-29/again", url.Values{}, true)
	s.step(t.Context())
	if e := s.edition("2026-12-29"); !e.Made.Equal(now) {
		t.Errorf("not made again: %v", e.Made)
	}
	now = now.Add(24 * time.Hour)
	s.step(t.Context())
	if got := fmt.Sprint(s.editions(false)); got != "[2026-12-29]" {
		t.Errorf("before the new time: %s", got)
	}
	now = now.Add(13 * time.Hour)
	s.step(t.Context())
	if got := fmt.Sprint(s.editions(false)); got != "[2026-12-30 2026-12-29]" {
		t.Errorf("after the new time: %s", got)
	}
}

// TestBrokenConfig checks that a mistake in config.yaml is never written
// over, and that nothing is read by settings that are not the owner's.
func TestBrokenConfig(t *testing.T) {
	web := newsWeb()
	web.pages["d.example/feed"] = rss("D", "Golang errors | https://d.example/1 | 3")
	s := testService(t, web, rankConfig())
	s.step(t.Context())
	const broken = "sources:\n  - url: https://d.example/feed\n    trsut: 1\n"
	write := func() {
		t.Helper()
		if err := os.WriteFile(s.path("config.yaml"), []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(s.path("config.yaml"), testNow, testNow)
	}
	s.cfg.Sources = append(s.cfg.Sources, &Source{URL: "https://d.example/feed", Trust: 1})
	write()
	if err := s.settleSource(t.Context(), &Source{URL: "https://d.example/feed"}); err == nil {
		t.Error("a source is worked out on top of a mistake")
	}
	if raw, _ := os.ReadFile(s.path("config.yaml")); string(raw) != broken {
		t.Errorf("the owner's edit is gone:\n%s", raw)
	}

	// The next day, after a restart.
	again := &Service{dir: s.dir, owner: s.owner, log: s.log, web: s.web, now: func() time.Time { return testNow.Add(24 * time.Hour) }}
	if err := again.load(); err != nil {
		t.Fatal(err)
	}
	web.asked = nil
	again.step(t.Context())
	if len(web.asked) != 0 || len(again.editions(false)) != 1 {
		t.Errorf("started with a mistake, it reads %v", web.asked)
	}
	if w := visit(again.routes(), "GET", "/news/sources", nil, true); !strings.Contains(w.Body.String(), "nothing is read") || !strings.Contains(w.Body.String(), "trsut") {
		t.Error("the page does not say so")
	}
	if err := os.WriteFile(s.path("config.yaml"), []byte(strings.Replace(broken, "trsut", "trust", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	again.step(t.Context())
	if len(again.editions(false)) != 2 {
		t.Error("the corrected file is not used")
	}
}

// TestWatchedPage checks that the links of a page without dates are new once.
func TestWatchedPage(t *testing.T) {
	links := func(from, to int) string {
		var b strings.Builder
		for i := to; i > from; i-- {
			fmt.Fprintf(&b, `<p><a href="/posts/%d">Golang and the number %d in long form</a></p>`, i, i+100)
		}
		return "<main>" + b.String() + "</main>"
	}
	web := &fakeWeb{pages: map[string]string{"p.example/": links(0, 60)}}
	c := rankConfig()
	c.Sources = []*Source{{Name: "P", Kind: kindPage, URL: "https://p.example/", Trust: 1}}
	s := testService(t, web, c)
	now := testNow
	s.now = func() time.Time { return now }
	s.step(t.Context())
	fresh := func() (n int) {
		for _, it := range s.items {
			if it.Found.Equal(now) {
				n++
			}
		}
		return n
	}
	if len(s.items) != 60 || fresh() != 1 {
		t.Fatalf("at first: %d items, %d new", len(s.items), fresh())
	}
	if e := s.edition("2026-12-29"); e == nil || e.Total < len(e.Items) {
		t.Errorf("the list has more than was considered: %+v", e)
	}
	for range 50 {
		now = now.Add(24 * time.Hour)
		s.step(t.Context())
		if fresh() != 0 {
			t.Fatalf("%v: %d old links are new", now, fresh())
		}
	}
	web.pages["p.example/"] = links(30, 61)
	now = now.Add(24 * time.Hour)
	s.step(t.Context())
	if len(s.items) != 31 || fresh() != 1 {
		t.Errorf("after a post: %d items, %d new", len(s.items), fresh())
	}
}
