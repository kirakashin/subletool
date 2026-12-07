package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/kirakashin/subletool/internal/events"
	"github.com/kirakashin/subletool/internal/library"
	"github.com/kirakashin/subletool/internal/media"
	"github.com/kirakashin/subletool/internal/subs"
	"github.com/kirakashin/subletool/internal/translate"
)

// library returns the show knowledge base, or nil when settings aren't persisted (tests).
func (s *Server) library() *library.Library {
	if s.configDir == "" {
		return nil
	}
	return library.Open(filepath.Join(s.configDir, "library"))
}

// batch is one /api/batch job. It runs in stages so that all episodes of a show share one
// glossary: 1) resolve shows, 2) extract subtitles from videos, 3) one glossary pass per
// show over all of its episodes in the queue (extending the library), 4) translate,
// recording each translated episode in the library.
type batch struct {
	send    events.Sink
	ctx     context.Context
	stopAll context.CancelCauseFunc
	items   []batchItem
	opts    translate.Options
	rl      *translate.RateLimiter
	par     int
	lib     *library.Library
	lang    string // language code for the library (subs.LangSuffix)

	srt   []string                    // subtitle file per item (after extraction)
	show  []string                    // library show id per item ("" = none)
	names map[string]string           // show id → display name
	know  map[string]library.Glossary // show id → glossary for this run

	mu     sync.Mutex
	failed []bool
	done   int
}

