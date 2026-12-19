// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// The pauses between two chunks in the joined audio, in milliseconds.
// They are silence of their own, encoded once and put between the clips
// when they are joined, so that changing a pause changes no clip.
const (
	pauseText    = 500  // between two chunks of paragraphs
	pauseHeading = 700  // after a heading
	pauseTitle   = 1000 // after the title
	pauseBreak   = 1000 // before a heading, after a rule, before the deep dive
)

// pause is the silence between chunks a and b, which follows it.
func pause(a, b Chunk) int {
	switch {
	case b.Kind != Text || b.Break:
		return max(pauseBreak, pauseFor(a))
	default:
		return pauseFor(a)
	}
}

func pauseFor(a Chunk) int {
	switch a.Kind {
	case Title:
		return pauseTitle
	case Heading:
		return pauseHeading
	}
	return pauseText
}

// store is the audio folder: the clips, and the joined audio and
// manifest of each page in each language.
type store struct {
	dir string
	enc Encoder

	mu     sync.Mutex
	pauses map[int][]byte // encoded silence, by milliseconds
}

func newStore(dir string, enc Encoder) *store {
	return &store{dir: dir, enc: enc, pauses: make(map[int][]byte)}
}

func (s *store) clip(id string) string { return filepath.Join(s.dir, "clips", id+".mp3") }

// has reports whether the clip id has been made.
func (s *store) has(id string) bool {
	fi, err := os.Stat(s.clip(id))
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// put keeps the clip id. A clip is written once and never changed.
func (s *store) put(id string, mp3 []byte) error {
	if err := os.MkdirAll(filepath.Join(s.dir, "clips"), 0o755); err != nil {
		return err
	}
	return writeFile(s.clip(id), mp3)
}

// writeFile writes data to name through a file beside it that is renamed
// into place, so that a reader finds the old file or the new one, never
// part of one. The temporary name starts with a dot, which Handler never
// serves.
func writeFile(name string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return err
	}
	if err := os.Chmod(f.Name(), 0o644); err != nil {
		os.Remove(f.Name())
		return err
	}
	if err := os.Rename(f.Name(), name); err != nil {
		os.Remove(f.Name())
		return err
	}
	return nil
}

// silence is ms milliseconds of silence as MP3 frames.
func (s *store) silence(ctx context.Context, ms int) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, ok := s.pauses[ms]; ok {
		return b, nil
	}
	b, err := s.enc.Encode(ctx, silence(float64(ms)/1000))
	if err != nil {
		return nil, err
	}
	s.pauses[ms] = b
	return b, nil
}

// sum names the joined audio of chunks: the first 12 hex digits of the
// SHA-256 of what it is joined from, each clip's ID and size and the
// pause after it. A clip is never rewritten, and its ID names its text,
// voice and format, so the sum changes whenever the joined audio does;
// telling so takes no more than a look at each clip's size, which a pass
// over pages that have not changed does for every page.
func (s *store) sum(chunks []Chunk) (string, error) {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", versionTag)
	for i, c := range chunks {
		fi, err := os.Stat(s.clip(c.ID))
		if err != nil {
			return "", err
		}
		gap := 0
		if i+1 < len(chunks) {
			gap = pause(c, chunks[i+1])
		}
		fmt.Fprintf(h, "%s %d %d\n", c.ID, fi.Size(), gap)
	}
	return hex.EncodeToString(h.Sum(nil))[:12], nil
}

// manifest reads the manifest of the page at path in lang, or nil.
func (s *store) manifest(path, lang string) *Manifest {
	b, err := os.ReadFile(filepath.Join(s.dir, ManifestName(path, lang)))
	if err != nil {
		return nil
	}
	var m Manifest
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return &m
}

// join joins the clips of chunks, every one of which has been made, into
// the audio of the page at path in lang, and writes its manifest. It
// does nothing when the audio the manifest names is already that, and
// reports whether it joined. The audio before stays, since a reader may
// still hold the manifest that names it; the ones before that go.
func (s *store) join(ctx context.Context, path, lang, voice string, chunks []Chunk, now time.Time) (bool, error) {
	sum, err := s.sum(chunks)
	if err != nil {
		return false, err
	}
	key := Key(path)
	name := key + "." + lang + "." + sum + ".mp3"
	old := s.manifest(path, lang)
	if old != nil && old.Audio == name {
		if _, err := os.Stat(filepath.Join(s.dir, name)); err == nil {
			return false, nil
		}
	}

	var data []byte
	var marks []Mark
	samples := 0 // so far, at Rate
	at := func(n int) float64 { return math.Round(float64(n)/Rate*1000) / 1000 }
	for i, c := range chunks {
		clip, err := os.ReadFile(s.clip(c.ID))
		if err != nil {
			return false, err
		}
		n, err := samplesOf(clip)
		if err != nil {
			return false, fmt.Errorf("clip %s: %v", c.ID, err)
		}
		marks = append(marks, Mark{Start: at(samples), Duration: at(n), Lead: Lead(c.Text)})
		data = append(data, clip...)
		samples += n
		if i+1 < len(chunks) {
			gap, err := s.silence(ctx, pause(c, chunks[i+1]))
			if err != nil {
				return false, err
			}
			n, err := samplesOf(gap)
			if err != nil {
				return false, fmt.Errorf("silence: %v", err)
			}
			data = append(data, gap...)
			samples += n
		}
	}
	if err := writeFile(filepath.Join(s.dir, name), data); err != nil {
		return false, err
	}
	m := Manifest{
		Path: path, Lang: lang, Audio: name, Duration: at(samples),
		Voice: voice, Made: now.UTC().Truncate(time.Second), Chunks: marks,
	}
	b, err := json.Marshal(m)
	if err != nil {
		return false, err
	}
	if err := writeFile(filepath.Join(s.dir, ManifestName(path, lang)), b); err != nil {
		return false, err
	}
	keep := map[string]bool{name: true}
	if old != nil {
		keep[old.Audio] = true
	}
	return true, s.prune(key, lang, keep)
}

// prune removes the joined audio of a page in lang but the names in keep.
func (s *store) prune(key, lang string, keep map[string]bool) error {
	pattern := regexp.MustCompile(`^` + regexp.QuoteMeta(key+"."+lang+".") + `[0-9a-f]{12}\.mp3$`)
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if pattern.MatchString(e.Name()) && !keep[e.Name()] {
			if err := os.Remove(filepath.Join(s.dir, e.Name())); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// samplesOf is the number of samples in MP3 audio at Rate.
func samplesOf(mp3 []byte) (int, error) {
	samples, rate, err := frames(mp3)
	if err != nil {
		return 0, err
	}
	if rate != Rate {
		return 0, fmt.Errorf("the audio is at %d Hz, not %d", rate, Rate)
	}
	return samples, nil
}
