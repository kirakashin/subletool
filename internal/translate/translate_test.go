package translate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kirakashin/subtool/internal/events"
	"github.com/kirakashin/subtool/internal/subs"
)

// fakeAPI answers chat completions by upper-casing the subtitle text.
// bad(chunk) decides whether to answer with a broken SRT instead.
func fakeAPI(t *testing.T, bad func(chunk string) bool) (calls *atomic.Int32) {
	t.Helper()
	calls = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req apiRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("bad request: %v", err)
		}
		chunk := req.Messages[1].Content
		out := "garbage"
		if !bad(chunk) {
			blocks, _ := subs.ParseSRT(chunk)
			for i := range blocks {
				blocks[i].Text = strings.ToUpper(blocks[i].Text)
			}
			out = "```srt\n" + subs.JoinSRT(blocks) + "```"
		}
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": out}}},
		})
	}))
	t.Cleanup(srv.Close)
	old := apiURL
	apiURL = srv.URL
	t.Cleanup(func() { apiURL = old })
	return calls
}

func writeSRT(t *testing.T, n int) string {
	t.Helper()
	var b []subs.Block
	for i := 1; i <= n; i++ {
		b = append(b, subs.Block{Number: strconv.Itoa(i), Time: "00:00:01,000 --> 00:00:02,000", Text: fmt.Sprintf("line %02d", i)})
	}
	p := filepath.Join(t.TempDir(), "Movie.eng.srt")
	if err := os.WriteFile(p, []byte(subs.JoinSRT(b)), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func collect() (events.Sink, func() []events.Event) {
	var mu sync.Mutex
	var evs []events.Event
	return func(e events.Event) { mu.Lock(); evs = append(evs, e); mu.Unlock() },
		func() []events.Event { mu.Lock(); defer mu.Unlock(); return evs }
}

func readOutput(t *testing.T, path string) []subs.Block {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "\xEF\xBB\xBF") {
		t.Error("output has no UTF-8 BOM")
	}
	b, err := subs.Parse(path, raw)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFileTranslatesAndCleansUp(t *testing.T) {
	calls := fakeAPI(t, func(string) bool { return false })
	src := writeSRT(t, 25)
	sink, _ := collect()

	out, err := File(context.Background(), sink, nil, src, NewOptions("k", "gpt-5", "German", 4, 10, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(out) != "Movie.de.srt" {
		t.Errorf("output name = %s", filepath.Base(out))
	}
	got := readOutput(t, out)
	if len(got) != 25 || got[24].Text != "LINE 25" {
		t.Errorf("unexpected output: %d blocks, last %#v", len(got), got[len(got)-1])
	}
	if calls.Load() != 3 {
		t.Errorf("API calls = %d, want 3 (25 blocks / batch 10)", calls.Load())
	}
	if _, err := os.Stat(progressPath(src)); !os.IsNotExist(err) {
		t.Error("progress file not deleted after success")
	}
}

func TestFileSplitsFailingBatch(t *testing.T) {
	// Any multi-block chunk containing block 7 fails; block 7 alone succeeds,
	// so the batch must be halved recursively until it goes through.
	fakeAPI(t, func(chunk string) bool { return strings.Contains(chunk, "line 07") && strings.Count(chunk, "-->") > 1 })
	src := writeSRT(t, 8)
	sink, _ := collect()

	out, err := File(context.Background(), sink, nil, src, NewOptions("k", "gpt-5", "Russian", 1, 8, 0, 0))
	if err != nil {
		t.Fatalf("expected split down to single blocks to succeed, got %v", err)
	}
	if got := readOutput(t, out); len(got) != 8 || got[6].Text != "LINE 07" {
		t.Errorf("unexpected output after split: %#v", got)
	}
}

func TestFileResumesFromProgress(t *testing.T) {
	src := writeSRT(t, 20)
	// First run: second batch always fails → job fails, first batch is checkpointed.
	fakeAPI(t, func(chunk string) bool { return strings.Contains(chunk, "line 15") })
	sink, _ := collect()
	opts := NewOptions("k", "gpt-5", "Russian", 1, 10, 0, 0)
	if _, err := File(context.Background(), sink, nil, src, opts); err == nil {
		t.Fatal("expected first run to fail")
	}
	if done, total := ResumeState(src); done != 1 || total != 2 {
		t.Fatalf("ResumeState = %d/%d, want 1/2", done, total)
	}

	// Second run: everything works; only the missing batch is requested.
	calls := fakeAPI(t, func(string) bool { return false })
	if _, err := File(context.Background(), sink, nil, src, opts); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Errorf("resume made %d API calls, want 1", calls.Load())
	}
}

func TestNormalizeModelText(t *testing.T) {
	for in, want := range map[string]string{
		"```srt\n1\nx\n```":  "1\nx",
		"```\n1\nx\n```\n  ": "1\nx",
		"  1\nx  ":           "1\nx",
	} {
		if got := normalizeModelText(in); got != want {
			t.Errorf("normalizeModelText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNewOptionsTemperature(t *testing.T) {
	if o := NewOptions("k", "gpt-5-mini", "", 0, 0, 0.7, 0); o.Temperature != nil {
		t.Error("gpt-5 models must not send temperature")
	}
	if o := NewOptions("k", "gpt-4o", "", 0, 0, 0, 0); o.Temperature == nil || *o.Temperature != 0.2 {
		t.Error("default temperature should be 0.2")
	}
	if o := NewOptions("k", "", "", 0, 0, 0, 0); o.Model != DefaultModel || o.Lang != DefaultLang ||
		o.Parallel != DefaultParallel || o.BatchSize != DefaultBatchSize {
		t.Errorf("defaults not applied: %+v", o)
	}
}

func TestRateLimiterSmallRPM(t *testing.T) {
	rl := NewRateLimiter(1) // used to deadlock: prefill 2 into a channel of capacity 1
	defer rl.Stop()
	if err := rl.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
}
