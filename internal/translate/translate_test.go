package translate

import (
	"context"
	"encoding/json"
	"errors"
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
	"time"

	"github.com/kirakashin/subletool/internal/events"
	"github.com/kirakashin/subletool/internal/subs"
)

func init() {
	backoffBase = time.Millisecond
	defaultRateWait = time.Millisecond
}

// fakeAPI answers chat completions by upper-casing the subtitle text.
// bad(chunk) decides whether to answer with a broken SRT instead.
func fakeAPI(t *testing.T, bad func(chunk string) bool) (calls *atomic.Int32) {
	t.Helper()
	return fakeServer(t, func(w http.ResponseWriter, chunk string, n int) {
		if bad(chunk) {
			writeChoice(w, "garbage", "stop")
			return
		}
		writeChoice(w, upperChunk(chunk), "stop")
	})
}

// upperChunk answers a (pseudo-SRT, see fakeServer) chunk in the JSON protocol,
// upper-casing the text; wrapped in a code fence to exercise normalizeModelText.
func upperChunk(chunk string) string {
	blocks, _ := subs.ParseSRT(chunk)
	p := linesPayload{Lines: make([]line, len(blocks))}
	for i, b := range blocks {
		id, _ := strconv.Atoi(b.Number)
		p.Lines[i] = line{ID: id, Text: strings.ToUpper(b.Text)}
	}
	data, _ := json.Marshal(p)
	return "```json\n" + string(data) + "\n```"
}

// Last developer prompts seen by fakeServer (translation / glossary requests).
var lastDeveloper, lastGlossaryPrompt atomic.Value

// glossaryReply answers glossary requests in tests; replace it to test glossary failures.
var glossaryReply = func(w http.ResponseWriter) {
	writeChoice(w, `{"summary":"test","characters":[],"terms":[],"style":""}`, "stop")
}

type fakeRequest struct {
	Messages        []message `json:"messages"`
	ReasoningEffort string    `json:"reasoning_effort"`
	ResponseFormat  struct {
		JSONSchema struct {
			Name string `json:"name"`
		} `json:"json_schema"`
	} `json:"response_format"`
}

// pseudoSRT renders the "lines" of a translation request as SRT-like text (id as the number,
// a dummy timestamp), so tests can keep matching on "line 07" and counting "-->" per line.
// Context lines are deliberately left out.
func pseudoSRT(userContent string) string {
	var p linesPayload
	json.Unmarshal([]byte(userContent), &p)
	parts := make([]string, len(p.Lines))
	for i, l := range p.Lines {
		parts[i] = fmt.Sprintf("%d\n00:00:00,000 --> 00:00:00,000\n%s", l.ID, l.Text)
	}
	return strings.Join(parts, "\n\n")
}

func writeChoice(w http.ResponseWriter, content, finish string) {
	json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{"message": map[string]string{"content": content}, "finish_reason": finish}},
	})
}

func writeAPIError(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "boom " + code, "code": code}})
}

// fakeServer runs handle(w, chunk, callNumber) for every translation request; chunk is the
// request's lines as pseudo-SRT. Glossary requests are answered by glossaryReply and not counted.
func fakeServer(t *testing.T, handle func(w http.ResponseWriter, chunk string, n int)) (calls *atomic.Int32) {
	t.Helper()
	calls = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req fakeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("bad request: %v", err)
			return
		}
		if req.ResponseFormat.JSONSchema.Name == "glossary" {
			lastGlossaryPrompt.Store(req.Messages[0].Content)
			glossaryReply(w)
			return
		}
		lastDeveloper.Store(req.Messages[0].Content)
		n := int(calls.Add(1))
		handle(w, pseudoSRT(req.Messages[1].Content), n)
	}))
	t.Cleanup(srv.Close)
	old := apiURL
	apiURL = srv.URL
	t.Cleanup(func() { apiURL = old })
	return calls
}

