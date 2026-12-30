// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"text/template"
	"time"
	"unicode"

	"latere.ai/x/pkg/llmjson"
	"latere.ai/x/pkg/luxsdk"
)

//go:embed prompts/*.tmpl
var promptFS embed.FS

var prompts = template.Must(template.New("").Option("missingkey=error").ParseFS(promptFS, "prompts/*.tmpl"))

// model is the language models behind the Lux gateway: one that rates every
// item, cheaply, and one that writes the summary of an edition.
type model struct {
	lux   *luxsdk.Client
	rate  string
	write string
	log   *log.Logger
}

// newModel configures the models as the blog's editor does. It returns nil
// without LLM_API_KEY.
func newModel(l *log.Logger) *model {
	key := os.Getenv("LLM_API_KEY")
	if key == "" {
		return nil
	}
	return &model{
		lux:   luxsdk.New(cmp.Or(os.Getenv("LLM_BASE_URL"), luxsdk.DefaultBaseURL), luxsdk.WithAPIKey(key)),
		rate:  cmp.Or(os.Getenv("LLM_TITLE_MODEL"), "anthropic/claude-haiku-5.5"),
		write: cmp.Or(os.Getenv("LLM_MODEL"), "anthropic/claude-opus-5.5"),
		log:   l,
	}
}

// promptData is what the templates in prompts/ get.
type promptData struct {
	Topics   []*Topic
	Language string // what to write in
	Weekly   bool
	Pages    bool // the items come with the text of their pages
}

func languageOf(c *Config) string {
	switch c.Language {
	case "zh":
		return "Simplified Chinese (简体中文)"
	case "auto":
		return "the language the item itself is in; where a text covers several items, the language most of them are in"
	}
	return "English"
}

// A request is refused if the key's budget could not pay for the longest
// reply it allows, so each asks for what its reply can need and no more.
const (
	rateTokens  = 16384 // rateAtOnce items took up to 5000
	briefTokens = 1536  // up to 6 points took about 600
)

// ask sends the items to a model as JSON and reads its reply, JSON too, into
// v. The reply takes at most limit tokens.
func (m *model) ask(ctx context.Context, name, prompt string, limit int64, data promptData, items, v any) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	var system strings.Builder
	if err := prompts.ExecuteTemplate(&system, prompt, data); err != nil {
		return err
	}
	user, err := json.Marshal(items)
	if err != nil {
		return err
	}
	res, err := m.lux.Generate(ctx, &luxsdk.Request{
		Model:     name,
		System:    []luxsdk.Block{{Type: luxsdk.BlockText, Text: system.String()}},
		Messages:  []luxsdk.Message{luxsdk.UserText(string(user))},
		MaxTokens: new(limit),
	})
	if err != nil {
		return err
	}
	// What the news costs is these times the gateway's prices.
	m.log.Printf("news: %s, %s: %d tokens in, %d out", name, strings.TrimSuffix(prompt, ".tmpl"), res.Usage.InputTokens, res.Usage.OutputTokens)
	var text strings.Builder
	for _, b := range res.Blocks {
		if b.Type == luxsdk.BlockText {
			text.WriteString(b.Text)
		}
	}
	raw := llmjson.Unfence(text.String())
	if i, j := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}'); i >= 0 && j > i {
		raw = raw[i : j+1]
	}
	if json.Unmarshal([]byte(raw), v) == nil {
		return nil
	}
	if err := json.Unmarshal([]byte(llmjson.Repair(raw)), v); err != nil {
		return fmt.Errorf("%w: %v", errReply, err)
	}
	return nil
}

// errReply says that the model answered, but not in the form it was asked
// for. That is about the items it was given, not about the gateway.
var errReply = errors.New("the reply is not JSON")

// question is an item as the models see it.
type question struct {
	N      int    `json:"n"`
	Title  string `json:"title"`
	Source string `json:"source"`
	Kind   string `json:"kind"`
	Length string `json:"length,omitempty"`
	Topic  string `json:"topic,omitempty"`
	Text   string `json:"text,omitempty"`
}

// answer is what the model says about an item.
type answer struct {
	N         int      `json:"n"`
	Title     string   `json:"title"` // the first words of the item's
	Topic     string   `json:"topic"`
	Relevance *float64 `json:"relevance"`
	Depth     *float64 `json:"depth"`
	Line      string   `json:"summary"`
}

