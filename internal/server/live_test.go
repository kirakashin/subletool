//go:build live

// Live end-to-end check of the show knowledge base against the real OpenAI API (costs money):
//
//	SUBLETOOL_LIVE_SRC=movie.eng.srt SUBLETOOL_LIVE_OUT=dir go test -tags live -run TestLiveSeason -v ./internal/server
package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/kirakashin/subletool/internal/apikey"
	"github.com/kirakashin/subletool/internal/events"
	"github.com/kirakashin/subletool/internal/subs"
	"github.com/kirakashin/subletool/internal/translate"
)

func TestLiveSeason(t *testing.T) {
	src, out := os.Getenv("SUBLETOOL_LIVE_SRC"), os.Getenv("SUBLETOOL_LIVE_OUT")
	if src == "" || out == "" {
		t.Skip("set SUBLETOOL_LIVE_SRC and SUBLETOOL_LIVE_OUT")
	}
	key := apikey.Load()
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	blocks, _, err := subs.Parse(src, raw)
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(out)
	os.MkdirAll(out, 0o755)
	ep := func(n int) string { // three fake episodes of 120 lines each
		p := filepath.Join(out, fmt.Sprintf("Quiet.Room.Show.S03E0%d.1080p.WEB-DL.eng.srt", n))
		os.WriteFile(p, []byte(subs.JoinSRT(blocks[(n-1)*120:n*120])), 0o644)
		return p
	}
	s, err := Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.ln.Close()
	s.SetConfigDir(filepath.Join(out, "appdata"))
	sink := events.Sink(func(e events.Event) {
		if e.Type == "log" && e.FileIndex == 0 || e.Type == "error" || e.Type == "done" {
			t.Logf("[%s] %s", e.Type, e.Message)
		}
	})
	opts := translate.NewOptions(key, "gpt-6-luna", "Русский", 16, 80, nil, 0)

	// Run 1: two episodes of a new show, one season glossary.
	e1, e2 := ep(1), ep(2)
	s.allowPaths([]string{e1, e2})
	m := s.library().Match(e1)
	t.Logf("match before: %+v", m)
	items := []batchItem{{SRTFile: e1, ShowName: m.Guess, ShowAlias: m.Guess}, {SRTFile: e2, ShowName: m.Guess, ShowAlias: m.Guess}}
	if err := s.runBatch(context.Background(), sink, items, opts, 3); err != nil {
		t.Fatal(err)
	}

	// Run 2: the next week's episode is recognised and starts from the library.
	e3 := ep(3)
	m = s.library().Match(e3)
	t.Logf("match after: show=%v confident=%v", m.Show, m.Confident)
	if m.Show == nil || !m.Confident {
		t.Fatalf("episode 3 not recognised: %+v", m)
	}
	s.allowPaths([]string{e3})
	if err := s.runBatch(context.Background(), sink, []batchItem{{SRTFile: e3, ShowID: m.Show.ID, ShowAlias: m.Guess}}, opts, 3); err != nil {
		t.Fatal(err)
	}
	k, _ := s.library().Knowledge(m.Show.ID, "ru")
	t.Logf("library: %d characters, %d terms, %d episodes", len(k.Glossary.Characters), len(k.Glossary.Terms), len(k.Episodes))
	for _, c := range k.Glossary.Characters {
		t.Logf("  %s → %s (%s) %s", c.Name, c.Rendering, c.Gender, c.Notes)
	}
	if len(k.Episodes) != 3 {
		t.Errorf("episodes recorded = %d, want 3", len(k.Episodes))
	}
}
