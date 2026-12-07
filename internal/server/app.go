package server

import (
	"net/http"
	"runtime"

	"github.com/kirakashin/subletool/internal/platform"
)

// Version is shown in the UI; set by main from its build-time version.
var Version = "dev"

// Busy reports whether a translation job is running (the window asks before closing).
func (s *Server) Busy() bool { return s.isJobRunning() }

// GET /api/info → {"os", "version", "shortcuts"}: what the UI may offer on this system.
func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"os": runtime.GOOS, "version": Version, "shortcuts": platform.ShortcutsSupported})
}

// POST /api/shortcut {"where": "startmenu"|"desktop"} → {"path"}.
func (s *Server) handleShortcut(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var req struct {
		Where string `json:"where"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	path, err := platform.CreateShortcut(req.Where)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"path": path})
}
