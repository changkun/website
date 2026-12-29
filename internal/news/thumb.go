// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"latere.ai/x/pkg/atomicfile"
)

// thumbWidth is how wide a stored picture is, for a screen with two pixels
// to a point.
const thumbWidth = 720

var itemID = regexp.MustCompile(`^[0-9a-f]{12}$`)

// thumb serves an item's picture from this server, small. The sites that
// have them would otherwise learn what the owner reads, and many Chinese
// sites refuse to show theirs elsewhere.
func (s *Service) thumb(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !itemID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if _, err := os.Stat(s.thumbPath(id)); err != nil {
		addr := s.pictureOf(id)
		if addr == "" || s.fetchThumb(r.Context(), id, addr) != nil {
			w.Header().Set("Cache-Control", "private, max-age=600")
			http.Error(w, "no picture", http.StatusNotFound)
			return
		}
	}
	s.serveThumb(w, r, id)
}

func (s *Service) thumbPath(id string) string { return s.path("thumbs/" + id + ".jpg") }

func (s *Service) serveThumb(w http.ResponseWriter, r *http.Request, id string) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=604800")
	http.ServeFile(w, r, s.thumbPath(id))
}

// pictureOf returns the address of the picture of an item in the pool or
// among the saved ones. Only an item's id can be asked for, so the server
// cannot be made to fetch any other address.
func (s *Service) pictureOf(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.noPic[id] {
		return ""
	}
	if it := s.items[id]; it != nil {
		return it.Media.Image
	}
	if m := s.marks[id]; m != nil {
		return m.Item.Media.Image
	}
	return ""
}

func (s *Service) fetchThumbs(ctx context.Context, list []*scored) {
	var wg sync.WaitGroup
	for _, x := range list {
		if x.Item.Media.Image == "" {
			continue
		}
		if _, err := os.Stat(s.thumbPath(x.Item.ID)); err == nil {
			continue
		}
		wg.Go(func() { s.fetchThumb(ctx, x.Item.ID, x.Item.Media.Image) })
	}
	wg.Wait()
}

func (s *Service) fetchThumb(ctx context.Context, id, addr string) error {
	select {
	case s.pictures <- struct{}{}:
		defer func() { <-s.pictures }()
	case <-ctx.Done():
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	picture := func(addr string) ([]byte, error) {
		p, err := s.web.get(ctx, addr, "", "")
		if err != nil {
			return nil, err
		}
		s.decode.Lock()
		defer s.decode.Unlock()
		return shrink(p.body)
	}
	small, err := picture(addr)
	if err != nil {
		// Some feeds send pictures through a proxy of their own, which names
		// the real address in its query and may refuse a server.
		if u, perr := url.Parse(addr); perr == nil {
			if real := absolute(nil, cmp.Or(u.Query().Get("u"), u.Query().Get("url"))); real != "" {
				small, err = picture(real)
			}
		}
	}
	if err == nil {
		err = atomicfile.Write(s.thumbPath(id), small, 0o600)
	}
	if err != nil && ctx.Err() == nil {
		s.mu.Lock()
		s.noPic[id] = true
		s.mu.Unlock()
	}
	return err
}

// keepThumbs is how long an edition keeps its pictures. Saved items keep
// theirs.
const keepThumbs = 120 * 24 * time.Hour

func (s *Service) pruneThumbs() {
	names, _ := filepath.Glob(s.path("thumbs/*.jpg"))
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range names {
		fi, err := os.Stat(n)
		if m := s.marks[strings.TrimSuffix(filepath.Base(n), ".jpg")]; err == nil && s.now().Sub(fi.ModTime()) > keepThumbs && (m == nil || m.Saved.IsZero()) {
			os.Remove(n)
		}
	}
}

// maxPixels is what a picture may have. Decoded, a pixel takes up to 8 bytes.
const maxPixels = 16_000_000

// shrink returns a picture as a JPEG at most thumbWidth wide. Writing it
// anew also means that nothing but pixels comes from the other site.
func shrink(raw []byte) ([]byte, error) {
	conf, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if conf.Width < 48 || conf.Height < 48 || conf.Width*conf.Height > maxPixels {
		return nil, errors.New("the picture is too small or too large")
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	w := min(thumbWidth, b.Dx())
	h := min(max(1, b.Dy()*w/b.Dx()), 3*thumbWidth)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src) // behind what is transparent
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, image.Rect(b.Min.X, b.Min.Y, b.Max.X, b.Min.Y+h*b.Dx()/w), draw.Over, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 80}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