func (s *Server) runBatch(jobCtx context.Context, send events.Sink, items []batchItem, opts translate.Options, fileParallel int) error {
	// A fatal API error (bad key, exhausted quota, unknown model) fails every file the same
	// way, so it stops the whole queue instead of burning requests on the rest.
	ctx, stopAll := context.WithCancelCause(jobCtx)
	defer stopAll(nil)
	b := &batch{send: send, ctx: ctx, stopAll: stopAll, items: items, opts: opts, par: fileParallel,
		lib: s.library(), lang: subs.LangSuffix(opts.Lang),
		srt: make([]string, len(items)), show: make([]string, len(items)), failed: make([]bool, len(items)),
		names: map[string]string{}, know: map[string]library.Glossary{}}
	b.rl = translate.NewRateLimiter(opts.RPM)
	defer b.rl.Stop()

	b.resolveShows()
	b.extract()
	b.showGlossaries()
	b.translate()

	if cause := context.Cause(ctx); cause != nil && jobCtx.Err() == nil {
		return fmt.Errorf("очередь остановлена: %w", cause) // fatal API error
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	n, failed := len(items), 0
	for _, f := range b.failed {
		if f {
			failed++
		}
	}
	send.Progress(100)
	if failed > 0 {
		send.Done(fmt.Sprintf("Готово: %d из %d, с ошибкой: %d", n-failed, n, failed))
	} else {
		send.Done(fmt.Sprintf("Готово: все %d", n))
	}
	return nil
}

func (b *batch) fail(i int, stage string, err error) {
	b.mu.Lock()
	b.failed[i] = true
	b.mu.Unlock()
	if b.ctx.Err() == nil {
		b.send.FileStatus(i, "failed", err.Error())
		b.send.Warn(fmt.Sprintf("%s: ошибка [%d/%d]: %v", stage, i+1, len(b.items), err))
	}
	if errors.Is(err, translate.ErrFatal) {
		b.stopAll(err)
	}
}

// pending lists the items that haven't failed (empty once the job is cancelled).
func (b *batch) pending() []int {
	b.mu.Lock()
	defer b.mu.Unlock()
	var idx []int
	for i := range b.items {
		if !b.failed[i] && b.ctx.Err() == nil {
			idx = append(idx, i)
		}
	}
	return idx
}

// each runs fn for the given items, b.par at a time; a panic fails that item only.
func (b *batch) each(idx []int, fn func(i int)) {
	sem := make(chan struct{}, b.par)
	var wg sync.WaitGroup
	for _, i := range idx {
		if b.ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		safeGo(&wg, func(p any) { b.fail(i, "Внутренняя ошибка", fmt.Errorf("%v", p)) }, func() {
			defer func() { <-sem }()
			fn(i)
		})
	}
	wg.Wait()
}

// resolveShows creates new shows and remembers file-name aliases. Library problems never
// stop the queue: such a file is translated without the knowledge base.
func (b *batch) resolveShows() {
	if b.lib == nil {
		return
	}
	created := map[string]string{} // new show name → id: one show even for many episodes
	for i, it := range b.items {
		switch {
		case it.ShowID != "":
			sh, err := b.lib.Get(it.ShowID)
			if err != nil {
				b.send.Warn(fmt.Sprintf("Сериал %q не найден в базе — файл %d без базы знаний", it.ShowID, i+1))
				continue
			}
			b.lib.AddAlias(sh.ID, it.ShowAlias)
			b.show[i], b.names[sh.ID] = sh.ID, sh.Name
		case it.ShowName != "":
			id, ok := created[it.ShowName]
			if !ok {
				sh, err := b.lib.Create(it.ShowName, it.ShowAlias)
				if err != nil {
					b.send.Warn(fmt.Sprintf("Не удалось создать сериал %q: %v", it.ShowName, err))
					continue
				}
				id, created[it.ShowName] = sh.ID, sh.ID
				b.names[id] = sh.Name
				b.send.OK(fmt.Sprintf("В базу добавлен сериал «%s»", sh.Name))
			}
			b.show[i] = id
		}
	}
}

func (b *batch) extract() {
	var videos []int
	for i, it := range b.items {
		if it.VideoFile == "" {
			b.srt[i] = it.SRTFile
		} else {
			videos = append(videos, i)
		}
	}
	b.each(videos, func(i int) {
		it := b.items[i]
		b.send.FileStatus(i, "running", "")
		log := b.send.ForFile(i)
		log.Log(fmt.Sprintf("── %d/%d: %s ── извлекаю дорожку", i+1, len(b.items), filepath.Base(it.VideoFile)))
		path, err := media.Extract(b.ctx, log, it.VideoFile, it.stream())
		if err != nil {
			b.fail(i, "Извлечение", err)
			return
		}
		b.srt[i] = path
	})
}

// showGlossaries runs one glossary pass per show over all of its episodes in the queue,
// starting from the library, and saves what it adds.
func (b *batch) showGlossaries() {
	groups := map[string][]int{}
	var order []string
	for _, i := range b.pending() {
		if id := b.show[i]; id != "" {
			if groups[id] == nil {
				order = append(order, id)
			}
			groups[id] = append(groups[id], i)
		}
	}
	for _, id := range order {
		if b.ctx.Err() != nil {
			return
		}
		k, err := b.lib.Knowledge(id, b.lang)
		if err != nil {
			b.send.Warn(fmt.Sprintf("База «%s» не читается: %v", b.names[id], err))
			continue
		}
		var eps [][]subs.Block
		for _, i := range groups[id] {
			raw, err := os.ReadFile(b.srt[i])
			if err != nil {
				continue
			}
			if blocks, _, err := subs.Parse(b.srt[i], raw); err == nil {
				eps = append(eps, blocks)
			}
		}
		b.send.Log(fmt.Sprintf("Сериал «%s»: в базе %d персонажей и %d терминов, переведено серий: %d; ищу новое в %d сер.…",
			b.names[id], len(k.Glossary.Characters), len(k.Glossary.Terms), len(k.Episodes), len(eps)))
		o := b.opts
		o.Stats = &translate.Stats{}
		g, err := translate.BuildShowGlossary(b.ctx, b.rl, o, b.names[id], eps, k.Glossary)
		switch {
		case err == nil:
			merged, err := b.lib.AddGlossary(id, b.lang, g)
			if err != nil {
				b.send.Warn(fmt.Sprintf("Не удалось сохранить базу «%s»: %v", b.names[id], err))
				merged = library.Merge(k.Glossary, g)
			}
			b.know[id] = merged
			b.send.OK(fmt.Sprintf("База «%s»: +%d персонажей, +%d терминов (всего %d / %d) · %s", b.names[id],
				len(merged.Characters)-len(k.Glossary.Characters), len(merged.Terms)-len(k.Glossary.Terms),
				len(merged.Characters), len(merged.Terms), o.Stats))
		case errors.Is(err, translate.ErrFatal):
			b.stopAll(err)
			return
		case b.ctx.Err() != nil:
			return
		default:
			b.send.Warn(fmt.Sprintf("Глоссарий сезона не получился (%v) — беру то, что уже есть в базе", err))
			b.know[id] = k.Glossary
		}
	}
}

func (b *batch) translate() {
	b.each(b.pending(), func(i int) {
		it := b.items[i]
		b.send.FileStatus(i, "running", "")
		log := b.send.ForFile(i)
		if it.VideoFile == "" {
			log.Log(fmt.Sprintf("── %d/%d: %s ──", i+1, len(b.items), filepath.Base(it.SRTFile)))
		}
		o := b.opts
		if g, ok := b.know[b.show[i]]; ok {
			o.Knowledge = &g
		}
		if _, err := translate.File(b.ctx, log, b.rl, b.srt[i], o); err != nil {
			b.fail(i, "Перевод", err)
			return
		}
		if id := b.show[i]; id != "" {
			orig := it.VideoFile
			if orig == "" {
				orig = it.SRTFile
			}
			_, code := library.ParseName(orig)
			if err := b.lib.RecordEpisode(id, b.lang, code, orig); err != nil {
				log.Warn(fmt.Sprintf("Не удалось записать серию в базу: %v", err))
			}
		}
		b.send.FileStatus(i, "done", "")
		b.mu.Lock()
		b.done++
		pct := b.done * 100 / len(b.items)
		b.mu.Unlock()
		b.send.Progress(pct)
	})
}
