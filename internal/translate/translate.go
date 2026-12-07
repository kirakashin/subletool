// Package translate translates subtitle files through the OpenAI chat completions API.
package translate

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kirakashin/subletool/internal/events"
	"github.com/kirakashin/subletool/internal/library"
	"github.com/kirakashin/subletool/internal/subs"
)

// Options configures a translation job. Use NewOptions to apply defaults.
type Options struct {
	APIKey      string
	Model       string
	Lang        string
	Parallel    int      // concurrent batches per file
	BatchSize   int      // blocks per request
	Temperature *float64 // nil = omit from request (models that reject it)
	RPM         int      // requests per minute across the whole job; 0 = unlimited
	Stats       *Stats   // optional: token usage is added here
	// Knowledge, if set, is the show's glossary from the library (already extended by the
	// season pass): the file uses its relevant part and skips its own glossary pass.
	Knowledge *library.Glossary
}

const (
	DefaultModel       = "gpt-6-luna"
	DefaultLang        = "Russian"
	DefaultParallel    = 16
	DefaultBatchSize   = 80
	DefaultTemperature = 0.2
)

// rejectsTemperature: reasoning models (gpt-5+, gpt-6, o-series, and anything newer)
// answer 400 when temperature is present, so it is sent only to the older gpt-4 / gpt-3.5 families.
func rejectsTemperature(model string) bool {
	m := strings.ToLower(model)
	for _, p := range []string{"gpt-4", "gpt-3.5"} {
		if strings.HasPrefix(m, p) {
			return false
		}
	}
	return true
}

// NewOptions fills in defaults. A nil temperature means 0.2 (an explicit 0 is kept);
// it is sent only to gpt-4* and gpt-3.5* models (see rejectsTemperature).
func NewOptions(apiKey, model, lang string, parallel, batchSize int, temperature *float64, rpm int) Options {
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
	if !rejectsTemperature(model) {
		t := DefaultTemperature
		if temperature != nil {
			t = *temperature
		}
		temp = &t
	}
	return Options{APIKey: apiKey, Model: model, Lang: lang, Parallel: parallel, BatchSize: batchSize, Temperature: temp, RPM: rpm}
}

// Tunables; variables so tests can shorten the waits.
var (
	attemptsPerChunk = 3                // tries per chunk before it is split in half
	backoffBase      = time.Second      // first retry delay; doubles each failure
	backoffMax       = 30 * time.Second // upper bound of one retry delay
	maxRateWaits     = 6                // consecutive 429 waits per chunk before it counts as a failure
	defaultRateWait  = 20 * time.Second // used when a 429 carries no Retry-After
	maxRateWait      = 2 * time.Minute  // upper bound of one 429 wait
)

// item is one source block waiting for translation; i is its index in the source.
type item struct {
	i int
	b subs.Block
}

