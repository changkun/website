// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the container has no time zones of its own

	"go.yaml.in/yaml/v3"
)

// Config is config.yaml: everything the owner decides. The pages write it,
// and it may be edited by hand while the server runs.
type Config struct {
	Timezone string    `yaml:"timezone"`
	Language string    `yaml:"language"` // of the summaries: en, zh, or auto, each item's own
	Daily    Edition   `yaml:"daily"`
	Weekly   Edition   `yaml:"weekly"`
	Weights  Weights   `yaml:"weights"`
	Kinds    Kinds     `yaml:"kinds"`
	Topics   []*Topic  `yaml:"topics"`
	Block    []string  `yaml:"block"` // a title with one of these is dropped
	Sources  []*Source `yaml:"sources"`
}

// Edition is the shape of the daily or the weekly list.
type Edition struct {
	At        string `yaml:"at,omitempty"`  // daily: when both are made, such as 06:30
	Day       string `yaml:"day,omitempty"` // weekly: the day it is made, such as sunday
	Size      int    `yaml:"size"`
	PerSource int    `yaml:"per_source"` // the most items one source may have
	Outside   int    `yaml:"outside"`    // places for discovery: items from outside the topics
	Media     int    `yaml:"media"`      // places for things to watch, listen to or look at, so that text cannot take them all
}

// Kinds say how much the score of each kind of item counts, from 0, which
// leaves the kind out, to 1.
type Kinds struct {
	Article  float64 `yaml:"article"`
	Video    float64 `yaml:"video"`
	Audio    float64 `yaml:"audio"`
	Paper    float64 `yaml:"paper"`
	Pictures float64 `yaml:"pictures"`
}

// Of returns what a kind counts.
func (k Kinds) Of(kind string) float64 {
	switch kind {
	case mediaVideo:
		return k.Video
	case mediaAudio:
		return k.Audio
	case mediaPaper:
		return k.Paper
	case mediaPictures:
		return k.Pictures
	}
	return k.Article
}

// Weights say how much each part of a score counts. Only their proportions
// matter.
type Weights struct {
	Relevance float64 `yaml:"relevance"`
	Depth     float64 `yaml:"depth"`
	Trust     float64 `yaml:"trust"`
	Crowd     float64 `yaml:"crowd"`
}

// Topic is a subject the owner reads about.
type Topic struct {
	ID     string  `yaml:"id"`
	Name   string  `yaml:"name"`
	About  string  `yaml:"about,omitempty"` // what belongs to it, for the model; without one, words to look for
	Weight float64 `yaml:"weight"`          // 0 to 1
}

// Source is a place items come from. Written by hand it needs only a url;
// the server finds out the rest.
type Source struct {
	ID       string  `yaml:"id,omitempty"`
	Name     string  `yaml:"name,omitempty"`
	URL      string  `yaml:"url"`                 // what is fetched; rsshub:/route goes to RSSHUB_URL
	Site     string  `yaml:"site,omitempty"`      // the page a person would open
	Kind     string  `yaml:"kind,omitempty"`      // see readers; empty until it is found out
	Trust    float64 `yaml:"trust"`               // 0 to 1
	HalfLife int     `yaml:"half_life,omitempty"` // days until an item counts half; 0 goes by how often the source posts
	Always   bool    `yaml:"always,omitempty"`    // every post is wanted, whatever its topic
	Off      bool    `yaml:"off,omitempty"`
	Private  bool    `yaml:"private,omitempty"`  // its items are shown to the owner only
	Discover bool    `yaml:"discover,omitempty"` // its items may have a place for discovery, whatever they are about
}

const defaultTrust = 0.7

// UnmarshalYAML gives a source written without a trust the default one, and
// refuses keys it does not know, which the decoder leaves to this method.
func (s *Source) UnmarshalYAML(n *yaml.Node) error {
	type plain Source
	for i := 0; n.Kind == yaml.MappingNode && i < len(n.Content); i += 2 {
		if k := n.Content[i]; !slices.Contains(sourceKeys, k.Value) {
			return fmt.Errorf("line %d: a source has no %q, only %s", k.Line, k.Value, strings.Join(sourceKeys, ", "))
		}
	}
	p := plain{Trust: defaultTrust}
	if err := n.Decode(&p); err != nil {
		return err
	}
	*s = Source(p)
	return nil
}

var sourceKeys = func() (keys []string) {
	for f := range reflect.TypeFor[Source]().Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		keys = append(keys, name)
	}
	return keys
}()

