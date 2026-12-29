// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"time"
)

// What someone who is not logged in gets: the lists, to read. Their pages are
// made from copies that have no more in them than may be shown, so a template
// cannot give away what it was not handed.

// public reports whether anyone may see an item. No source that has it may be
// private, not only the one it is listed under: its text and its summary can
// come from any of them. Of a source that is no longer in the settings it is
// unknown whether it was private, so its items are not shown either.
func (c *Config) public(it *item) bool {
	for _, see := range it.Seen {
		if s := c.source(see.Source); s == nil || s.Private {
			return false
		}
	}
	return len(it.Seen) > 0
}

// publicEdition returns a copy of e with what anyone may see: of each item
// what it is and its topic, but not how it was rated, and nothing of what was
// left out.
func (c *Config) publicEdition(e *edition) *edition {
	out := &edition{ID: e.ID, Weekly: e.Weekly, From: e.From, To: e.To, Made: e.Made}
	for _, x := range e.Items {
		if !c.public(&x.Item) {
			continue
		}
		out.Items = append(out.Items, &scored{
			Item:    item{ID: x.Item.ID, Title: x.Item.Title, URL: x.Item.URL, Time: x.Item.Time, Media: x.Item.Media},
			Label:   label{Line: x.Label.Line},
			Topic:   x.Topic,
			Outside: x.Outside,
			Source:  x.Source,
			Also:    x.Also,
			Earlier: x.Earlier,
		})
	}
	// The summary was written from all items, and a point may say more than
	// the items it names. Without a model it only counts the topics' items.
	if len(out.Items) == len(e.Items) && !e.ByWords {
		out.Brief = e.Brief
	}
	return out
}

// shown is a public edition in memory, so that visitors cost no reading of
// files.
type shown struct {
	*edition
	written time.Time // when the file it was made from was
}

// maxShown is how many public editions are in memory at once.
const maxShown = 60

// publicList returns what anyone may see of an edition, or nil if there is
// none of that id. While the owner's settings cannot be read, it is unknown
// what is private, and there is none.
func (s *Service) publicList(id string) *edition {
	if !editionID.MatchString(id) {
		return nil
	}
	s.mu.Lock()
	c, ok := s.config(), s.cfgOK
	s.mu.Unlock()
	fi, err := os.Stat(s.path("editions/" + id + ".json"))
	if !ok || err != nil {
		return nil
	}
	s.shownMu.Lock()
	defer s.shownMu.Unlock()
	if s.shownBy != c || len(s.shown) >= maxShown {
		s.shown, s.shownBy = map[string]shown{}, c
	}
	if p, ok := s.shown[id]; ok && p.written.Equal(fi.ModTime()) {
		return p.edition
	}
	e := s.edition(id)
	if e == nil {
		return nil
	}
	p := shown{c.publicEdition(e), fi.ModTime()}
	s.shown[id] = p
	return p.edition
}

// renderPublic writes a page for someone who is not logged in.
func (s *Service) renderPublic(w http.ResponseWriter, r *http.Request, status int, name string, v view) {
	v.Public, v.Here, v.Loc = true, r.URL.Path, s.current().location()
	s.mu.Lock()
	v.Lists = s.newest()
	s.mu.Unlock()
	s.write(w, status, name, v)
}

func (s *Service) publicLatest(weekly bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ids := s.editions(weekly)
		if len(ids) == 0 {
			s.renderPublic(w, r, http.StatusOK, "message", noListYet(weekly))
			return
		}
		s.writePublic(w, r, ids[0])
	}
}

func (s *Service) publicEdition(w http.ResponseWriter, r *http.Request) {
	s.writePublic(w, r, r.PathValue("id"))
}

func (s *Service) writePublic(w http.ResponseWriter, r *http.Request, id string) {
	e := s.publicList(id)
	if e == nil {
		s.renderPublic(w, r, http.StatusNotFound, "message", view{Title: "Not found", Data: "There is no list of this date."})
		return
	}
	_, v := s.pageOf(e)
	s.renderPublic(w, r, http.StatusOK, "edition", v)
}

func (s *Service) publicPast(w http.ResponseWriter, r *http.Request) {
	s.renderPublic(w, r, http.StatusOK, "past", s.pastView())
}

// publicThumb serves the picture of an item in the public list that the
// address names. It only has what is stored: a visitor cannot make the server
// fetch anything.
func (s *Service) publicThumb(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	e := s.publicList(r.FormValue("e"))
	if e == nil || !slices.ContainsFunc(e.Items, func(x *scored) bool { return x.Item.ID == id }) {
		http.NotFound(w, r)
		return
	}
	if _, err := os.Stat(s.thumbPath(id)); err != nil {
		http.NotFound(w, r)
		return
	}
	s.serveThumb(w, r, id)
}

// publicStatus tells an open page when there is a newer list, and not what
// the server does.
func (s *Service) publicStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	lists := s.newest()
	s.mu.Unlock()
	writeStatus(w, "", lists)
}

func writeStatus(w http.ResponseWriter, doing, lists string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	json.NewEncoder(w).Encode(map[string]string{"doing": doing, "lists": lists})
}