// engine translates chunks and hands every successful piece to store.
type engine struct {
	log    events.Sink
	rl     *RateLimiter
	opts   Options
	src    []subs.Block // the whole source, for context lines
	system string       // per-file developer prompt (rules, title, glossary)
	store  func(items []item, out []subs.Block)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// backoff returns an exponentially growing delay with jitter for the n-th failure (1-based).
func backoff(n int) time.Duration {
	d := backoffBase << min(n-1, 10)
	if d > backoffMax || d <= 0 {
		d = backoffMax
	}
	return d/2 + rand.N(d/2+1)
}

// attempt makes one request and returns the parsed, validated translation of items.
func (e *engine) attempt(ctx context.Context, items []item) ([]subs.Block, error) {
	content, err := callOpenAI(ctx, e.rl, e.opts, chatRequest{
		Messages: batchMessages(e.src, items, e.system),
		Format:   linesFormat,
	})
	if err != nil {
		return nil, err
	}
	out, err := parseLines(content, items)
	if err != nil {
		return nil, fmt.Errorf("%v: %w", err, errBadOutput)
	}
	return out, nil
}

// translateChunk translates items, retrying; if the model keeps returning unusable output
// the chunk is split in half recursively. Every piece that succeeds is stored at once,
// so a failing half does not lose the other. Fatal API errors and cancellation return at once.
func (e *engine) translateChunk(ctx context.Context, items []item, label string) error {
	var lastErr error
	rateWaits := 0
	for failures := 0; failures < attemptsPerChunk; {
		if err := ctx.Err(); err != nil {
			return err
		}
		out, err := e.attempt(ctx, items)
		if err == nil {
			e.store(items, out)
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrFatal) {
			return err
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.RateLimited() {
			if rateWaits++; rateWaits <= maxRateWaits {
				wait := min(cmpOr(apiErr.RetryAfter, defaultRateWait), maxRateWait)
				e.log.Warn(fmt.Sprintf("%s rate limited — waiting %v…", label, wait))
				if err := sleep(ctx, wait); err != nil {
					return err
				}
				continue
			}
			rateWaits = 0 // waited long enough: count it as a failed attempt
		} else {
			rateWaits = 0
		}
		failures++
		lastErr = err
		e.log.Warn(fmt.Sprintf("%s attempt %d/%d: %v", label, failures, attemptsPerChunk, err))
		if failures < attemptsPerChunk && !errors.Is(err, errBadOutput) {
			if err := sleep(ctx, backoff(failures)); err != nil {
				return err
			}
		}
	}
	// Halving helps only when the model's output was the problem, not the transport or server.
	if len(items) > 1 && errors.Is(lastErr, errBadOutput) {
		e.log.Warn(fmt.Sprintf("%s splitting in half after %d failures", label, attemptsPerChunk))
		mid := len(items) / 2
		errL := e.translateChunk(ctx, items[:mid], label+"/L")
		if errors.Is(errL, ErrFatal) || ctx.Err() != nil {
			return errL
		}
		errR := e.translateChunk(ctx, items[mid:], label+"/R")
		return errors.Join(errL, errR)
	}
	return fmt.Errorf("all retries failed: %w", lastErr)
}

func cmpOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// samePath reports whether a and b name the same file.
func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}

// File translates srcFile (SRT/VTT/ASS) and writes the result next to it
// (see subs.OutputPath). Translated blocks are checkpointed so an interrupted
// run resumes where it stopped. Returns the output path.
// A fatal API error (see ErrFatal) stops the file at once and is returned wrapped.
func File(ctx context.Context, log events.Sink, rl *RateLimiter, srcFile string, opts Options) (string, error) {
	if opts.Stats == nil {
		opts.Stats = &Stats{} // per-file usage, logged at the end
	}
	raw, err := os.ReadFile(srcFile)
	if err != nil {
		return "", fmt.Errorf("read file: %w", err)
	}
	blocks, warning, err := subs.Parse(srcFile, raw)
	if err != nil {
		return "", err
	}
	if warning != "" {
		log.Warn(warning)
	}
	if len(blocks) == 0 {
		return "", fmt.Errorf("no subtitle blocks found")
	}
	outPath := subs.OutputPath(srcFile, opts.Lang)
	if samePath(srcFile, outPath) {
		return "", fmt.Errorf("output file would overwrite the source (%s): the source is probably already in the target language", filepath.Base(srcFile))
	}

	fp := fingerprint(blocks, opts.Lang)
	done, glossary, warn := loadProgress(srcFile, blocks, opts.Lang)
	if warn != "" {
		log.Warn(warn)
	}
	if done == nil {
		done = map[int]subs.Block{}
	}
	var pending []item
	total := 0
	for i, b := range blocks {
		if needsTranslation(b) {
			total++
			if _, ok := done[i]; !ok {
				pending = append(pending, item{i, b})
			}
		}
	}
	var batches [][]item
	for i := 0; i < len(pending); i += opts.BatchSize {
		batches = append(batches, pending[i:min(i+opts.BatchSize, len(pending))])
	}

	rpmStr := "∞"
	if opts.RPM > 0 {
		rpmStr = strconv.Itoa(opts.RPM) + " RPM"
	}
	log.Log(fmt.Sprintf("Blocks: %d  To translate: %d  Batches: %d  Parallel: %d  Model: %s  RPM limit: %s",
		len(blocks), len(pending), len(batches), opts.Parallel, opts.Model, rpmStr))
	if len(done) > 0 {
		log.OK(fmt.Sprintf("Resuming: %d/%d blocks already done", len(done), total))
	}
	pct := func() int {
		if total == 0 {
			return 100
		}
		return len(done) * 100 / total
	}
	log.Progress(pct())

	// Glossary pass: one request over the whole file so that parallel batches agree on names,
	// genders and forms of address. Reused from the progress file when resuming.
	title := titleFromPath(srcFile)
	if glossary == "" && len(pending) > 0 && !opts.Knowledge.Empty() {
		var all strings.Builder
		for _, b := range blocks {
			all.WriteString(b.Text + "\n")
		}
		rel := opts.Knowledge.Relevant(all.String())
		glossary = glossaryJSON(rel)
		log.Log(fmt.Sprintf("Glossary from the show library: %d characters, %d terms", len(rel.Characters), len(rel.Terms)))
	}
	if glossary == "" && len(pending) > 0 {
		log.Log("Building glossary (names, terms, forms of address)…")
		g, err := buildGlossary(ctx, rl, opts, title, blocks)
		switch {
		case err == nil:
			glossary = g
		case errors.Is(err, ErrFatal):
			return "", fmt.Errorf("glossary: %w", err)
		case ctx.Err() != nil:
			return "", fmt.Errorf("cancelled")
		default:
			log.Warn(fmt.Sprintf("Glossary failed (%v) — translating without it", err))
		}
	}

	fctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu       sync.Mutex // guards done and errs
		errs     []string
		fatalErr error
	)
	e := &engine{log: log, rl: rl, opts: opts, src: blocks, system: translatePrompt(opts.Lang, title, glossary)}
	e.store = func(items []item, out []subs.Block) {
		mu.Lock()
		defer mu.Unlock()
		for k, it := range items {
			done[it.i] = out[k]
		}
		if err := saveProgress(srcFile, fp, total, done, glossary); err != nil {
			log.Warn(fmt.Sprintf("Warning: save progress: %v", err))
		}
		log.Progress(pct())
	}

	// run translates one batch; a panic becomes an error instead of killing the program.
	run := func(items []item, label string) (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("internal error: %v", r)
			}
		}()
		return e.translateChunk(fctx, items, label)
	}

	workCh := make(chan []item)
	var wg sync.WaitGroup
	for range max(opts.Parallel, 1) {
		wg.Go(func() {
			for items := range workCh {
				if fctx.Err() != nil {
					continue
				}
				label := fmt.Sprintf("Blocks %d–%d", items[0].i+1, items[len(items)-1].i+1)
				log.Log("Started  " + label)
				err := run(items, label)
				switch {
				case err == nil:
					log.OK("Finished " + label)
				case fctx.Err() != nil && !errors.Is(err, ErrFatal):
					// cancelled: not a failure of this batch
				default:
					mu.Lock()
					if errors.Is(err, ErrFatal) {
						if fatalErr == nil {
							fatalErr = fmt.Errorf("%s: %w", label, err)
						}
						cancel()
					} else {
						errs = append(errs, fmt.Sprintf("%s: %v", label, err))
					}
					mu.Unlock()
				}
			}
		})
	}
feed:
	for _, items := range batches {
		select {
		case workCh <- items:
		case <-fctx.Done():
			break feed
		}
	}
	close(workCh)
	wg.Wait()

	if ctx.Err() != nil {
		return "", fmt.Errorf("cancelled")
	}
	if fatalErr != nil {
		return "", fatalErr
	}
	if len(errs) > 0 {
		return "", fmt.Errorf("translation failed:\n%s", strings.Join(errs, "\n"))
	}

	out := make([]subs.Block, len(blocks))
	for i, b := range blocks {
		out[i] = b // blocks without text pass through unchanged
		if t, ok := done[i]; ok {
			out[i] = t
		}
	}
	if err := subs.Validate(blocks, out); err != nil {
		return "", fmt.Errorf("internal check failed, output not written: %w", err)
	}
	data := append([]byte("\xEF\xBB\xBF"), subs.JoinSRT(out)...)
	if err := writeFileAtomic(outPath, data); err != nil {
		return "", fmt.Errorf("write output: %w", err)
	}
	deleteProgress(srcFile)
	log.Progress(100)
	if opts.Stats != nil {
		log.Log("Usage: " + opts.Stats.String())
	}
	log.Done("Translation complete → " + outPath)
	return outPath, nil
}
