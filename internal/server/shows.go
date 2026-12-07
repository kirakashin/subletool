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
