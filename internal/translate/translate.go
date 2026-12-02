// Package translate translates subtitle files through the OpenAI chat completions API.
package translate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kirakashin/subtool/internal/events"
	"github.com/kirakashin/subtool/internal/subs"
)

// Options configures a translation job. Use NewOptions to apply defaults.
type Options struct {
	APIKey      string
	Model       string
	Lang        string
	Parallel    int      // concurrent batches per file
	BatchSize   int      // blocks per request
	Temperature *float64 // nil = omit from request (gpt-5* models reject it)
	RPM         int      // requests per minute across the whole job; 0 = unlimited
}

const (
	DefaultModel     = "gpt-5.6-luna"
	DefaultLang      = "Russian"
	DefaultParallel  = 16
	DefaultBatchSize = 80
)

// NewOptions fills in defaults. temperature == 0 means 0.2; it is dropped for gpt-5* models.
func NewOptions(apiKey, model, lang string, parallel, batchSize int, temperature float64, rpm int) Options {
	if model == "" {
		model = DefaultModel
	}
	if lang == "" {
		lang = DefaultLang
	}
	if parallel < 1 {
		parallel = DefaultParallel
	}
	if batchSize < 1 {
		batchSize = DefaultBatchSize
	}
	var temp *float64
	if !strings.HasPrefix(strings.ToLower(model), "gpt-5") {
		t := temperature
		if t == 0 {
			t = 0.2
		}
		temp = &t
	}
	return Options{APIKey: apiKey, Model: model, Lang: lang, Parallel: parallel, BatchSize: batchSize, Temperature: temp, RPM: rpm}
}

// attemptsPerChunk is how many times a chunk is retried before it is split in half.
const attemptsPerChunk = 2

// translateChunk translates blocks, retrying and recursively halving the chunk on failure.
// Rate-limit responses wait and retry without counting as a failure.
func translateChunk(ctx context.Context, log events.Sink, rl *RateLimiter, opts Options, blocks []subs.Block, label string) (string, error) {
	chunkText := subs.JoinSRT(blocks)
	var lastErr error

	for failures := 0; failures < attemptsPerChunk; {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		raw, err := callOpenAI(ctx, rl, opts, chunkText)
		if err != nil {
			var rle *rateLimitErr
			if errors.As(err, &rle) {
				log.Warn(fmt.Sprintf("%s rate limited — waiting %v…", label, rle.wait))
				select {
				case <-time.After(rle.wait):
				case <-ctx.Done():
					return "", ctx.Err()
				}
				continue
			}
			failures++
			lastErr = err
			log.Warn(fmt.Sprintf("%s attempt %d/%d API error: %v", label, failures, attemptsPerChunk, err))
			continue
		}
		translated, err := subs.ParseSRT(raw)
		if err == nil {
			err = subs.Validate(blocks, translated)
		} else {
			err = fmt.Errorf("parse: %w", err)
		}
		if err != nil {
			failures++
			lastErr = err
			log.Warn(fmt.Sprintf("%s attempt %d/%d: %v", label, failures, attemptsPerChunk, err))
			continue
		}
		return raw, nil
	}

	if len(blocks) > 1 {
		log.Warn(fmt.Sprintf("%s splitting in half after %d failures", label, attemptsPerChunk))
		mid := len(blocks) / 2
		left, err := translateChunk(ctx, log, rl, opts, blocks[:mid], label+"/L")
		if err != nil {
			return "", fmt.Errorf("left: %w", err)
		}
		right, err := translateChunk(ctx, log, rl, opts, blocks[mid:], label+"/R")
		if err != nil {
			return "", fmt.Errorf("right: %w", err)
		}
		return strings.TrimRight(left, "\r\n") + "\r\n\r\n" + strings.TrimRight(right, "\r\n") + "\r\n", nil
	}
	return "", fmt.Errorf("all retries failed: %w", lastErr)
}

