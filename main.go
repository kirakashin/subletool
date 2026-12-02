package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed index.html
var indexHTML []byte

// ─── SRT ───────────────────────────────────────────────────────────────────────

type srtBlock struct {
	Number string
	Time   string
	Text   string
}

func parseSRT(content string) ([]srtBlock, error) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	re := regexp.MustCompile(`\n{2,}`)
	parts := re.Split(strings.TrimSpace(content), -1)
	var blocks []srtBlock
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lines := strings.Split(part, "\n")
		if len(lines) < 3 {
			return nil, fmt.Errorf("invalid SRT block (too few lines): %q", part)
		}
		text := strings.TrimRight(strings.Join(lines[2:], "\n"), "\n")
		blocks = append(blocks, srtBlock{
			Number: strings.TrimSpace(lines[0]),
			Time:   strings.TrimSpace(lines[1]),
			Text:   text,
		})
	}
	return blocks, nil
}

func joinSRT(blocks []srtBlock) string {
	parts := make([]string, len(blocks))
	for i, b := range blocks {
		parts[i] = b.Number + "\r\n" + b.Time + "\r\n" + b.Text
	}
	return strings.Join(parts, "\r\n\r\n") + "\r\n"
}

// ─── VTT ───────────────────────────────────────────────────────────────────────

func vttTSToSRT(ts string) string {
	ts = strings.TrimSpace(ts)
	if i := strings.IndexByte(ts, ' '); i >= 0 {
		ts = ts[:i]
	}
	ts = strings.ReplaceAll(ts, ".", ",")
	if strings.Count(ts, ":") == 1 {
		ts = "00:" + ts
	}
	return ts
}

func parseVTT(content string) ([]srtBlock, error) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	re := regexp.MustCompile(`\n{2,}`)
	parts := re.Split(strings.TrimSpace(content), -1)
	var blocks []srtBlock
	n := 1
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		upper := strings.ToUpper(part)
		if strings.HasPrefix(upper, "WEBVTT") || strings.HasPrefix(upper, "NOTE") ||
			strings.HasPrefix(upper, "STYLE") || strings.HasPrefix(upper, "REGION") {
			continue
		}
		lines := strings.Split(part, "\n")
		tsIdx := -1
		for i, l := range lines {
			if strings.Contains(l, "-->") {
				tsIdx = i
				break
			}
		}
		if tsIdx < 0 {
			continue
		}
		tsParts := strings.SplitN(lines[tsIdx], "-->", 2)
		if len(tsParts) != 2 {
			continue
		}
		srtTS := vttTSToSRT(tsParts[0]) + " --> " + vttTSToSRT(tsParts[1])
		text := strings.TrimRight(strings.Join(lines[tsIdx+1:], "\n"), "\n")
		if text == "" {
			continue
		}
		blocks = append(blocks, srtBlock{
			Number: strconv.Itoa(n),
			Time:   srtTS,
			Text:   text,
		})
		n++
	}
	if len(blocks) == 0 {
		return nil, fmt.Errorf("no cue blocks found in VTT")
	}
	return blocks, nil
}

// ─── ASS ───────────────────────────────────────────────────────────────────────

// reASSTag matches ASS/SSA override blocks like {\an8} or {\b1\i0}.
var reASSTag = regexp.MustCompile(`\{[^}]*\}`)

// assTSToSRT converts an ASS timestamp (H:MM:SS.cc) to SRT format (HH:MM:SS,mmm).
func assTSToSRT(ts string) string {
	ts = strings.TrimSpace(ts)
	// centiseconds → milliseconds
	if dot := strings.LastIndex(ts, "."); dot >= 0 {
		cs := ts[dot+1:]
		ts = ts[:dot] + "," + cs + "0" // e.g. "45" → ",450"
	}
	// ensure HH part is two digits
	if strings.Count(ts, ":") == 1 {
		ts = "0:" + ts
	}
	parts := strings.SplitN(ts, ":", 3)
	if len(parts) == 3 {
		ts = fmt.Sprintf("%02s:%02s:%s", parts[0], parts[1], parts[2])
	}
	return ts
}

func parseASS(content string) ([]srtBlock, error) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")

	// Locate [Events] section and its Format: line to find column indices.
	eventsIdx := -1
	lines := strings.Split(content, "\n")
	for i, l := range lines {
		if strings.TrimSpace(strings.ToLower(l)) == "[events]" {
			eventsIdx = i
			break
		}
	}
	if eventsIdx < 0 {
		return nil, fmt.Errorf("no [Events] section found in ASS file")
	}

	// Parse Format: line to get column positions.
	startCol, endCol, textCol := -1, -1, -1
	for i := eventsIdx + 1; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		if strings.HasPrefix(strings.ToLower(l), "format:") {
			cols := strings.Split(l[len("format:"):], ",")
			for j, c := range cols {
				switch strings.TrimSpace(strings.ToLower(c)) {
				case "start":
					startCol = j
				case "end":
					endCol = j
				case "text":
					textCol = j
				}
			}
			break
		}
	}
	if startCol < 0 || endCol < 0 || textCol < 0 {
		return nil, fmt.Errorf("ASS Format: line missing Start, End, or Text column")
	}

	var blocks []srtBlock
	n := 1
	for _, l := range lines[eventsIdx+1:] {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(strings.ToLower(l), "dialogue:") {
			continue
		}
		// Split on commas but only up to textCol+1 fields (text may contain commas).
		fields := strings.SplitN(l[len("dialogue:"):], ",", textCol+2)
		if len(fields) < textCol+1 {
			continue
		}
		start := strings.TrimSpace(fields[startCol])
		end := strings.TrimSpace(fields[endCol])
		text := strings.TrimSpace(fields[textCol])
		// Strip ASS override tags and convert \N / \n to newline.
		text = reASSTag.ReplaceAllString(text, "")
		text = strings.ReplaceAll(text, `\N`, "\n")
		text = strings.ReplaceAll(text, `\n`, "\n")
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		srtTS := assTSToSRT(start) + " --> " + assTSToSRT(end)
		blocks = append(blocks, srtBlock{
			Number: strconv.Itoa(n),
			Time:   srtTS,
			Text:   text,
		})
		n++
	}
	if len(blocks) == 0 {
		return nil, fmt.Errorf("no Dialogue lines found in ASS file")
	}
	return blocks, nil
}

