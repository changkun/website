// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

// Package offline tells the books page what a reader saves to read a book
// without a connection, and serves the files for it.
//
// A copy is the files of one edition of a book. The page fetches the index,
// which names every copy with its size and a digest of its content; the
// manifest of a copy, which lists its files, each with a hash; and then the
// files, by hash. When the digest changes, the reader's copy is out of
// date, and the hashes say which files to fetch again.
//
//	/books/offline/index.json          every copy
//	/books/offline/<id>.json           the manifest of one copy
//	/books/offline/file/<hash>/<path>  the file at /<path>, with that content
//
// A copy is kept and served in the browser by static/books/offline.js and
// static/offline-sw.js.
package offline

import (
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

// Prefix is where Handler is mounted.
const Prefix = "/books/offline/"

// A File is one file of a copy.
type File struct {
	Path string `json:"path"` // the path of its address, unescaped
	Hash string `json:"hash"` // the first half of its SHA-256
	Size int64  `json:"size"`

	fsys     fs.FS
	name     string // in fsys
	mod      time.Time
	download int64 // about how many bytes the network carries
}

// A Copy is what a reader saves of one edition of a book.
type Copy struct {
	ID       string `json:"id"`
	Scope    string `json:"scope"`    // the addresses its book has
	Start    string `json:"start"`    // where it opens
	Digest   string `json:"digest"`   // changes with any of its files
	Size     int64  `json:"size"`     // bytes it takes on the device
	Download int64  `json:"download"` // about how many bytes it takes to fetch
	Count    int    `json:"count"`    // number of files

	Files []File `json:"files,omitempty"`
}

// Handler serves the copies of the books in the folders of dir, and of the
// books page and the homepage in site, the embedded site. An empty dir has
// no books, and the index is then empty.
func Handler(dir string, site fs.FS, l *log.Logger) http.Handler {
	h := &handler{site: site, log: l, sums: map[string]sum{}}
	if dir != "" {
		h.books = os.DirFS(dir)
		// Reading every book for the first time takes seconds, which the
		// first reader of the books page should not wait for.
		go func() {
			start := time.Now()
			n := len(h.copies())
			l.Printf("offline: %d copies to save, read in %v", n, time.Since(start).Round(time.Millisecond))
		}()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+Prefix+"index.json", h.index)
	mux.HandleFunc("GET "+Prefix+"{manifest}", h.manifest)
	mux.HandleFunc("GET "+Prefix+"file/{hash}/{path...}", h.file)
	return mux
}

type handler struct {
	books fs.FS // the folders of WWW_DIR, or nil
	site  fs.FS
	log   *log.Logger

	mu   sync.Mutex
	sums map[string]sum // by File.Path
	all  []Copy         // the last answer of copies
	at   time.Time      // when it was made
}

// sum is what is known of a file's content while its size and time stay.
type sum struct {
	size     int64
	mod      time.Time
	hash     string
	download int64
}

// fresh is how long an answer of copies stands before the folders are looked
// at again. A page asks for the index and then for a manifest or two, and
// the folders change only when a book is published.
const fresh = 5 * time.Second

// copies returns every copy there is to save, as the files are now. A book
// that cannot be read, as when a file goes away between being listed and
// opened while the book is published, is left out until the next look.
func (h *handler) copies() []Copy {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.all != nil && time.Since(h.at) < fresh {
		return h.all
	}
	all := []Copy{}
	if h.books == nil {
		return all
	}
	folders := map[string][]File{}
	for _, e := range editions {
		files, ok := folders[e.folder]
		if !ok {
			var err error
			if files, err = h.read(h.books, e.folder); err != nil {
				h.log.Printf("offline: %s: %v", e.folder, err)
			}
			folders[e.folder] = files
		}
		root := "/" + e.folder + "/"
		c := Copy{ID: e.id(), Scope: root, Start: root + e.start}
		opens := false
		for _, f := range files {
			if e.keeps(strings.TrimPrefix(f.name, e.folder+"/")) {
				c.Files = append(c.Files, f)
				opens = opens || f.Path == c.Start
			}
		}
		// A folder that is not on this server has no copy, and neither has
		// one that is being published and lacks its first page.
		if opens {
			all = append(all, c.sealed())
		}
	}
	if len(all) > 0 {
		for _, p := range way {
			c := Copy{ID: p.id, Scope: p.scope, Start: p.scope}
			for _, root := range p.files {
				files, err := h.read(h.site, root)
				if err != nil {
					h.log.Printf("offline: %s: %v", root, err)
				}
				c.Files = append(c.Files, files...)
			}
			sortFiles(c.Files)
			all = append(all, c.sealed())
		}
	}
	h.all, h.at = all, time.Now()
	return all
}

// sealed returns c with what follows from its files.
func (c Copy) sealed() Copy {
	d := sha256.New()
	for _, f := range c.Files {
		fmt.Fprintf(d, "%s %s\n", f.Hash, f.Path)
		c.Size += f.Size
		c.Download += f.download
	}
	c.Digest = short(d)
	c.Count = len(c.Files)
	return c
}

// read returns the files under root, sorted by path. A root that does not
// exist has none. Hidden files are left out, as the server does not serve
// them, and so are downloads, which no copy has. Files whose size and time are those of the last read are not opened.
func (h *handler) read(fsys fs.FS, root string) ([]File, error) {
	var files []File
	err := fs.WalkDir(fsys, root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			if name == root && os.IsNotExist(err) {
				return fs.SkipAll
			}
			return err
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || download(strings.TrimPrefix(name, root+"/")) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		f := File{Path: address(name), Size: fi.Size(), fsys: fsys, name: name, mod: fi.ModTime()}
		s, ok := h.sums[f.Path]
		if !ok || s.size != fi.Size() || !s.mod.Equal(fi.ModTime()) {
			if s, err = add(fsys, name); err != nil {
				return err
			}
			s.size, s.mod = fi.Size(), fi.ModTime()
			h.sums[f.Path] = s
		}
		f.Hash, f.download = s.hash, s.download
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sortFiles(files)
	return files, nil
}

func sortFiles(files []File) {
	slices.SortFunc(files, func(a, b File) int { return cmp.Compare(a.Path, b.Path) })
}

// address is the path a file is served at: the file server sends a reader
// of index.html to its folder.
func address(name string) string {
	if path.Base(name) == "index.html" {
		name = strings.TrimSuffix(name, "index.html")
	}
	return "/" + name
}

// add reads a file for its hash and for about how much of it the network
// carries.
func add(fsys fs.FS, name string) (sum, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return sum{}, err
	}
	defer f.Close()
	d := sha256.New()
	var n counter
	if !compressible(name) {
		if _, err := io.Copy(io.MultiWriter(d, &n), f); err != nil {
			return sum{}, err
		}
		return sum{hash: short(d), download: int64(n)}, nil
	}
	z, _ := gzip.NewWriterLevel(&n, gzip.BestSpeed)
	if _, err := io.Copy(io.MultiWriter(d, z), f); err != nil {
		return sum{}, err
	}
	if err := z.Close(); err != nil {
		return sum{}, err
	}
	return sum{hash: short(d), download: int64(n)}, nil
}

// counter counts the bytes written to it.
type counter int64

func (c *counter) Write(p []byte) (int, error) {
	*c += counter(len(p))
	return len(p), nil
}

func short(d hash.Hash) string { return hex.EncodeToString(d.Sum(nil)[:16]) }

// compressible reports whether a file gets smaller on the way.
func compressible(name string) bool {
	switch path.Ext(name) {
	case ".html", ".css", ".js", ".mjs", ".json", ".jsonl", ".svg", ".xml", ".txt", ".md", ".ttf", ".wasm":
		return true
	}
	return false
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	all := h.copies()
	list := make([]Copy, len(all))
	for i, c := range all {
		c.Files = nil
		list[i] = c
	}
	h.json(w, r, map[string]any{"copies": list})
}

func (h *handler) manifest(w http.ResponseWriter, r *http.Request) {
	all := h.copies()
	id, isJSON := strings.CutSuffix(r.PathValue("manifest"), ".json")
	i := slices.IndexFunc(all, func(c Copy) bool { return c.ID == id })
	if !isJSON || i < 0 {
		h.missing(w)
		return
	}
	h.json(w, r, all[i])
}

// file serves a file under an address that names its content, so the answer
// holds for good and no cache on the way can have an older one.
func (h *handler) file(w http.ResponseWriter, r *http.Request) {
	all := h.copies()
	name := "/" + r.PathValue("path")
	var f *File
	for _, c := range all {
		if !strings.HasPrefix(name, c.Scope) {
			continue
		}
		if i, found := slices.BinarySearchFunc(c.Files, name, func(f File, p string) int { return cmp.Compare(f.Path, p) }); found {
			f = &c.Files[i]
			break
		}
	}
	// Content other than the hash's, from before or after a book was
	// published again, is not what the reader asked for.
	if f == nil || f.Hash != r.PathValue("hash") {
		h.missing(w)
		return
	}
	src, err := f.fsys.Open(f.name)
	if err != nil {
		h.missing(w)
		return
	}
	defer src.Close()
	// The file may have been replaced since it was read for its hash, and
	// an answer that holds for good must not be of the new content.
	if fi, err := src.Stat(); err != nil || fi.Size() != f.Size || !fi.ModTime().Equal(f.mod) {
		h.missing(w)
		return
	}
	http.NewResponseController(w).SetWriteDeadline(time.Time{})
	// no-transform: Cloudflare hides e-mail addresses in pages behind a
	// script of its own, which a saved page could not load. It then does
	// not compress either, so this does.
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable, no-transform")
	w.Header().Set("Vary", "Accept-Encoding")
	if t := contentType(f.name); t != "" {
		w.Header().Set("Content-Type", t)
	}
	if !compressible(f.name) || !acceptsGzip(r) {
		http.ServeContent(w, r, f.name, time.Time{}, src.(io.ReadSeeker))
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	if r.Method == http.MethodHead {
		return
	}
	z, _ := gzip.NewWriterLevel(w, 5)
	if _, err := io.Copy(z, src); err != nil {
		h.log.Printf("offline: %s: %v", f.name, err)
		return
	}
	z.Close()
}

// contentType is the type of a file whose content would not tell it.
func contentType(name string) string {
	switch path.Ext(name) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".json":
		return "application/json"
	case ".svg":
		return "image/svg+xml"
	case ".txt", ".md", ".jsonl":
		return "text/plain; charset=utf-8"
	case ".xml":
		return "text/xml; charset=utf-8"
	case ".ttf":
		return "font/ttf"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".wasm":
		return "application/wasm"
	case ".mp3":
		return "audio/mpeg"
	case ".mp4":
		return "video/mp4"
	case ".safetensors":
		return "application/octet-stream"
	}
	return "" // sniffed
}

func acceptsGzip(r *http.Request) bool {
	for v := range strings.SplitSeq(r.Header.Get("Accept-Encoding"), ",") {
		name, q, _ := strings.Cut(strings.TrimSpace(v), ";")
		if name == "gzip" {
			q = strings.ReplaceAll(q, " ", "")
			return q != "q=0" && q != "q=0.0"
		}
	}
	return false
}

// json answers with v. What there is to save changes when a book is
// published, and an answer from before would name files that are gone, so
// it is kept nowhere.
func (h *handler) json(w http.ResponseWriter, r *http.Request, v any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		h.log.Printf("offline: %s: %v", r.URL.Path, err)
	}
}

func (h *handler) missing(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "404 page not found", http.StatusNotFound)
}

// Starts returns the addresses where the editions open that have a copy when
// their folder is on the server.
func Starts() []string {
	var list []string
	for _, e := range editions {
		list = append(list, "/"+e.folder+"/"+e.start)
	}
	return list
}
