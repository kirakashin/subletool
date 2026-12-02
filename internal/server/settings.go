package server

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// The UI's options (language, model, parallelism…) live in a file, not in the page's
// localStorage: the server listens on a random port, so each run is a new browser
// origin and localStorage would start empty every time.

const maxSettingsSize = 64 << 10

// SetConfigDir sets where settings.json is kept; without it settings are not persisted.
func (s *Server) SetConfigDir(dir string) { s.configDir = dir }

func (s *Server) settingsPath() string {
	if s.configDir == "" {
		return ""
	}
	return filepath.Join(s.configDir, "settings.json")
}

// GET /api/settings → the stored JSON object ({} if none); POST stores a JSON object.
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	path := s.settingsPath()
	switch r.Method {
	case http.MethodGet:
		data, err := os.ReadFile(path)
		if path == "" || err != nil || !json.Valid(data) {
			data = []byte("{}")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	case http.MethodPost:
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSettingsSize))
		var obj map[string]any
		if err != nil || json.Unmarshal(data, &obj) != nil {
			http.Error(w, "settings must be a JSON object up to 64 KB", http.StatusBadRequest)
			return
		}
		if path == "" {
			writeJSON(w, map[string]bool{"ok": false})
			return
		}
		if err := os.MkdirAll(s.configDir, 0o755); err == nil {
			err = writeAtomic(path, data)
		}
		if err != nil {
			http.Error(w, "save settings: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "GET or POST required", http.StatusMethodNotAllowed)
	}
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}