// ─── Normalise model text ──────────────────────────────────────────────────────

var (
	reFenceStart = regexp.MustCompile("(?s)^```(?:srt|text)?\\s*")
	reFenceEnd   = regexp.MustCompile("(?s)\\s*```\\s*$")
)

func normalizeModelText(s string) string {
	s = strings.TrimSpace(s)
	s = reFenceStart.ReplaceAllString(s, "")
	s = reFenceEnd.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func validateTranslation(source, translated []srtBlock) error {
	if len(source) != len(translated) {
		return fmt.Errorf("block count mismatch: want %d got %d", len(source), len(translated))
	}
	for i := range source {
		if source[i].Number != translated[i].Number {
			return fmt.Errorf("block[%d] number: want %q got %q", i, source[i].Number, translated[i].Number)
		}
		if strings.TrimSpace(source[i].Time) != strings.TrimSpace(translated[i].Time) {
			return fmt.Errorf("block[%d] time: want %q got %q", i, source[i].Time, translated[i].Time)
		}
	}
	return nil
}

// ─── Rate limiter ──────────────────────────────────────────────────────────────

// rateLimitErr is returned by callOpenAI on HTTP 429.
type rateLimitErr struct{ wait time.Duration }

func (e *rateLimitErr) Error() string { return fmt.Sprintf("rate limited — retry after %v", e.wait) }

// rlBucket is a simple token-bucket rate limiter.
// Zero RPM means unlimited.
type rlBucket struct{ ch chan struct{} }

func newRLBucket(rpm int) *rlBucket {
	if rpm <= 0 {
		return &rlBucket{}
	}
	rl := &rlBucket{ch: make(chan struct{}, rpm)}
	interval := time.Minute / time.Duration(rpm)
	// Pre-fill ~10% of capacity so jobs don't stall at startup.
	prefill := rpm / 10
	if prefill < 2 {
		prefill = 2
	}
	if prefill > 30 {
		prefill = 30
	}
	for i := 0; i < prefill; i++ {
		rl.ch <- struct{}{}
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for range t.C {
			select {
			case rl.ch <- struct{}{}:
			default:
			}
		}
	}()
	return rl
}

func (rl *rlBucket) acquire(ctx context.Context) error {
	if rl.ch == nil {
		return nil
	}
	select {
	case <-rl.ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ─── OpenAI ────────────────────────────────────────────────────────────────────

type apiRequest struct {
	Model       string    `json:"model"`
	Messages    []message `json:"messages"`
	Temperature *float64  `json:"temperature,omitempty"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type apiResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

var httpClient = &http.Client{Timeout: 120 * time.Second}

func callOpenAI(ctx context.Context, rl *rlBucket, apiKey, model, lang, chunkText string, temperature *float64) (string, error) {
	if err := rl.acquire(ctx); err != nil {
		return "", err
	}
	systemPrompt := fmt.Sprintf(
		"You are a subtitle translator.\n"+
			"Translate subtitles to natural %s.\n"+
			"Keep subtitle numbers unchanged.\n"+
			"Keep timestamps unchanged.\n"+
			"Translate only subtitle text.\n"+
			"Preserve line breaks inside each subtitle block when possible.\n"+
			"Do not add comments, explanations, markdown, or code fences.\n"+
			"Do not omit jokes, slang, profanity, or interjections.\n"+
			"Output valid SRT only.",
		lang,
	)
	reqBody := apiRequest{
		Model: model,
		Messages: []message{
			{Role: "developer", Content: systemPrompt},
			{Role: "user", Content: chunkText},
		},
		Temperature: temperature,
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.openai.com/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		wait := 60 * time.Second
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			if secs, e := strconv.Atoi(strings.TrimSpace(ra)); e == nil && secs > 0 {
				wait = time.Duration(secs) * time.Second
			}
		}
		return "", &rateLimitErr{wait: wait}
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	var apiResp apiResponse
	if err := json.Unmarshal(raw, &apiResp); err != nil {
		return "", fmt.Errorf("parse response: %w", err)
	}
	if apiResp.Error != nil {
		return "", fmt.Errorf("API error: %s", apiResp.Error.Message)
	}
	if len(apiResp.Choices) == 0 {
		return "", fmt.Errorf("empty choices in response")
	}
	return normalizeModelText(apiResp.Choices[0].Message.Content), nil
}

// ─── SSE ───────────────────────────────────────────────────────────────────────

// FileIndex is 1-based (0 = no file context) to avoid json omitempty swallowing index 0.
type sseEvent struct {
	Type       string `json:"type"`
	Message    string `json:"message,omitempty"`
	Level      string `json:"level,omitempty"`
	Pct        int    `json:"pct,omitempty"`
	FileIndex  int    `json:"file_index,omitempty"`
	FileStatus string `json:"file_status,omitempty"`
}

type sender func(sseEvent)

func logMsg(send sender, text string)   { send(sseEvent{Type: "log", Message: text, Level: "normal"}) }
func warnMsg(send sender, text string)  { send(sseEvent{Type: "log", Message: text, Level: "warn"}) }
func okMsg(send sender, text string)    { send(sseEvent{Type: "log", Message: text, Level: "ok"}) }
func progressMsg(send sender, pct int)  { send(sseEvent{Type: "progress", Pct: pct}) }
func doneMsg(send sender, text string)  { send(sseEvent{Type: "done", Message: text}) }
func errorMsg(send sender, text string) { send(sseEvent{Type: "error", Message: text}) }

func fileStatusMsg(send sender, idx int, status, msg string) {
	send(sseEvent{Type: "file_status", FileIndex: idx + 1, FileStatus: status, Message: msg})
}

func wrapSendForFile(send sender, idx int) sender {
	return func(ev sseEvent) {
		switch ev.Type {
		case "progress":
			send(sseEvent{Type: "file_progress", FileIndex: idx + 1, Pct: ev.Pct})
		case "done":
			send(sseEvent{Type: "log", Message: ev.Message, Level: "ok", FileIndex: idx + 1})
		default:
			ev.FileIndex = idx + 1
			send(ev)
		}
	}
}

// ─── translateChunk ────────────────────────────────────────────────────────────

func translateChunk(ctx context.Context, send sender, rl *rlBucket, apiKey, model, lang string, temperature *float64, blocks []srtBlock, label string) (string, error) {
	chunkText := joinSRT(blocks)
	var lastErr error
	failures := 0

	for failures < 2 {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		raw, err := callOpenAI(ctx, rl, apiKey, model, lang, chunkText, temperature)
		if err != nil {
			var rle *rateLimitErr
			if errors.As(err, &rle) {
				warnMsg(send, fmt.Sprintf("%s rate limited — waiting %v…", label, rle.wait))
				select {
				case <-time.After(rle.wait):
				case <-ctx.Done():
					return "", ctx.Err()
				}
				continue // don't count as failure
			}
			failures++
			lastErr = err
			warnMsg(send, fmt.Sprintf("%s attempt %d/2 API error: %v", label, failures, err))
			continue
		}
		translated, err := parseSRT(raw)
		if err != nil {
			failures++
			lastErr = fmt.Errorf("parse: %w", err)
			warnMsg(send, fmt.Sprintf("%s attempt %d/2: %v", label, failures, lastErr))
			continue
		}
		if err := validateTranslation(blocks, translated); err != nil {
			failures++
			lastErr = err
			warnMsg(send, fmt.Sprintf("%s attempt %d/2: %v", label, failures, lastErr))
			continue
		}
		return raw, nil
	}

	if len(blocks) > 1 {
		warnMsg(send, fmt.Sprintf("%s splitting in half after 2 failures", label))
		mid := len(blocks) / 2
		left, err := translateChunk(ctx, send, rl, apiKey, model, lang, temperature, blocks[:mid], label+"/L")
		if err != nil {
			return "", fmt.Errorf("left: %w", err)
		}
		right, err := translateChunk(ctx, send, rl, apiKey, model, lang, temperature, blocks[mid:], label+"/R")
		if err != nil {
			return "", fmt.Errorf("right: %w", err)
		}
		return strings.TrimRight(left, "\r\n") + "\r\n\r\n" + strings.TrimRight(right, "\r\n") + "\r\n", nil
	}
	return "", fmt.Errorf("all retries failed: %w", lastErr)
}

// ─── Progress file ─────────────────────────────────────────────────────────────

type progressFile struct {
	Total   int               `json:"total"`
	Batches map[string]string `json:"batches"`
}

func progressPath(srtFile string) string { return srtFile + ".progress.json" }
func batchKey(n int) string              { return "batch-" + strconv.Itoa(n) }

func loadProgress(srtFile string) (*progressFile, error) {
	data, err := os.ReadFile(progressPath(srtFile))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pf progressFile
	if err := json.Unmarshal(data, &pf); err != nil {
		return nil, fmt.Errorf("corrupt progress file: %w", err)
	}
	if pf.Batches == nil {
		pf.Batches = map[string]string{}
	}
	return &pf, nil
}

func saveProgress(srtFile string, pf *progressFile) error {
	data, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(progressPath(srtFile), data, 0644)
}

func deleteProgress(srtFile string) { _ = os.Remove(progressPath(srtFile)) }

// ─── doTranslate ──────────────────────────────────────────────────────────────

type translateOpts struct {
	APIKey      string
	Model       string
	Lang        string
	Parallel    int
	BatchSize   int
	Temperature *float64
	RPM         int
}

func doTranslate(ctx context.Context, send sender, rl *rlBucket, srtFile string, opts translateOpts) error {
	raw, err := os.ReadFile(srtFile)
	if err != nil {
		return fmt.Errorf("read file: %w", err)
	}
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		raw = raw[3:]
	}

	var blocks []srtBlock
	switch strings.ToLower(filepath.Ext(srtFile)) {
	case ".vtt":
		blocks, err = parseVTT(string(raw))
		if err != nil {
			return fmt.Errorf("parse VTT: %w", err)
		}
	case ".ass", ".ssa":
		blocks, err = parseASS(string(raw))
		if err != nil {
			return fmt.Errorf("parse ASS: %w", err)
		}
	default:
		blocks, err = parseSRT(string(raw))
		if err != nil {
			return fmt.Errorf("parse SRT: %w", err)
		}
	}
	if len(blocks) == 0 {
		return fmt.Errorf("no subtitle blocks found")
	}

	type batchItem struct {
		index  int
		blocks []srtBlock
	}
	var batches []batchItem
	for i := 0; i < len(blocks); i += opts.BatchSize {
		end := i + opts.BatchSize
		if end > len(blocks) {
			end = len(blocks)
		}
		batches = append(batches, batchItem{index: len(batches), blocks: blocks[i:end]})
	}
	total := len(batches)

	pf, err := loadProgress(srtFile)
	if err != nil {
		warnMsg(send, fmt.Sprintf("Progress file unreadable (%v) — starting fresh", err))
		pf = nil
	}
	if pf == nil {
		pf = &progressFile{Total: total, Batches: map[string]string{}}
	} else if pf.Total != total {
		warnMsg(send, fmt.Sprintf("Progress has %d batches but settings yield %d — starting fresh", pf.Total, total))
		pf = &progressFile{Total: total, Batches: map[string]string{}}
	}

	doneSoFar := len(pf.Batches)
	rpmStr := "∞"
	if opts.RPM > 0 {
		rpmStr = strconv.Itoa(opts.RPM) + " RPM"
	}
	logMsg(send, fmt.Sprintf("Blocks: %d  Batches: %d  Parallel: %d  Model: %s  RPM limit: %s",
		len(blocks), total, opts.Parallel, opts.Model, rpmStr))
	if doneSoFar > 0 {
		okMsg(send, fmt.Sprintf("Resuming: %d/%d batches already done", doneSoFar, total))
	}
	progressMsg(send, doneSoFar*100/total)

	results := make([]string, total)
	for i := range batches {
		if t, ok := pf.Batches[batchKey(i+1)]; ok {
			results[i] = t
		}
	}

	doneSnapshot := make(map[string]bool, len(pf.Batches))
	for k := range pf.Batches {
		doneSnapshot[k] = true
	}

	var mu sync.Mutex
	completed := doneSoFar

	workCh := make(chan batchItem, total)
	errCh := make(chan error, total)
	var wg sync.WaitGroup

	parallel := opts.Parallel
	if parallel < 1 {
		parallel = 1
	}
	for range make([]struct{}, parallel) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range workCh {
				if ctx.Err() != nil {
					return
				}
				batchNum := b.index + 1
				label := fmt.Sprintf("Batch %d/%d", batchNum, total)
				logMsg(send, "Started  "+label)

				translated, err := translateChunk(ctx, send, rl, opts.APIKey, opts.Model, opts.Lang, opts.Temperature, b.blocks, label)
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					errCh <- fmt.Errorf("%s: %w", label, err)
					return
				}

				mu.Lock()
				results[b.index] = translated
				pf.Batches[batchKey(batchNum)] = translated
				completed++
				pct := completed * 100 / total
				if saveErr := saveProgress(srtFile, pf); saveErr != nil {
					warnMsg(send, fmt.Sprintf("Warning: save progress: %v", saveErr))
				}
				mu.Unlock()

				okMsg(send, "Finished "+label)
				progressMsg(send, pct)
			}
		}()
	}

	go func() {
		for _, b := range batches {
			if doneSnapshot[batchKey(b.index+1)] {
				continue
			}
			select {
			case workCh <- b:
			case <-ctx.Done():
				close(workCh)
				return
			}
		}
		close(workCh)
	}()

	wg.Wait()
	close(errCh)

	if ctx.Err() != nil {
		return fmt.Errorf("cancelled")
	}
	var errs []string
	for e := range errCh {
		errs = append(errs, e.Error())
	}
	if len(errs) > 0 {
		return fmt.Errorf("translation failed:\n%s", strings.Join(errs, "\n"))
	}

	parts := make([]string, total)
	for i, r := range results {
		parts[i] = strings.TrimRight(r, "\r\n")
	}
	output := strings.Join(parts, "\r\n\r\n") + "\r\n"

	dir := filepath.Dir(srtFile)
	base := filepath.Base(srtFile)
	origExt := filepath.Ext(base)
	outExt := origExt
	switch strings.ToLower(origExt) {
	case ".vtt", ".ass", ".ssa":
		outExt = ".srt"
	}
	outPath := filepath.Join(dir, outputName(base, outExt, opts.Lang))

	bom := []byte{0xEF, 0xBB, 0xBF}
	if err := os.WriteFile(outPath, append(bom, []byte(output)...), 0644); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	deleteProgress(srtFile)
	progressMsg(send, 100)
	doneMsg(send, "Translation complete → "+outPath)
	return nil
}

// ─── Output naming ─────────────────────────────────────────────────────────────

// langCodes maps target-language names (English and Russian) to ISO 639-1 codes.
var langCodes = map[string]string{
	"russian": "ru", "русский": "ru",
	"english": "en", "английский": "en",
	"ukrainian": "uk", "украинский": "uk",
	"belarusian": "be", "белорусский": "be",
	"german": "de", "немецкий": "de",
	"french": "fr", "французский": "fr",
	"spanish": "es", "испанский": "es",
	"italian": "it", "итальянский": "it",
	"portuguese": "pt", "португальский": "pt",
	"polish": "pl", "польский": "pl",
	"czech": "cs", "чешский": "cs",
	"dutch": "nl", "нидерландский": "nl", "голландский": "nl",
	"swedish": "sv", "шведский": "sv",
	"norwegian": "no", "норвежский": "no",
	"danish": "da", "датский": "da",
	"finnish": "fi", "финский": "fi",
	"turkish": "tr", "турецкий": "tr",
	"greek": "el", "греческий": "el",
	"hebrew": "he", "иврит": "he",
	"arabic": "ar", "арабский": "ar",
	"persian": "fa", "farsi": "fa", "персидский": "fa",
	"hindi": "hi", "хинди": "hi",
	"chinese": "zh", "китайский": "zh",
	"japanese": "ja", "японский": "ja",
	"korean": "ko", "корейский": "ko",
	"vietnamese": "vi", "вьетнамский": "vi",
	"thai": "th", "тайский": "th",
	"indonesian": "id", "индонезийский": "id",
	"hungarian": "hu", "венгерский": "hu",
	"romanian": "ro", "румынский": "ro",
	"bulgarian": "bg", "болгарский": "bg",
	"serbian": "sr", "сербский": "sr",
	"croatian": "hr", "хорватский": "hr",
	"georgian": "ka", "грузинский": "ka",
	"armenian": "hy", "армянский": "hy",
	"kazakh": "kk", "казахский": "kk",
	"uzbek": "uz", "узбекский": "uz",
}

var reLangCode = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,4})?$`)
var reNonSuffix = regexp.MustCompile(`[^\p{L}\p{N}-]+`)

// langSuffix turns the user's target-language input into a filename suffix:
// known names → ISO code ("German" → "de"), codes pass through ("pt-BR" → "pt-br"),
// anything else → sanitised lowercase name ("Old English" → "old-english").
func langSuffix(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if l == "" {
		return "ru"
	}
	if code, ok := langCodes[l]; ok {
		return code
	}
	if reLangCode.MatchString(l) {
		return l
	}
	s := strings.Trim(reNonSuffix.ReplaceAllString(l, "-"), "-")
	if s == "" {
		return "translated"
	}
	return s
}

// sourceLangSuffixes are stripped from the input name before adding the target suffix,
// so "Movie.sub.1.eng.srt" → "Movie.sub.1.de.srt" rather than "Movie.sub.1.eng.de.srt".
var sourceLangSuffixes = []string{".eng", ".en"}

func outputName(base, outExt, lang string) string {
	nameNoExt := strings.TrimSuffix(base, filepath.Ext(base))
	lower := strings.ToLower(nameNoExt)
	for _, suf := range sourceLangSuffixes {
		if strings.HasSuffix(lower, suf) {
			nameNoExt = nameNoExt[:len(nameNoExt)-len(suf)]
			break
		}
	}
	return nameNoExt + "." + langSuffix(lang) + outExt
}

// ─── ffprobe / ffmpeg ──────────────────────────────────────────────────────────

type subtitleStream struct {
	Index      int    `json:"index"`
	SelectionN int    `json:"selection_n"`
	Codec      string `json:"codec"`
	Language   string `json:"language"`
	Title      string `json:"title"`
}

func probeVideo(ctx context.Context, videoFile string) ([]subtitleStream, error) {
	out, err := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-select_streams", "s",
		"-show_entries", "stream=index,codec_name:stream_tags=language,title",
		"-of", "json",
		videoFile,
	).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("ffprobe: %s", string(ee.Stderr))
		}
		return nil, fmt.Errorf("ffprobe: %w", err)
	}

	var raw struct {
		Streams []struct {
			Index     int    `json:"index"`
			CodecName string `json:"codec_name"`
			Tags      struct {
				Language string `json:"language"`
				Title    string `json:"title"`
			} `json:"tags"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parse ffprobe: %w", err)
	}

	streams := make([]subtitleStream, len(raw.Streams))
	for i, s := range raw.Streams {
		lang := s.Tags.Language
		if lang == "" {
			lang = "und"
		}
		streams[i] = subtitleStream{
			Index:      s.Index,
			SelectionN: i + 1,
			Codec:      s.CodecName,
			Language:   lang,
			Title:      s.Tags.Title,
		}
	}
	return streams, nil
}

func subtitleExtension(codec string) string {
	switch strings.ToLower(codec) {
	case "ass", "ssa":
		return ".ass"
	case "webvtt":
		return ".vtt"
	case "hdmv_pgs_subtitle":
		return ".sup"
	case "dvd_subtitle":
		return ".sub"
	default:
		return ".srt"
	}
}

func subtitleCodecArgs(codec string) []string {
	switch strings.ToLower(codec) {
	case "hdmv_pgs_subtitle", "dvd_subtitle", "ass", "ssa":
		return []string{"-c:s", "copy"}
	case "webvtt":
		return []string{"-c:s", "webvtt"}
	default:
		return []string{"-c:s", "srt"}
	}
}

var reInvalidFN = regexp.MustCompile(`[\\/:*?"<>|]`)
var reSpaces = regexp.MustCompile(`\s+`)

func cleanName(s string) string {
	s = strings.TrimSpace(s)
	s = reInvalidFN.ReplaceAllString(s, "_")
	s = reSpaces.ReplaceAllString(s, " ")
	return s
}

type lineWriter struct {
	send sender
	buf  strings.Builder
}

func (lw *lineWriter) Write(p []byte) (int, error) {
	lw.buf.Write(p)
	s := lw.buf.String()
	for {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(s[:i], "\r")
		if line != "" {
			lower := strings.ToLower(line)
			if strings.Contains(lower, "error") || strings.Contains(lower, "invalid") || strings.Contains(lower, "failed") {
				warnMsg(lw.send, "[ffmpeg] "+line)
			}
		}
		s = s[i+1:]
	}
	lw.buf.Reset()
	lw.buf.WriteString(s)
	return len(p), nil
}

func doExtract(ctx context.Context, send sender, videoFile string, stream subtitleStream) (string, error) {
	ext := subtitleExtension(stream.Codec)
	codecArgs := subtitleCodecArgs(stream.Codec)

	dir := filepath.Dir(videoFile)
	base := strings.TrimSuffix(filepath.Base(videoFile), filepath.Ext(videoFile))

	lang := cleanName(stream.Language)
	if lang == "" {
		lang = "und"
	}
	n := stream.SelectionN
	if n < 1 {
		n = stream.Index
	}
	suffixParts := []string{"sub", strconv.Itoa(n), lang}
	if t := cleanName(stream.Title); t != "" {
		suffixParts = append(suffixParts, t)
	}
	outName := base + "." + strings.Join(suffixParts, ".") + ext
	outPath := filepath.Join(dir, outName)

	logMsg(send, fmt.Sprintf("Extracting stream 0:%d (%s / %s) → %s", stream.Index, stream.Codec, stream.Language, outPath))

	args := []string{"-y", "-i", videoFile, "-map", fmt.Sprintf("0:%d", stream.Index)}
	args = append(args, codecArgs...)
	args = append(args, outPath)

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Stderr = &lineWriter{send: send}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("ffmpeg failed: %w", err)
	}
	return outPath, nil
}

// ─── API key ───────────────────────────────────────────────────────────────────

func loadAPIKey() string {
	if v := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(home, ".openai_key"))
	if err != nil {
		return ""
	}
	s := strings.TrimPrefix(string(data), "\xEF\xBB\xBF")
	return strings.TrimSpace(s)
}

func maskKey(k string) string {
	if len(k) <= 8 {
		return "****"
	}
	return k[:4] + "****" + k[len(k)-4:]
}

func handleKey(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		var source, masked string
		if v := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); v != "" {
			source = "env"
			masked = maskKey(v)
		} else {
			home, _ := os.UserHomeDir()
			data, err := os.ReadFile(filepath.Join(home, ".openai_key"))
			if err == nil {
				v := strings.TrimSpace(strings.TrimPrefix(string(data), "\xEF\xBB\xBF"))
				if v != "" {
					source = "file"
					masked = maskKey(v)
				} else {
					source = "none"
				}
			} else {
				source = "none"
			}
		}
		writeJSON(w, map[string]string{"source": source, "masked": masked})

	case http.MethodPost:
		var req struct {
			Key string `json:"key"`
		}
		if err := decodeJSON(r, &req); err != nil {
			http.Error(w, "bad JSON", http.StatusBadRequest)
			return
		}
		key := strings.TrimSpace(req.Key)
		if key == "" {
			http.Error(w, "key cannot be empty", http.StatusBadRequest)
			return
		}
		home, err := os.UserHomeDir()
		if err != nil {
			http.Error(w, "cannot determine home dir: "+err.Error(), http.StatusInternalServerError)
			return
		}
		bom := []byte{0xEF, 0xBB, 0xBF}
		if err := os.WriteFile(filepath.Join(home, ".openai_key"), append(bom, []byte(key)...), 0600); err != nil {
			http.Error(w, "write key: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})

	default:
		http.Error(w, "GET or POST required", http.StatusMethodNotAllowed)
	}
}

// ─── Job management ────────────────────────────────────────────────────────────

var (
	jobMu      sync.Mutex
	jobCancel  context.CancelFunc
	jobRunning bool
)

func newJob() (context.Context, bool) {
	jobMu.Lock()
	defer jobMu.Unlock()
	if jobRunning {
		return nil, false
	}
	jobRunning = true
	ctx, cancel := context.WithCancel(context.Background())
	jobCancel = cancel
	return ctx, true
}

func finishJob() {
	jobMu.Lock()
	defer jobMu.Unlock()
	jobRunning = false
	if jobCancel != nil {
		jobCancel()
		jobCancel = nil
	}
}

// ─── SSE job runner ────────────────────────────────────────────────────────────

func runSSEJob(w http.ResponseWriter, name string, fn func(context.Context, sender) error) {
	ctx, ok := newJob()
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"error":"a job is already running — cancel it first"}`))
		return
	}
	defer finishJob()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher, canFlush := w.(http.Flusher)
	var sendMu sync.Mutex
	send := func(ev sseEvent) {
		data, err := json.Marshal(ev)
		if err != nil {
			return
		}
		sendMu.Lock()
		fmt.Fprintf(w, "data: %s\n\n", data)
		if canFlush {
			flusher.Flush()
		}
		sendMu.Unlock()
	}

	keepCtx, keepCancel := context.WithCancel(context.Background())
	defer keepCancel()
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				sendMu.Lock()
				fmt.Fprintf(w, ": keepalive\n\n")
				if canFlush {
					flusher.Flush()
				}
				sendMu.Unlock()
			case <-keepCtx.Done():
				return
			}
		}
	}()

	defer func() {
		if r := recover(); r != nil {
			log.Printf("[%s] panic: %v", name, r)
			errorMsg(send, fmt.Sprintf("panic in %s: %v", name, r))
		}
	}()

	log.Printf("[%s] started", name)
	if err := fn(ctx, send); err != nil {
		if ctx.Err() != nil {
			log.Printf("[%s] cancelled", name)
			errorMsg(send, "Job cancelled.")
		} else {
			log.Printf("[%s] error: %v", name, err)
			errorMsg(send, err.Error())
		}
	} else {
		log.Printf("[%s] done", name)
	}
}

// ─── Helpers ───────────────────────────────────────────────────────────────────

func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(v)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func buildOpts(model, lang string, parallel, batchSize int, temperature float64, rpm int) (translateOpts, error) {
	key := loadAPIKey()
	if key == "" {
		return translateOpts{}, fmt.Errorf("OpenAI API key not found — set OPENAI_API_KEY or create ~/.openai_key")
	}
	if model == "" {
		model = "gpt-5.6-luna"
	}
	if lang == "" {
		lang = "Russian"
	}
	if parallel < 1 {
		parallel = 16
	}
	if batchSize < 1 {
		batchSize = 80
	}
	var temp *float64
	if !strings.HasPrefix(strings.ToLower(model), "gpt-5") {
		t := temperature
		if t == 0 {
			t = 0.2
		}
		temp = &t
	}
	return translateOpts{APIKey: key, Model: model, Lang: lang, Parallel: parallel, BatchSize: batchSize, Temperature: temp, RPM: rpm}, nil
}

// ─── HTTP handlers ─────────────────────────────────────────────────────────────

func handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(indexHTML)
}

func handleBrowse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	filter := r.URL.Query().Get("filter")
	multi := r.URL.Query().Get("multi") == "1"

	var psTitle, psFilter string
	switch filter {
	case "srt":
		psTitle = "Select subtitle files"
		psFilter = "Subtitle files (*.srt;*.vtt;*.ass;*.ssa)|*.srt;*.vtt;*.ass;*.ssa|All files (*.*)|*.*"
	default:
		psTitle = "Select video files"
		psFilter = "Video files|*.mkv;*.mp4;*.avi;*.mov;*.m4v;*.webm|All files (*.*)|*.*"
	}

	var script string
	if multi {
		script = fmt.Sprintf(
			`Add-Type -AssemblyName System.Windows.Forms; `+
				`$d = New-Object System.Windows.Forms.OpenFileDialog; `+
				`$d.Title = "%s"; `+
				`$d.Filter = "%s"; `+
				`$d.Multiselect = $true; `+
				`if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { $d.FileNames | ForEach-Object { Write-Output $_ } }`,
			psTitle, psFilter,
		)
	} else {
		script = fmt.Sprintf(
			`Add-Type -AssemblyName System.Windows.Forms; `+
				`$d = New-Object System.Windows.Forms.OpenFileDialog; `+
				`$d.Title = "%s"; `+
				`$d.Filter = "%s"; `+
				`if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { Write-Output $d.FileName }`,
			psTitle, psFilter,
		)
	}

	out, err := exec.CommandContext(r.Context(), "powershell", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		http.Error(w, "dialog error: "+err.Error(), http.StatusInternalServerError)
		return
	}

	if multi {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		var paths []string
		for _, l := range lines {
			l = strings.TrimSpace(strings.TrimRight(l, "\r"))
			if l != "" {
				paths = append(paths, l)
			}
		}
		writeJSON(w, map[string]any{"paths": paths})
	} else {
		writeJSON(w, map[string]string{"path": strings.TrimSpace(string(out))})
	}
}

func handleStatus(w http.ResponseWriter, r *http.Request) {
	jobMu.Lock()
	running := jobRunning
	jobMu.Unlock()
	writeJSON(w, map[string]bool{"running": running})
}

func handleProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		VideoFile string `json:"video_file"`
	}
	if err := decodeJSON(r, &req); err != nil || req.VideoFile == "" {
		http.Error(w, "video_file required", http.StatusBadRequest)
		return
	}
	log.Printf("[probe] %s", req.VideoFile)
	streams, err := probeVideo(r.Context(), req.VideoFile)
	if err != nil {
		log.Printf("[probe] error: %v", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("[probe] found %d subtitle streams", len(streams))
	writeJSON(w, map[string]any{"streams": streams})
}

func handleCheckResume(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SRTFile string `json:"srt_file"`
	}
	if err := decodeJSON(r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	pf, _ := loadProgress(req.SRTFile)
	if pf == nil || len(pf.Batches) == 0 {
		writeJSON(w, map[string]any{"has_progress": false})
		return
	}
	writeJSON(w, map[string]any{"has_progress": true, "done": len(pf.Batches), "total": pf.Total})
}

type batchReqItem struct {
	SRTFile     string `json:"srt_file,omitempty"`
	VideoFile   string `json:"video_file,omitempty"`
	StreamIndex int    `json:"stream_index"`
	SelectionN  int    `json:"selection_n"`
	Codec       string `json:"codec"`
	Language    string `json:"language"`
	Title       string `json:"title"`
}

func handleBatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Items         []batchReqItem `json:"items"`
		Model         string         `json:"model"`
		Lang          string         `json:"lang"`
		Parallel      int            `json:"parallel"`
		BatchSize     int            `json:"batch_size"`
		Temperature   float64        `json:"temperature"`
		RPM           int            `json:"rpm"`
		FileParallel  int            `json:"file_parallel"`
	}
	if err := decodeJSON(r, &req); err != nil || len(req.Items) == 0 {
		http.Error(w, "items required", http.StatusBadRequest)
		return
	}
	if req.FileParallel < 1 {
		req.FileParallel = 3
	}
	log.Printf("[batch] %d items file_parallel=%d rpm=%d", len(req.Items), req.FileParallel, req.RPM)
	runSSEJob(w, "batch", func(ctx context.Context, send sender) error {
		opts, err := buildOpts(req.Model, req.Lang, req.Parallel, req.BatchSize, req.Temperature, req.RPM)
		if err != nil {
			return err
		}
		// One shared rate-limiter so file_parallel * parallel goroutines respect the RPM cap together.
		rl := newRLBucket(opts.RPM)

		n := len(req.Items)
		var mu sync.Mutex
		failed := 0
		completed := 0

		sem := make(chan struct{}, req.FileParallel)
		var wg sync.WaitGroup

		for i, item := range req.Items {
			if ctx.Err() != nil {
				break
			}
			sem <- struct{}{}
			wg.Add(1)
			go func(i int, item batchReqItem) {
				defer wg.Done()
				defer func() { <-sem }()

				fileStatusMsg(send, i, "running", "")
				wSend := wrapSendForFile(send, i)

				var srtPath string
				if item.VideoFile != "" {
					logMsg(wSend, fmt.Sprintf("── %d/%d: %s ──", i+1, n, filepath.Base(item.VideoFile)))
					stream := subtitleStream{
						Index: item.StreamIndex, SelectionN: item.SelectionN,
						Codec: item.Codec, Language: item.Language, Title: item.Title,
					}
					var extractErr error
					srtPath, extractErr = doExtract(ctx, wSend, item.VideoFile, stream)
					if extractErr != nil {
						if ctx.Err() == nil {
							fileStatusMsg(send, i, "failed", extractErr.Error())
							warnMsg(send, fmt.Sprintf("Extract failed [%d/%d]: %v", i+1, n, extractErr))
						}
						mu.Lock()
						failed++
						mu.Unlock()
						return
					}
				} else {
					srtPath = item.SRTFile
					logMsg(wSend, fmt.Sprintf("── %d/%d: %s ──", i+1, n, filepath.Base(item.SRTFile)))
				}

				if translateErr := doTranslate(ctx, wSend, rl, srtPath, opts); translateErr != nil {
					if ctx.Err() == nil {
						fileStatusMsg(send, i, "failed", translateErr.Error())
						warnMsg(send, fmt.Sprintf("Translate failed [%d/%d]: %v", i+1, n, translateErr))
					}
					mu.Lock()
					failed++
					mu.Unlock()
					return
				}

				fileStatusMsg(send, i, "done", "")
				mu.Lock()
				completed++
				pct := completed * 100 / n
				mu.Unlock()
				progressMsg(send, pct)
			}(i, item)
		}

		wg.Wait()

		if ctx.Err() != nil {
			return fmt.Errorf("cancelled")
		}
		progressMsg(send, 100)
		if failed > 0 {
			doneMsg(send, fmt.Sprintf("Batch done — %d/%d succeeded, %d failed", n-failed, n, failed))
		} else {
			doneMsg(send, fmt.Sprintf("Batch complete — all %d file(s) done", n))
		}
		return nil
	})
}

func handleCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	jobMu.Lock()
	defer jobMu.Unlock()
	if jobCancel != nil {
		jobCancel()
		writeJSON(w, map[string]string{"status": "cancelled"})
	} else {
		writeJSON(w, map[string]string{"status": "no job running"})
	}
}

// ─── main ──────────────────────────────────────────────────────────────────────

func main() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		os.Exit(1)
	}

	addr := ln.Addr().String()
	url := "http://" + addr

	mux := http.NewServeMux()
	mux.HandleFunc("/", handleIndex)
	mux.HandleFunc("/api/browse", handleBrowse)
	mux.HandleFunc("/api/status", handleStatus)
	mux.HandleFunc("/api/probe", handleProbe)
	mux.HandleFunc("/api/check-resume", handleCheckResume)
	mux.HandleFunc("/api/batch", handleBatch)
	mux.HandleFunc("/api/cancel", handleCancel)
	mux.HandleFunc("/api/key", handleKey)

	fmt.Printf("SubTool at %s\n", url)
	fmt.Println("Press Ctrl+C to exit.")

	go func() {
		time.Sleep(300 * time.Millisecond)
		exec.Command("cmd", "/c", "start", "", url).Start()
	}()

	srv := &http.Server{
		Handler:     mux,
		ReadTimeout: 10 * time.Second,
		IdleTimeout: 120 * time.Second,
		// WriteTimeout: 0 — must be unset for SSE streaming
	}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "server: %v\n", err)
		os.Exit(1)
	}
}