// label checks an answer. The texts it is based on come from anyone, and may
// try to tell the model what to say, so only known topics, numbers in range
// and a short text without line breaks are taken.
func (a answer) label(c *Config, from string) (*label, bool) {
	if a.Relevance == nil || a.Depth == nil {
		return nil, false
	}
	l := &label{Asked: c.asked(), Relevance: clamp(*a.Relevance), Depth: clamp(*a.Depth), Line: cut(clean(a.Line), 420), From: from}
	if c.topic(a.Topic) != nil {
		l.Topic = a.Topic
	} else {
		l.Relevance = 0
	}
	return l, true
}

// about reports whether the answer copied the title of it. A model that rates
// many items at once may give one the answer of its neighbour; such an answer
// is dropped, and the item asked about again.
func (a answer) about(it *item) bool {
	letters := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return unicode.ToLower(r)
			}
			return -1
		}, s)
	}
	said, title := []rune(letters(a.Title)), []rune(letters(it.Title))
	n := min(len(said), len(title), 8)
	return string(said[:n]) == string(title[:n]) && (n > 0 || len(title) == 0)
}

func clamp(v float64) float64 {
	if !(v >= 0) { // also NaN
		return 0
	}
	return min(1, v)
}

const (
	rateAtOnce = 20 // items in one request
	readAtOnce = 5  // items with their pages
	pageText   = 6000
	feedText   = 700
)

// rateItems asks the model about items and returns the labels it gave, by
// the items' ids.
func (m *model) rateItems(ctx context.Context, c *Config, items []*item, texts map[string]string) (map[string]*label, error) {
	size, from := rateAtOnce, fromFeed
	if texts != nil {
		size = readAtOnce
	}
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		out   = map[string]*label{}
		fail  error
		slots = make(chan struct{}, 4)
	)
	var rate func(batch []*item)
	rate = func(batch []*item) {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			qs := make([]question, len(batch))
			for i, it := range batch {
				qs[i] = question{N: i + 1, Title: it.Title, Source: sourceName(c, it), Kind: it.Media.Kind, Length: lengthOf(it.Media), Text: cut(it.Text, feedText)}
				if t := texts[it.ID]; t != "" {
					qs[i].Text = t
				}
			}
			var reply struct {
				Items []answer `json:"items"`
			}
			err := m.ask(ctx, m.rate, "rate.tmpl", rateTokens, promptData{Topics: c.Topics, Language: languageOf(c), Pages: texts != nil}, qs, &reply)
			if errors.Is(err, errReply) {
				// One item can spoil the reply for all, so the others are
				// asked about without it.
				m.log.Printf("news: the model, about %d items: %v", len(batch), err)
				if half := len(batch) / 2; half > 0 {
					rate(batch[:half])
					rate(batch[half:])
				}
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				fail = err
				return
			}
			for _, a := range reply.Items {
				if a.N < 1 || a.N > len(batch) || !a.about(batch[a.N-1]) {
					continue
				}
				it, f := batch[a.N-1], from
				if texts[it.ID] != "" {
					f = fromPage
				}
				if l, ok := a.label(c, f); ok {
					out[it.ID] = l
				}
			}
		})
	}
	for at := 0; at < len(items); at += size {
		rate(items[at:min(at+size, len(items))])
	}
	wg.Wait()
	return out, fail
}

func sourceName(c *Config, it *item) string {
	for _, see := range it.Seen {
		if s := c.source(see.Source); s != nil {
			return s.Name
		}
	}
	return ""
}

func lengthOf(m media) string {
	switch {
	case m.Seconds >= 100*60:
		return fmt.Sprintf("%d h %d min", m.Seconds/3600, m.Seconds/60%60)
	case m.Seconds >= 60:
		return fmt.Sprintf("%d min", (m.Seconds+30)/60)
	case m.Seconds > 0:
		return fmt.Sprintf("%d s", m.Seconds)
	case m.Minutes > 0:
		return fmt.Sprintf("%d min to read", m.Minutes)
	case m.Pictures > 1 && m.Kind == mediaPictures:
		return fmt.Sprintf("%d pictures", m.Pictures)
	}
	return ""
}

// point is one sentence or two of an edition's summary, and the items it is
// about, by their places from 1.
type point struct {
	Text  string `json:"text"`
	Items []int  `json:"items"`
}