// defaultConfig is what the first start writes to config.yaml.
func defaultConfig() *Config {
	c := &Config{
		Timezone: "Europe/Berlin",
		Language: "en",
		Daily:    Edition{At: "06:30", Size: 24, PerSource: 4, Outside: 6, Media: 3},
		Weekly:   Edition{Day: "sunday", Size: 18, PerSource: 4, Outside: 4, Media: 3},
		Weights:  Weights{Relevance: 50, Depth: 25, Trust: 15, Crowd: 10},
		Kinds:    Kinds{1, 1, 1, 1, 1},
		Topics: []*Topic{
			{ID: "agents", Name: "Agents and evals", About: "AI agents, agent evaluation, benchmark, harness, tool use, multi-agent, coding agent, 智能体", Weight: 1},
			{ID: "hci", Name: "HCI and human oversight", About: "human-computer interaction, human-AI collaboration, human oversight, user study, alignment, interpretability, 人机交互", Weight: 1},
			{ID: "meta", Name: "Replication and metascience", About: "replication, reproducibility, metascience, peer review, research with LLMs, 可复现", Weight: 1},
			{ID: "systems", Name: "Systems and Go", About: "Go, golang, operating system, kernel, compiler, distributed systems, performance, formal verification, 编译器, 操作系统", Weight: 0.8},
			{ID: "theory", Name: "ML theory and maths", About: "optimization, machine learning theory, mathematics, complexity theory, Bayesian, 数学", Weight: 0.6},
			{ID: "society", Name: "Philosophy and society", About: "philosophy, ethics, social science, economics of AI, 哲学, 社会", Weight: 0.6},
			{ID: "security", Name: "Security", About: "vulnerability, cryptography, supply chain attack, exploit, backdoor, 安全漏洞", Weight: 0.5},
		},
		Block: []string{},
		Sources: []*Source{
			{Name: "Hacker News", Kind: kindHN, URL: hnAPI, Site: "https://news.ycombinator.com/", Trust: 0.5, HalfLife: 1},
			{Name: "Lobsters", Kind: kindLobsters, URL: "https://lobste.rs/newest.json", Site: "https://lobste.rs/", Trust: 0.7, HalfLife: 2},
			{Name: "Hugging Face papers", Kind: kindHF, URL: "https://huggingface.co/api/daily_papers", Site: "https://huggingface.co/papers", Trust: 0.6, HalfLife: 7},
			{Name: "arXiv cs.HC", Kind: kindFeed, URL: arxivAPI("cs.HC"), Site: "https://arxiv.org/list/cs.HC/recent", Trust: 0.6, HalfLife: 7},
			{Name: "LWN", Kind: kindFeed, URL: "https://lwn.net/headlines/rss", Site: "https://lwn.net/", Trust: 0.9},
			{Name: "Go blog", Kind: kindFeed, URL: "https://go.dev/blog/feed.atom", Site: "https://go.dev/blog/", Trust: 1},
			{Name: "Quanta Magazine", Kind: kindFeed, URL: "https://www.quantamagazine.org/feed/", Site: "https://www.quantamagazine.org/", Trust: 0.8},
			{Name: "Stanford Encyclopedia of Philosophy", Kind: kindFeed, URL: "https://plato.stanford.edu/rss/sep.xml", Site: "https://plato.stanford.edu/", Trust: 0.8},
			{Name: "3Blue1Brown", Kind: kindFeed, URL: "https://www.youtube.com/feeds/videos.xml?channel_id=UCYO_jab_esuFRV4b17AJtAw", Site: "https://www.youtube.com/@3blue1brown", Trust: 0.8},
			{Name: "Dwarkesh Podcast", Kind: kindFeed, URL: "https://api.substack.com/feed/podcast/69345.rss", Site: "https://www.dwarkesh.com/podcast", Trust: 0.7},
			{Name: "少数派", Kind: kindFeed, URL: "https://sspai.com/feed", Site: "https://sspai.com/", Trust: 0.6},
			{Name: "阮一峰的网络日志", Kind: kindFeed, URL: "https://www.ruanyifeng.com/blog/atom.xml", Site: "https://www.ruanyifeng.com/blog/", Trust: 0.7},
			{Name: "Solidot", Kind: kindFeed, URL: "https://www.solidot.org/index.rss", Site: "https://www.solidot.org/", Trust: 0.6},
			{Name: "Aeon", Kind: kindFeed, URL: "https://aeon.co/feed.rss", Site: "https://aeon.co/", Trust: 0.8, Discover: true},
			{Name: "Atlas Obscura", Kind: kindFeed, URL: "https://www.atlasobscura.com/feeds/latest", Site: "https://www.atlasobscura.com/", Trust: 0.6, Discover: true},
			{Name: "The Public Domain Review", Kind: kindFeed, URL: "https://publicdomainreview.org/rss.xml", Site: "https://publicdomainreview.org/", Trust: 0.8, Discover: true},
			{Name: "Knowable Magazine", Kind: kindFeed, URL: "https://knowablemagazine.org/rss", Site: "https://knowablemagazine.org/", Trust: 0.8, Discover: true},
		},
	}
	for _, s := range c.Sources {
		s.ID = sourceID(s)
	}
	return c
}

// sourceID names a source by what it fetches, so the same one cannot be
// added twice.
func sourceID(s *Source) string { return hash(s.Kind + " " + s.URL) }

func hash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:12] }

// parseConfig reads and checks a config.yaml.
func parseConfig(raw []byte) (*Config, error) {
	c := defaultConfig()
	c.Topics, c.Sources, c.Block = nil, nil, nil
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true) // a misspelled key is an error, not a setting that does nothing
	if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return c, c.check()
}