func srcBlocks(n int) []subs.Block {
	var b []subs.Block
	for i := 1; i <= n; i++ {
		b = append(b, subs.Block{Number: strconv.Itoa(i), Time: "00:00:01,000 --> 00:00:02,000", Text: fmt.Sprintf("line %02d", i)})
	}
	return b
}

func writeBlocks(t *testing.T, name string, b []subs.Block) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(subs.JoinSRT(b)), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeSRT(t *testing.T, n int) string {
	return writeBlocks(t, "Movie.eng.srt", srcBlocks(n))
}

func collect() (events.Sink, func() []events.Event) {
	var mu sync.Mutex
	var evs []events.Event
	return func(e events.Event) { mu.Lock(); evs = append(evs, e); mu.Unlock() },
		func() []events.Event { mu.Lock(); defer mu.Unlock(); return evs }
}

func hasWarn(evs []events.Event, sub string) bool {
	for _, e := range evs {
		if e.Level == "warn" && strings.Contains(e.Message, sub) {
			return true
		}
	}
	return false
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
	b, _, err := subs.Parse(path, raw)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func opts(parallel, batch int) Options {
	return NewOptions("k", "gpt-5", "Russian", parallel, batch, nil, 0)
}

func TestFileTranslatesAndCleansUp(t *testing.T) {
	calls := fakeAPI(t, func(string) bool { return false })
	src := writeSRT(t, 25)
	sink, _ := collect()
	out, err := File(context.Background(), sink, nil, src, NewOptions("k", "gpt-5", "German", 4, 10, nil, 0))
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
	raw, _ := os.ReadFile(out)
	if strings.Contains(strings.ReplaceAll(string(raw), "\r\n", ""), "\n") {
		t.Error("output has bare \\n line endings")
	}
	if ents, _ := os.ReadDir(filepath.Dir(src)); len(ents) != 2 {
		t.Errorf("stray files left next to the source: %v", ents)
	}
}

func TestFileSplitsFailingBatch(t *testing.T) {
	// Any multi-block chunk containing block 7 fails; block 7 alone succeeds,
	// so the batch must be halved recursively until it goes through.
	fakeAPI(t, func(chunk string) bool { return strings.Contains(chunk, "line 07") && strings.Count(chunk, "-->") > 1 })
	src := writeSRT(t, 8)
	sink, _ := collect()
	out, err := File(context.Background(), sink, nil, src, opts(1, 8))
	if err != nil {
		t.Fatalf("expected split down to single blocks to succeed, got %v", err)
	}
	if got := readOutput(t, out); len(got) != 8 || got[6].Text != "LINE 07" {
		t.Errorf("unexpected output after split: %#v", got)
	}
}

func TestFileKeepsGoodHalfOfFailedBatch(t *testing.T) {
	fakeAPI(t, func(chunk string) bool { return strings.Contains(chunk, "line 07") })
	src := writeSRT(t, 8)
	sink, _ := collect()
	if _, err := File(context.Background(), sink, nil, src, opts(1, 8)); err == nil {
		t.Fatal("expected failure")
	}
	if done, total := ResumeState(src, "Russian"); done != 7 || total != 8 {
		t.Fatalf("ResumeState = %d/%d, want 7/8", done, total)
	}
}

func TestFileResumeIgnoresBatchSize(t *testing.T) {
	src := writeSRT(t, 20)
	fakeAPI(t, func(chunk string) bool { return strings.Contains(chunk, "line 15") })
	sink, _ := collect()
	if _, err := File(context.Background(), sink, nil, src, opts(1, 10)); err == nil {
		t.Fatal("expected first run to fail")
	}
	// Blocks 1-10 are done, plus 11-14 and 16-20 from the halved second batch.
	done, total := ResumeState(src, "Russian")
	if total != 20 || done != 19 {
		t.Fatalf("ResumeState = %d/%d, want 19/20", done, total)
	}
	if d, _ := ResumeState(src, "German"); d != 0 {
		t.Error("progress for another language must not be offered")
	}
	var sent []string
	var mu sync.Mutex
	calls := fakeServer(t, func(w http.ResponseWriter, chunk string, n int) {
		mu.Lock()
		sent = append(sent, chunk)
		mu.Unlock()
		writeChoice(w, upperChunk(chunk), "stop")
	})
	out, err := File(context.Background(), sink, nil, src, opts(1, 3)) // different batch size
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || !strings.Contains(sent[0], "line 15") || strings.Contains(sent[0], "line 14") {
		t.Errorf("resume made %d calls, sent %q; want one call with only block 15", calls.Load(), sent)
	}
	if got := readOutput(t, out); len(got) != 20 || got[0].Text != "LINE 01" || got[14].Text != "LINE 15" {
		t.Errorf("bad output: %#v", got)
	}
}

func TestFileDiscardsStaleOrTamperedProgress(t *testing.T) {
	mutate := map[string]func(pf *progressFile){
		"version":     func(pf *progressFile) { pf.Version = 1 },
		"fingerprint": func(pf *progressFile) { pf.Fingerprint = "other" },
	}
	for name, f := range mutate {
		t.Run(name, func(t *testing.T) {
			src := writeSRT(t, 4)
			blocks := srcBlocks(4)
			pf := progressFile{Version: progressVersion, Fingerprint: fingerprint(blocks, "Russian"), Total: 4,
				Blocks: map[string]subs.Block{"0": {Number: "1", Time: blocks[0].Time, Text: "OLD"}}}
			f(&pf)
			data, _ := json.Marshal(pf)
			os.WriteFile(progressPath(src), data, 0644)
			fakeAPI(t, func(string) bool { return false })
			sink, evs := collect()
			out, err := File(context.Background(), sink, nil, src, opts(1, 10))
			if err != nil {
				t.Fatal(err)
			}
			if got := readOutput(t, out); got[0].Text != "LINE 01" {
				t.Errorf("stale block reused: %#v", got[0])
			}
			if !hasWarn(evs(), "starting fresh") {
				t.Error("no warning about discarded progress")
			}
		})
	}

	// A restored block whose timestamp no longer matches is dropped individually.
	src := writeSRT(t, 4)
	blocks := srcBlocks(4)
	pf := progressFile{Version: progressVersion, Fingerprint: fingerprint(blocks, "Russian"), Total: 4, Blocks: map[string]subs.Block{
		"0": {Number: "1", Time: blocks[0].Time, Text: "GOOD"},
		"1": {Number: "2", Time: "00:09:00,000 --> 00:09:01,000", Text: "BAD"},
		"9": {Number: "10", Time: blocks[0].Time, Text: "OUT OF RANGE"},
	}}
	data, _ := json.Marshal(pf)
	os.WriteFile(progressPath(src), data, 0644)
	if done, _ := ResumeState(src, "Russian"); done != 1 {
		t.Errorf("ResumeState done = %d, want 1", done)
	}
}

func TestFileRefusesToOverwriteSource(t *testing.T) {
	calls := fakeAPI(t, func(string) bool { return false })
	src := writeBlocks(t, "Movie.en.srt", srcBlocks(2))
	sink, _ := collect()
	o := NewOptions("k", "gpt-5", "English", 1, 10, nil, 0)
	if _, err := File(context.Background(), sink, nil, src, o); err == nil {
		t.Fatal("expected refusal")
	}
	if calls.Load() != 0 {
		t.Error("API was called although output equals source")
	}
}

func TestFileEmptyBlocksPassThrough(t *testing.T) {
	var sent []string
	var mu sync.Mutex
	fakeServer(t, func(w http.ResponseWriter, chunk string, n int) {
		mu.Lock()
		sent = append(sent, chunk)
		mu.Unlock()
		writeChoice(w, upperChunk(chunk), "stop")
	})
	b := srcBlocks(3)
	b[1].Text = ""
	src := writeBlocks(t, "Movie.eng.srt", b)
	sink, _ := collect()
	out, err := File(context.Background(), sink, nil, src, opts(1, 10))
	if err != nil {
		t.Fatal(err)
	}
	got := readOutput(t, out)
	if len(got) != 3 || got[1].Text != "" || got[1].Number != "2" || got[2].Text != "LINE 03" {
		t.Errorf("bad output: %#v", got)
	}
	if len(sent) != 1 || strings.Contains(sent[0], "00:00:01,000 --> 00:00:02,000\r\n\r\n") {
		t.Errorf("empty block was sent to the model: %q", sent)
	}
	if d, _ := subs.ParseSRT(sent[0]); len(d) != 2 {
		t.Errorf("sent %d blocks, want 2", len(d))
	}
}

func TestFileDecodesCP1251(t *testing.T) {
	fakeAPI(t, func(string) bool { return false })
	// "Привет" in Windows-1251 as the only subtitle text.
	raw := append([]byte("1\r\n00:00:01,000 --> 00:00:02,000\r\n"), 0xCF, 0xF0, 0xE8, 0xE2, 0xE5, 0xF2)
	src := filepath.Join(t.TempDir(), "Movie.eng.srt")
	os.WriteFile(src, raw, 0644)
	sink, evs := collect()
	out, err := File(context.Background(), sink, nil, src, NewOptions("k", "gpt-5", "German", 1, 10, nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	if got := readOutput(t, out); got[0].Text != "ПРИВЕТ" {
		t.Errorf("got %q", got[0].Text)
	}
	if !hasWarn(evs(), "Windows-1251") {
		t.Error("no encoding warning")
	}
}

func TestFatalErrorsStopImmediately(t *testing.T) {
	for _, c := range []struct {
		status int
		code   string
	}{{401, "invalid_api_key"}, {403, ""}, {400, ""}, {404, "model_not_found"}, {429, "insufficient_quota"}} {
		t.Run(strconv.Itoa(c.status)+c.code, func(t *testing.T) {
			calls := fakeServer(t, func(w http.ResponseWriter, chunk string, n int) { writeAPIError(w, c.status, c.code) })
			src := writeSRT(t, 40)
			sink, _ := collect()
			_, err := File(context.Background(), sink, nil, src, opts(2, 10))
			if !errors.Is(err, ErrFatal) {
				t.Fatalf("err = %v, want ErrFatal", err)
			}
			if !strings.Contains(err.Error(), "HTTP "+strconv.Itoa(c.status)) {
				t.Errorf("error lacks HTTP status: %v", err)
			}
			if calls.Load() > 2 { // at most one in-flight request per worker, no retries
				t.Errorf("made %d requests after a fatal error", calls.Load())
			}
		})
	}
}

func TestServerErrorsAreRetried(t *testing.T) {
	calls := fakeServer(t, func(w http.ResponseWriter, chunk string, n int) {
		if n <= 2 {
			writeAPIError(w, 503, "")
			return
		}
		writeChoice(w, upperChunk(chunk), "stop")
	})
	src := writeSRT(t, 3)
	sink, _ := collect()
	if _, err := File(context.Background(), sink, nil, src, opts(1, 10)); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Errorf("calls = %d, want 3", calls.Load())
	}
}

func TestPersistentServerErrorFailsWithStatus(t *testing.T) {
	calls := fakeServer(t, func(w http.ResponseWriter, chunk string, n int) { writeAPIError(w, 500, "") })
	src := writeSRT(t, 4)
	sink, _ := collect()
	_, err := File(context.Background(), sink, nil, src, opts(1, 10))
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") || errors.Is(err, ErrFatal) {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != int32(attemptsPerChunk) {
		t.Errorf("calls = %d, want %d (no halving for server errors)", calls.Load(), attemptsPerChunk)
	}
}

func TestRateLimitIsWaitedOutButCapped(t *testing.T) {
	old := maxRateWaits
	maxRateWaits = 2
	t.Cleanup(func() { maxRateWaits = old })
	calls := fakeServer(t, func(w http.ResponseWriter, chunk string, n int) {
		if n <= 2 {
			writeAPIError(w, 429, "rate_limit_exceeded")
			return
		}
		writeChoice(w, upperChunk(chunk), "stop")
	})
	sink, _ := collect()
	if _, err := File(context.Background(), sink, nil, writeSRT(t, 2), opts(1, 10)); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Errorf("calls = %d", calls.Load())
	}

	fakeServer(t, func(w http.ResponseWriter, chunk string, n int) { writeAPIError(w, 429, "rate_limit_exceeded") })
	_, err := File(context.Background(), sink, nil, writeSRT(t, 2), opts(1, 10))
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Fatalf("err = %v, want failure mentioning HTTP 429", err)
	}
}

