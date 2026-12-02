// Package server is the local HTTP server behind the web UI.
package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/kirakashin/subtool/web"
)

const cookieName = "subtool_session"

// Server serves the UI and API on a loopback listener.
// Every request must come from the UI page itself: the browser is opened at
// /?token=…, which sets a SameSite=Strict cookie; API calls without that cookie,
// with a foreign Origin, or with an unexpected Host (DNS rebinding) are rejected.
type Server struct {
	ln    net.Listener
	token string
	hosts map[string]bool

	jobMu      sync.Mutex
	jobCancel  context.CancelFunc
	jobRunning bool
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
	return &Server{
		ln:    ln,
		token: hex.EncodeToString(b),
		hosts: map[string]bool{"127.0.0.1:" + p: true, "localhost:" + p: true},
	}, nil
}

// URL is the address to open in the browser; it carries the session token.
func (s *Server) URL() string {
	return "http://" + s.ln.Addr().String() + "/?token=" + s.token
}

// Serve blocks until the listener fails.
func (s *Server) Serve() error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/browse", s.handleBrowse)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/probe", s.handleProbe)
	mux.HandleFunc("/api/check-resume", s.handleCheckResume)
	mux.HandleFunc("/api/batch", s.handleBatch)
	mux.HandleFunc("/api/cancel", s.handleCancel)
	mux.HandleFunc("/api/key", s.handleKey)

	srv := &http.Server{
		Handler:     s.guard(mux),
		ReadTimeout: 10 * time.Second,
		IdleTimeout: 120 * time.Second,
		// WriteTimeout stays 0: SSE responses are open for the whole job.
	}
	err := srv.Serve(s.ln)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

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
				Name: cookieName, Value: s.token, Path: "/",
				HttpOnly: true, SameSite: http.SameSiteStrictMode,
			})
			http.Redirect(w, r, "/", http.StatusSeeOther) // drop the token from the address bar
			return
		}
		c, err := r.Cookie(cookieName)
		if err != nil || !s.tokenMatches(c.Value) {
			http.Error(w, "SubTool: open the link printed in the SubTool console window.", http.StatusForbidden)
			return
		}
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
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(web.Index)
}
