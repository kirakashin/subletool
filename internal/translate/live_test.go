//go:build live

// Live benchmark against the real OpenAI API (costs money; never runs in CI):
//
//	SUBLETOOL_LIVE_SRC=movie.srt SUBLETOOL_LIVE_N=200 SUBLETOOL_LIVE_OUT=dir \
//	  go test -tags live -run TestLive -v -count=1 ./internal/translate
//
// Copies the first N blocks of the source into OUT, translates them with the
// current code and prints token usage and wall time.
package translate

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/kirakashin/subletool/internal/apikey"
	"github.com/kirakashin/subletool/internal/events"
	"github.com/kirakashin/subletool/internal/subs"
)

func TestLive(t *testing.T) {
	src, outDir := os.Getenv("SUBLETOOL_LIVE_SRC"), os.Getenv("SUBLETOOL_LIVE_OUT")
	if src == "" || outDir == "" {
		t.Skip("set SUBLETOOL_LIVE_SRC and SUBLETOOL_LIVE_OUT")
	}
	n, _ := strconv.Atoi(os.Getenv("SUBLETOOL_LIVE_N"))
	model := os.Getenv("SUBLETOOL_LIVE_MODEL")
	key := apikey.Load()
	if key == "" {
		t.Fatal("no API key")
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	blocks, _, err := subs.Parse(src, raw)
	if err != nil {
		t.Fatal(err)
	}
	if n > 0 && n < len(blocks) {
		blocks = blocks[:n]
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(outDir, "sample.eng.srt")
	if err := os.WriteFile(in, []byte(subs.JoinSRT(blocks)), 0o644); err != nil {
		t.Fatal(err)
	}
	deleteProgress(in)

	opts := NewOptions(key, model, "Русский", DefaultParallel, DefaultBatchSize, nil, 0)
	opts.Stats = &Stats{}
	log := events.Sink(func(e events.Event) {
		if e.Type != "progress" {
			t.Logf("[%s] %s", e.Type, e.Message)
		}
	})
	start := time.Now()
	out, err := File(context.Background(), log, nil, in, opts)
	t.Logf("RESULT model=%s blocks=%d time=%s · %s", opts.Model, len(blocks), time.Since(start).Round(100*time.Millisecond), opts.Stats)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("output: %s", out)
}