// File translates srcFile (SRT/VTT/ASS) and writes the result next to it
// (see subs.OutputPath). Finished batches are checkpointed so an interrupted
// run resumes where it stopped. Returns the output path.
func File(ctx context.Context, log events.Sink, rl *RateLimiter, srcFile string, opts Options) (string, error) {
	raw, err := os.ReadFile(srcFile)
	if err != nil {
		return "", fmt.Errorf("read file: %w", err)
	}
	blocks, err := subs.Parse(srcFile, raw)
	if err != nil {
		return "", err
	}
	if len(blocks) == 0 {
		return "", fmt.Errorf("no subtitle blocks found")
	}

	type batch struct {
		index  int
		blocks []subs.Block
	}
	var batches []batch
	for i := 0; i < len(blocks); i += opts.BatchSize {
		end := min(i+opts.BatchSize, len(blocks))
		batches = append(batches, batch{index: len(batches), blocks: blocks[i:end]})
	}
	total := len(batches)

	pf, err := loadProgress(srcFile)
	if err != nil {
		log.Warn(fmt.Sprintf("Progress file unreadable (%v) — starting fresh", err))
		pf = nil
	}
	if pf != nil && pf.Total != total {
		log.Warn(fmt.Sprintf("Progress has %d batches but settings yield %d — starting fresh", pf.Total, total))
		pf = nil
	}
	if pf == nil {
		pf = &progressFile{Total: total, Batches: map[string]string{}}
	}

	doneSoFar := len(pf.Batches)
	rpmStr := "∞"
	if opts.RPM > 0 {
		rpmStr = strconv.Itoa(opts.RPM) + " RPM"
	}
	log.Log(fmt.Sprintf("Blocks: %d  Batches: %d  Parallel: %d  Model: %s  RPM limit: %s",
		len(blocks), total, opts.Parallel, opts.Model, rpmStr))
	if doneSoFar > 0 {
		log.OK(fmt.Sprintf("Resuming: %d/%d batches already done", doneSoFar, total))
	}
	log.Progress(doneSoFar * 100 / total)

	results := make([]string, total)
	alreadyDone := make(map[int]bool, len(pf.Batches))
	for i := range batches {
		if t, ok := pf.Batches[batchKey(i+1)]; ok {
			results[i] = t
			alreadyDone[i] = true
		}
	}

	var mu sync.Mutex
	completed := doneSoFar
	workCh := make(chan batch)
	errCh := make(chan error, total)
	var wg sync.WaitGroup

	for range max(opts.Parallel, 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range workCh {
				if ctx.Err() != nil {
					return
				}
				label := fmt.Sprintf("Batch %d/%d", b.index+1, total)
				log.Log("Started  " + label)

				translated, err := translateChunk(ctx, log, rl, opts, b.blocks, label)
				if err != nil {
					if ctx.Err() == nil {
						errCh <- fmt.Errorf("%s: %w", label, err)
					}
					continue
				}

				mu.Lock()
				results[b.index] = translated
				pf.Batches[batchKey(b.index+1)] = translated
				completed++
				pct := completed * 100 / total
				if saveErr := saveProgress(srcFile, pf); saveErr != nil {
					log.Warn(fmt.Sprintf("Warning: save progress: %v", saveErr))
				}
				mu.Unlock()

				log.OK("Finished " + label)
				log.Progress(pct)
			}
		}()
	}

feed:
	for _, b := range batches {
		if alreadyDone[b.index] {
			continue
		}
		select {
		case workCh <- b:
		case <-ctx.Done():
			break feed
		}
	}
	close(workCh)
	wg.Wait()
	close(errCh)

	if ctx.Err() != nil {
		return "", fmt.Errorf("cancelled")
	}
	var errs []string
	for e := range errCh {
		errs = append(errs, e.Error())
	}
	if len(errs) > 0 {
		return "", fmt.Errorf("translation failed:\n%s", strings.Join(errs, "\n"))
	}

	parts := make([]string, total)
	for i, r := range results {
		parts[i] = strings.TrimRight(r, "\r\n")
	}
	output := strings.Join(parts, "\r\n\r\n") + "\r\n"

	outPath := subs.OutputPath(srcFile, opts.Lang)
	if err := os.WriteFile(outPath, append([]byte("\xEF\xBB\xBF"), output...), 0644); err != nil {
		return "", fmt.Errorf("write output: %w", err)
	}
	deleteProgress(srcFile)
	log.Progress(100)
	log.Done("Translation complete → " + outPath)
	return outPath, nil
}