// brief writes the summary of an edition.
func (m *model) brief(ctx context.Context, c *Config, weekly bool, items []*scored) ([]point, error) {
	qs := make([]question, len(items))
	for i, x := range items {
		qs[i] = question{N: i + 1, Title: x.Item.Title, Source: x.Source, Kind: x.Item.Media.Kind, Topic: x.Topic, Text: cmp.Or(x.Label.Line, cut(x.Item.Text, 300))}
		if x.Outside { // it may touch a topic
			qs[i].Topic = ""
		}
	}
	var reply struct {
		Points []point `json:"points"`
	}
	if err := m.ask(ctx, m.write, "brief.tmpl", briefTokens, promptData{Topics: c.Topics, Language: languageOf(c), Weekly: weekly}, qs, &reply); err != nil {
		return nil, err
	}
	var out []point
	for _, p := range reply.Points {
		q := point{Text: cut(clean(p.Text), 500)}
		for _, n := range p.Items {
			if n >= 1 && n <= len(items) {
				q.Items = append(q.Items, n)
			}
		}
		if q.Text != "" && len(out) < 7 {
			out = append(out, q)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: the summary is empty", errReply)
	}
	return out, nil
}

// judge asks the model about the items it has not rated yet, or was asked
// about under other topics.
func (s *Service) judge(ctx context.Context, c *Config) {
	if s.model == nil {
		return
	}
	asked, now := c.asked(), s.now()
	s.mu.Lock()
	if now.Before(s.hold) {
		s.mu.Unlock()
		return
	}
	var todo []*item
	for _, it := range s.items {
		if (it.Label == nil || it.Label.Asked != asked) && now.Sub(it.when()) < 14*24*time.Hour && s.tries[asked+it.ID] < maxTries && s.wanted(c, it) {
			cp := *it
			todo = append(todo, &cp)
		}
	}
	s.mu.Unlock()
	if len(todo) == 0 {
		return
	}
	slices.SortFunc(todo, func(a, b *item) int { return cmp.Or(b.when().Compare(a.when()), cmp.Compare(a.ID, b.ID)) })
	todo = todo[:min(len(todo), maxRated)]
	s.say(fmt.Sprintf("Rating %d items", len(todo)))
	labels, err := s.model.rateItems(ctx, c, todo, nil)
	s.mu.Lock()
	for _, it := range todo {
		if err == nil && labels[it.ID] == nil {
			s.tries[asked+it.ID]++
		}
	}
	s.mu.Unlock()
	s.keepLabels(labels, err)
}

const (
	// maxRated is how many items a round rates; the next round, a minute
	// later, goes on with the rest.
	maxRated = 600
	// maxTries is how often an item is sent to a model that answers and
	// leaves it out.
	maxTries = 3
)

// answered notes whether the model answered. After a failure it is asked
// again in a minute, then in two, and so on up to an hour. Once it is back,
// the newest editions made without it are made again, once.
func (s *Service) answered(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if errors.Is(err, errReply) {
		s.log.Printf("news: the model: %v", err)
		return
	}
	if err != nil {
		s.failed = err.Error()
		s.hold = s.now().Add(min(time.Hour, time.Minute<<min(s.fails, 6)))
		s.fails++
		s.log.Printf("news: the model: %v", err)
		return
	}
	if s.fails == 0 {
		return
	}
	s.failed, s.fails, s.hold = "", 0, time.Time{}
	for _, weekly := range []bool{false, true} {
		if ids := s.editions(weekly); len(ids) > 0 && !s.remade[ids[0]] {
			if e := s.edition(ids[0]); e != nil && e.ByWords {
				s.asked[e.ID], s.remade[e.ID] = true, true
			}
		}
	}
}

// wanted reports whether any source that is on has the item, and no blocked
// word is in its title.
func (s *Service) wanted(c *Config, it *item) bool {
	for _, see := range it.Seen {
		if src := c.source(see.Source); src != nil && !src.Off {
			return blocked(c.Block, it.Title) == ""
		}
	}
	return false
}

func (s *Service) keepLabels(labels map[string]*label, err error) {
	s.answered(err)
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, l := range labels {
		if it := s.items[id]; it != nil {
			it.Label = l
		}
	}
	s.save("items.json", s.items)
}
