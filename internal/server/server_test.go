package server

import (
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
)

func startTestServer(t *testing.T) *Server {
	t.Helper()
	s, err := Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve()
	t.Cleanup(func() { s.ln.Close() })
	return s
}

func base(s *Server) string { return "http://" + s.ln.Addr().String() }

func TestGuard(t *testing.T) {
	s := startTestServer(t)

	// No session: page and API are refused.
	for _, p := range []string{"/", "/api/status"} {
		resp, err := http.Get(base(s) + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s without session: %d, want 403", p, resp.StatusCode)
		}
	}

	// Wrong token is refused too.
	resp, _ := http.Get(base(s) + "/?token=nope")
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("wrong token: %d, want 403", resp.StatusCode)
	}

	// Opening the launch URL sets the cookie, after which the API works.
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err := c.Get(s.URL())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Request.URL.RawQuery != "" {
		t.Fatalf("launch URL: %d at %s, want 200 at / without token", resp.StatusCode, resp.Request.URL)
	}
	resp, _ = c.Get(base(s) + "/api/status")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("API with session: %d, want 200", resp.StatusCode)
	}

	// Even with the cookie: foreign Origin and foreign Host are refused.
	req, _ := http.NewRequest(http.MethodPost, base(s)+"/api/cancel", strings.NewReader(""))
	req.Header.Set("Origin", "https://evil.example")
	resp, _ = c.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign Origin: %d, want 403", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodGet, base(s)+"/api/status", nil)
	req.Host = "evil.example"
	resp, _ = c.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign Host: %d, want 403", resp.StatusCode)
	}

	// Same-origin POST is allowed.
	req, _ = http.NewRequest(http.MethodPost, base(s)+"/api/cancel", strings.NewReader(""))
	req.Header.Set("Origin", base(s))
	resp, _ = c.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("same-origin POST: %d, want 200", resp.StatusCode)
	}
}