func TestTruncatedOrRefusedAnswersFail(t *testing.T) {
	// finish_reason=length on multi-block chunks: must be halved until single blocks pass.
	fakeServer(t, func(w http.ResponseWriter, chunk string, n int) {
		if strings.Count(chunk, "-->") > 1 {
			writeChoice(w, upperChunk(chunk), "length")
			return
		}
		writeChoice(w, upperChunk(chunk), "stop")
	})
	sink, _ := collect()
	out, err := File(context.Background(), sink, nil, writeSRT(t, 4), opts(1, 10))
	if err != nil {
		t.Fatal(err)
	}
	if got := readOutput(t, out); len(got) != 4 || got[3].Text != "LINE 04" {
		t.Errorf("bad output %#v", got)
	}

	fakeServer(t, func(w http.ResponseWriter, chunk string, n int) {
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"message": map[string]string{"content": upperChunk(chunk), "refusal": "no"}, "finish_reason": "stop"}}})
	})
	if _, err := File(context.Background(), sink, nil, writeSRT(t, 1), opts(1, 10)); err == nil {
		t.Error("refusal accepted")
	}
}

func TestPanicInWorkerBecomesError(t *testing.T) {
	fakeAPI(t, func(string) bool { return true }) // every answer is garbage → a warning is logged
	sink := events.Sink(func(e events.Event) {
		if e.Level == "warn" {
			panic("sink exploded")
		}
	})
	_, err := File(context.Background(), sink, nil, writeSRT(t, 2), opts(1, 10))
	if err == nil || !strings.Contains(err.Error(), "sink exploded") {
		t.Fatalf("err = %v, want recovered panic", err)
	}
}

func TestCancelDoesNotLogFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	fakeServer(t, func(w http.ResponseWriter, chunk string, n int) {
		close(started)
		<-ctx.Done()
		time.Sleep(20 * time.Millisecond)
	})
	go func() { <-started; cancel() }()
	sink, evs := collect()
	_, err := File(ctx, sink, nil, writeSRT(t, 2), opts(1, 10))
	if err == nil || err.Error() != "cancelled" {
		t.Fatalf("err = %v", err)
	}
	for _, e := range evs() {
		if e.Level == "warn" || e.Type == "error" {
			t.Errorf("spurious event after cancel: %+v", e)
		}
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
	zero, seven := 0.0, 0.7
	for _, m := range []string{"gpt-5-mini", "gpt-5.6-luna", "gpt-6-luna", "gpt-6.2-astra", "o1-mini", "o3", "O4-mini"} {
		if o := NewOptions("k", m, "", 0, 0, &seven, 0); o.Temperature != nil {
			t.Errorf("%s must not send temperature", m)
		}
	}
	if o := NewOptions("k", "gpt-4o", "", 0, 0, nil, 0); o.Temperature == nil || *o.Temperature != 0.2 {
		t.Error("default temperature should be 0.2")
	}
	if o := NewOptions("k", "gpt-4o", "", 0, 0, &zero, 0); o.Temperature == nil || *o.Temperature != 0 {
		t.Error("explicit 0 must be kept")
	}
	if o := NewOptions("k", "", "", 0, 0, nil, 0); o.Model != DefaultModel || o.Lang != DefaultLang ||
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

func TestRateLimiterStopTwice(t *testing.T) {
	rl := NewRateLimiter(10)
	rl.Stop()
	rl.Stop()
	NewRateLimiter(0).Stop()
}
