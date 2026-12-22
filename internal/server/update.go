package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/kirakashin/subletool/internal/platform"
	"github.com/kirakashin/subletool/internal/update"
)

// updateEvery is how often an automatic check really asks GitHub; in between the cached answer is used.
const updateEvery = 24 * time.Hour

var errNoUpdate = errors.New("уже установлена последняя версия")

type updateCache struct {
	Checked time.Time `json:"checked"`
	Latest  string    `json:"latest"`
}

// EnableSelfUpdate lets the UI install updates: exe is the program to replace, restart is called
// after that and must return at once. Without it (or with a nil restart) the UI only links to the release.
func (s *Server) EnableSelfUpdate(exe string, restart func()) {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	s.updateExe, s.restart = exe, restart
}

func (s *Server) selfUpdate() (exe string, restart func()) {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	return s.updateExe, s.restart
}

// beginUpdate blocks new jobs while an update is installed; false if a job or an update is running.
func (s *Server) beginUpdate() bool {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	if s.jobRunning || s.updating {
		return false
	}
	s.updating = true
	return true
}

func (s *Server) endUpdate() {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	s.updating = false
}

func (s *Server) updateCachePath() string {
	if s.configDir == "" {
		return ""
	}
	return filepath.Join(s.configDir, "update.json")
}

// GET /api/update[?force=1] → {"current", "latest", "newer", "can_install"}.
// Without force GitHub is asked at most once a day.
func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	var c updateCache
	path := s.updateCachePath()
	if path != "" && r.URL.Query().Get("force") == "" {
		if data, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(data, &c)
		}
	}
	if age := time.Since(c.Checked); c.Latest == "" || age < 0 || age > updateEvery {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rel, err := update.Latest(ctx, Version)
		if err != nil {
			log.Printf("[update] check: %v", err)
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		c = updateCache{Checked: time.Now(), Latest: rel.Version}
		if path != "" {
			data, _ := json.Marshal(c)
			if err := os.MkdirAll(s.configDir, 0o755); err == nil {
				_ = os.WriteFile(path, data, 0o644) // only a cache
			}
		}
	}
	newer := update.Newer(c.Latest, Version)
	exe, restart := s.selfUpdate()
	writeJSON(w, map[string]any{
		"current": Version, "latest": c.Latest, "newer": newer,
		"can_install": newer && restart != nil && update.Writable(exe),
	})
}

// POST /api/update-install downloads the latest release, replaces the program and restarts it.
func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	exe, restart := s.selfUpdate()
	if restart == nil {
		http.Error(w, "в этом режиме обновление ставится вручную — скачайте его со страницы релиза", http.StatusNotImplemented)
		return
	}
	if !s.beginUpdate() {
		http.Error(w, "сначала дождитесь окончания перевода", http.StatusConflict)
		return
	}
	// Not r.Context(): the server's ReadTimeout cancels it after 10 s, too short for a slow download.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	version, err := s.install(ctx, exe)
	if err != nil {
		s.endUpdate()
		log.Printf("[update] install: %v", err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	log.Printf("[update] %s → %s installed, restarting", Version, version)
	writeJSON(w, map[string]string{"version": version})
	time.AfterFunc(700*time.Millisecond, restart) // let the answer reach the page; new jobs stay blocked
}

func (s *Server) install(ctx context.Context, exe string) (string, error) {
	rel, err := update.Latest(ctx, Version)
	if err != nil {
		return "", err
	}
	if !update.Newer(rel.Version, Version) {
		return "", errNoUpdate
	}
	data, err := update.Download(ctx, rel, runtime.GOARCH, Version)
	if err != nil {
		return "", err
	}
	return rel.Version, update.Replace(exe, data)
}

// POST /api/update-page {"version"} opens the release page in the default browser.
func (s *Server) handleUpdatePage(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var req struct {
		Version string `json:"version"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	if err := platform.OpenBrowser(update.PageURL(req.Version)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
