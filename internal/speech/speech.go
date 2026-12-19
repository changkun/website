// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

// Package speech reads the blog's posts and ideas aloud. It splits a page's
// text in each language into chunks, has each chunk spoken once, keeps the
// clip under a name made from its text, and joins a page's clips into one
// MP3 per language, with a manifest that the page's player reads. A chunk
// whose text is unchanged is never spoken again, so editing a page costs
// only the chunks that changed.
//
// The audio lives in a folder of its own (AUDIO_DIR), never in the blog
// repository:
//
//	<dir>/<key>.<lang>.json          the manifest of a page in a language
//	<dir>/<key>.<lang>.<sum>.mp3     its audio, every clip joined in order
//	<dir>/clips/<id>.mp3             one chunk, spoken once, not served
//
// <key> names the page (see Key), <lang> is en or zh, and <sum> changes
// whenever the joined audio does, so a browser or Cloudflare that keeps the
// old file never serves it for the new one. Handler serves the first two at
// Prefix.
package speech

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Prefix is where the manifests and the joined audio are served.
const Prefix = "/blog/audio/"

// Since is the date from which posts and ideas get audio. Pages before it
// have none.
var Since = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// InScope reports whether a post or idea dated date gets audio.
func InScope(date time.Time) bool { return !date.Before(Since) }

// Langs are the languages a page is spoken in.
var Langs = []string{"en", "zh"}

// A Manifest describes the audio of one page in one language. The page's
// player fetches it from Prefix+Key(path)+"."+lang+".json"; while it is
// missing, the page has no audio in that language and shows no button.
type Manifest struct {
	Path     string    `json:"path"`     // the page's address below the blog, such as /posts/x/
	Lang     string    `json:"lang"`     // en or zh
	Audio    string    `json:"audio"`    // the joined MP3, a file name beside the manifest
	Duration float64   `json:"duration"` // of Audio, in seconds
	Voice    string    `json:"voice"`    // the synthetic voice's name, for the disclosure
	Made     time.Time `json:"made"`     // when Audio was last joined
	Chunks   []Mark    `json:"chunks"`   // in the order they are spoken
}

// A Mark is where one chunk is in the joined audio.
type Mark struct {
	Start    float64 `json:"start"`    // seconds from the start of Audio
	Duration float64 `json:"duration"` // seconds
	Lead     string  `json:"lead"`     // the first words of the chunk's text, at most 80 characters
}

// keyChars are the characters a key keeps from a page's address.
var keyChars = regexp.MustCompile(`^[a-z0-9-]+(/[a-z0-9-]+)*$`)

// Key names a page's audio after its address below the blog: /posts/x/ is
// posts--x. An address with other characters, such as capitals or Chinese,
// is named by its hash instead, as p-<16 hex digits>.
func Key(path string) string {
	p := strings.Trim(path, "/")
	if p != "" && keyChars.MatchString(p) {
		return strings.ReplaceAll(p, "/", "--")
	}
	sum := sha256.Sum256([]byte(path))
	return "p-" + hex.EncodeToString(sum[:8])
}

// ManifestName is the file name of the manifest of the page at path in lang.
func ManifestName(path, lang string) string { return Key(path) + "." + lang + ".json" }

// served are the names Handler serves: manifests and joined audio.
var served = regexp.MustCompile(`^[a-z0-9-]+\.(en|zh)\.(json|[0-9a-f]{12}\.mp3)$`)

// Handler serves the manifests and the joined audio in dir at Prefix. A
// manifest is asked for again on each visit, since it changes when a page
// is spoken anew; the audio is named for its content and kept for good.
func Handler(dir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name, ok := strings.CutPrefix(r.URL.Path, Prefix)
		if !ok || !served.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil || fi.IsDir() {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(name, ".json") {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
		} else {
			// Set by hand: the container has no MIME table, and Go's
			// own does not know .mp3.
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.NewResponseController(w).SetWriteDeadline(time.Time{})
		http.ServeContent(w, r, "", fi.ModTime(), f)
	})
}
