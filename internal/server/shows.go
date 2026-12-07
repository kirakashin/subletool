package server

import (
	"net/http"

	"github.com/kirakashin/subletool/internal/library"
)

// GET /api/shows → {"shows": [{"id","name","episodes"}]} — the knowledge-base catalog.
func (s *Server) handleShows(w http.ResponseWriter, r *http.Request) {
	lib := s.library()
	if lib == nil {
		writeJSON(w, map[string]any{"shows": []library.Summary{}})
		return
	}
	shows := lib.List()
	if shows == nil {
		shows = []library.Summary{}
	}
	writeJSON(w, map[string]any{"shows": shows})
}

// libraryOr503 returns the library or answers 503 when there is none (no config dir).
func (s *Server) libraryOr503(w http.ResponseWriter) *library.Library {
	lib := s.library()
	if lib == nil {
		http.Error(w, "база знаний недоступна", http.StatusServiceUnavailable)
	}
	return lib
}

// GET /api/show?id= → the whole show (aliases, per-language glossary and episodes);
// POST /api/show {"id","name","aliases","glossaries":{"ru":{…}}} saves the catalog editor.
func (s *Server) handleShow(w http.ResponseWriter, r *http.Request) {
	lib := s.libraryOr503(w)
	if lib == nil {
		return
	}
	switch r.Method {
	case http.MethodGet:
		sh, err := lib.Get(r.URL.Query().Get("id"))
		if err != nil {
			http.Error(w, "сериал не найден", http.StatusNotFound)
			return
		}
		writeJSON(w, sh)
	case http.MethodPost:
		var req struct {
			ID         string                      `json:"id"`
			Name       string                      `json:"name"`
			Aliases    []string                    `json:"aliases"`
			Glossaries map[string]library.Glossary `json:"glossaries"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "bad JSON", http.StatusBadRequest)
			return
		}
		sh, err := lib.Update(req.ID, req.Name, req.Aliases, req.Glossaries)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, sh)
	default:
		http.Error(w, "GET or POST required", http.StatusMethodNotAllowed)
	}
}

// POST /api/show-delete {"id"}
func (s *Server) handleShowDelete(w http.ResponseWriter, r *http.Request) {
	lib := s.libraryOr503(w)
	if lib == nil || !requirePost(w, r) {
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	if err := lib.Delete(req.ID); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// POST /api/show-merge {"from","into"} → the merged show.
func (s *Server) handleShowMerge(w http.ResponseWriter, r *http.Request) {
	lib := s.libraryOr503(w)
	if lib == nil || !requirePost(w, r) {
		return
	}
	var req struct {
		From string `json:"from"`
		Into string `json:"into"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	sh, err := lib.MergeInto(req.From, req.Into)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, sh)
}

// POST /api/show-match {"path"} → library.Match: which show a picked file belongs to.
func (s *Server) handleShowMatch(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	path, err := s.checkPath(req.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	lib := s.library()
	if lib == nil {
		guess, code := library.ParseName(path)
		writeJSON(w, library.Match{Guess: guess, Code: code})
		return
	}
	writeJSON(w, lib.Match(path))
}
