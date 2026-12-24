// Package server is the local HTTP server behind the web UI.
package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kirakashin/subletool/web"
)

// Server serves the UI and API on a loopback listener.
//
// Every request must come from the UI page itself: the browser is opened at
// /?token=…, which sets a SameSite=Strict cookie; API calls without that cookie,
// with a foreign Origin, or with an unexpected Host (DNS rebinding) are rejected.
// File paths are accepted only if the user picked them in the file dialog.
type Server struct {
	ln     net.Listener
	token  string
	cookie string // per-port name: two instances on 127.0.0.1 must not overwrite each other's cookie
	hosts  map[string]bool

	configDir string // settings.json lives here (SetConfigDir)

	lastSeen atomic.Int64 // unix nanos of the last API request (idle exit)

	pathsMu sync.Mutex
	paths   map[string]bool // files picked in the dialog

	jobMu      sync.Mutex
	jobCancel  context.CancelFunc
	jobRunning bool
	updating   bool   // an update is being installed: no new jobs
	updateExe  string // EnableSelfUpdate
	restart    func()
}

// Listen binds 127.0.0.1:port (0 = random free port).
func Listen(port int) (*Server, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		ln.Close()
		return nil, err
	}
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	s := &Server{
		ln:     ln,
		token:  hex.EncodeToString(b),
		cookie: "subletool_" + p,
		hosts:  map[string]bool{"127.0.0.1:" + p: true, "localhost:" + p: true},
		paths:  map[string]bool{},
	}
	s.lastSeen.Store(time.Now().UnixNano())
	return s, nil
}

// URL is the address to open in the browser; it carries the session token.
func (s *Server) URL() string { return s.Addr() + "/?token=" + s.token }

// Addr is the server's base URL without the token (safe to log).
func (s *Server) Addr() string { return "http://" + s.ln.Addr().String() }

// IdleFor reports how long no API request has arrived, or 0 while a job runs.
func (s *Server) IdleFor() time.Duration {
	if s.isJobRunning() {
		return 0
	}
	return time.Since(time.Unix(0, s.lastSeen.Load()))
}

// Serve blocks until the listener fails.
func (s *Server) Serve() error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/browse", s.handleBrowse)
	mux.HandleFunc("/api/browse-folder", s.handleBrowseFolder)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/probe", s.handleProbe)
	mux.HandleFunc("/api/check-resume", s.handleCheckResume)
	mux.HandleFunc("/api/output-name", s.handleOutputName)
	mux.HandleFunc("/api/batch", s.handleBatch)
	mux.HandleFunc("/api/cancel", s.handleCancel)
	mux.HandleFunc("/api/key", s.handleKey)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/models", s.handleModels)
	mux.HandleFunc("/api/estimate", s.handleEstimate)
	mux.HandleFunc("/api/shows", s.handleShows)
	mux.HandleFunc("/api/show-match", s.handleShowMatch)
	mux.HandleFunc("/api/show", s.handleShow)
	mux.HandleFunc("/api/show-delete", s.handleShowDelete)
	mux.HandleFunc("/api/show-merge", s.handleShowMerge)
	mux.HandleFunc("/api/info", s.handleInfo)
	mux.HandleFunc("/api/shortcut", s.handleShortcut)
	mux.HandleFunc("/api/update", s.handleUpdate)
	mux.HandleFunc("/api/update-install", s.handleUpdateInstall)
	mux.HandleFunc("/api/update-page", s.handleUpdatePage)
	mux.HandleFunc("/api/preview", s.handlePreview)
	mux.HandleFunc("/api/preview-save", s.handlePreviewSave)
	mux.HandleFunc("/api/show-rename", s.handleShowRename)

	srv := &http.Server{
		Handler:     s.guard(mux),
		ReadTimeout: 10 * time.Second,
		IdleTimeout: 120 * time.Second,
		// WriteTimeout stays 0: SSE responses are open for the whole job.
	}
	err := srv.Serve(s.ln)
	if err == http.ErrServerClosed || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// Close frees the port (before a restart).
func (s *Server) Close() { s.ln.Close() }

// guard enforces the Host/Origin/session checks described on Server.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hosts[r.Host] {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" {
			u, err := url.Parse(o)
			if err != nil || u.Scheme != "http" || !s.hosts[u.Host] {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
		}
		if r.URL.Path == "/" && s.tokenMatches(r.URL.Query().Get("token")) {
			log.Printf("[ui] session opened (%s)", r.UserAgent())
			http.SetCookie(w, &http.Cookie{
				Name: s.cookie, Value: s.token, Path: "/",
				HttpOnly: true, SameSite: http.SameSiteStrictMode,
			})
			http.Redirect(w, r, "/", http.StatusSeeOther) // drop the token from the address bar
			return
		}
		c, err := r.Cookie(s.cookie)
		if err != nil || !s.tokenMatches(c.Value) {
			http.Error(w, "SubLETool: сессия не найдена — закройте эту вкладку и запустите SubLETool заново.", http.StatusForbidden)
			return
		}
		s.lastSeen.Store(time.Now().UnixNano())
		next.ServeHTTP(w, r)
	})
}

func (s *Server) tokenMatches(t string) bool {
	return t != "" && subtle.ConstantTimeCompare([]byte(t), []byte(s.token)) == 1
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	w.Write(web.Index)
}