var weekdays = map[string]time.Weekday{
	"monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday, "thursday": time.Thursday,
	"friday": time.Friday, "saturday": time.Saturday, "sunday": time.Sunday,
}

var clock = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// check fills in what may be left out and refuses what cannot work.
func (c *Config) check() error {
	if _, err := time.LoadLocation(c.Timezone); err != nil || c.Timezone == "" {
		return fmt.Errorf("timezone: %q is not a time zone such as Europe/Berlin", c.Timezone)
	}
	if !slices.Contains([]string{"en", "zh", "auto"}, c.Language) {
		return fmt.Errorf("language: %q is not en, zh or auto", c.Language)
	}
	if !clock.MatchString(c.Daily.At) {
		return fmt.Errorf("daily.at: %q is not a time such as 06:30", c.Daily.At)
	}
	c.Weekly.Day = strings.ToLower(c.Weekly.Day)
	if _, ok := weekdays[c.Weekly.Day]; !ok {
		return fmt.Errorf("weekly.day: %q is not a day such as sunday", c.Weekly.Day)
	}
	for name, e := range map[string]Edition{"daily": c.Daily, "weekly": c.Weekly} {
		if e.Size < 1 || e.Size > 60 || e.PerSource < 1 || e.PerSource > 60 || e.Outside < 0 || e.Outside > 20 || e.Media < 0 || e.Media > 20 {
			return fmt.Errorf("%s: size and per_source go from 1 to 60, outside and media from 0 to 20", name)
		}
	}
	w := c.Weights
	for _, v := range []float64{w.Relevance, w.Depth, w.Trust, w.Crowd} {
		if !(v >= 0 && v <= 100) {
			return errors.New("weights: each goes from 0 to 100")
		}
	}
	if w.Relevance+w.Depth+w.Trust+w.Crowd == 0 {
		return errors.New("weights: at least one must be above 0")
	}
	for _, v := range []float64{c.Kinds.Article, c.Kinds.Video, c.Kinds.Audio, c.Kinds.Paper, c.Kinds.Pictures} {
		if !(v >= 0 && v <= 1) {
			return errors.New("kinds: each goes from 0 to 1")
		}
	}
	ids := map[string]bool{}
	for i, t := range c.Topics {
		if t == nil || strings.TrimSpace(t.Name) == "" {
			return fmt.Errorf("topics: number %d has no name", i+1)
		}
		if t.ID == "" {
			t.ID = hash(t.Name)[:6]
		}
		if ids[t.ID] {
			return fmt.Errorf("topics: the id %q is used twice", t.ID)
		}
		ids[t.ID] = true
		if !(t.Weight >= 0 && t.Weight <= 1) {
			return fmt.Errorf("topics: the weight of %s goes from 0 to 1", t.Name)
		}
	}
	seen := map[string]bool{}
	for i, s := range c.Sources {
		if s == nil || strings.TrimSpace(s.URL) == "" {
			return fmt.Errorf("sources: number %d has no url", i+1)
		}
		if s.Kind != "" && readers[s.Kind] == nil {
			return fmt.Errorf("sources: %s has the unknown kind %q; leave kind out to have it found", s.URL, s.Kind)
		}
		if !(s.Trust >= 0 && s.Trust <= 1) {
			return fmt.Errorf("sources: the trust of %s goes from 0 to 1", s.URL)
		}
		if s.HalfLife < 0 || s.HalfLife > 365 {
			return fmt.Errorf("sources: the half_life of %s goes from 0 to 365 days", s.URL)
		}
		s.ID = sourceID(s)
		if seen[s.ID] {
			return fmt.Errorf("sources: %s is listed twice", s.URL)
		}
		seen[s.ID] = true
	}
	c.Block = slices.DeleteFunc(c.Block, func(b string) bool { return strings.TrimSpace(b) == "" })
	return nil
}

func (c *Config) encode() []byte {
	var b bytes.Buffer
	b.WriteString("# What /news/ reads and how it ranks. The page writes this file, and comments\n# added here are lost when it does. A new source needs only a url.\n")
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(c); err != nil {
		panic(err) // plain structs always encode
	}
	return b.Bytes()
}

// clone copies c, so a page can change the copy while others read c.
func (c *Config) clone() *Config {
	n, err := parseConfig(c.encode())
	if err != nil {
		panic(err) // c was checked
	}
	return n
}

func (c *Config) topic(id string) *Topic {
	for _, t := range c.Topics {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (c *Config) source(id string) *Source {
	for _, s := range c.Sources {
		if s.ID == id {
			return s
		}
	}
	return nil
}

func (c *Config) location() *time.Location {
	l, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return time.UTC
	}
	return l
}

// asked identifies what the model is asked about an item. Its answer is
// asked for again when this changes, but not when a weight does.
func (c *Config) asked() string {
	var b strings.Builder
	b.WriteString(c.Language)
	for _, t := range c.Topics {
		fmt.Fprintf(&b, "\n%s\t%s\t%s", t.ID, t.Name, t.About)
	}
	return hash(b.String())
}
