package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kirakashin/subletool/internal/apikey"
	"github.com/kirakashin/subletool/internal/events"
	"github.com/kirakashin/subletool/internal/media"
	"github.com/kirakashin/subletool/internal/platform"
	"github.com/kirakashin/subletool/internal/subs"
	"github.com/kirakashin/subletool/internal/translate"
)

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	defer r.Body.Close()
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func requirePost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return false
	}
	return true
}

// allowPaths remembers files the user picked in the dialog.
func (s *Server) allowPaths(paths []string) {
	s.pathsMu.Lock()
	defer s.pathsMu.Unlock()
	for _, p := range paths {
		s.paths[filepath.Clean(p)] = true
	}
}

// checkPath accepts only files picked in the dialog, so the API can't be used to make
// ffmpeg or the translator read or write arbitrary paths.
func (s *Server) checkPath(p string) (string, error) {
	clean := filepath.Clean(p)
	s.pathsMu.Lock()
	ok := p != "" && s.paths[clean]
	s.pathsMu.Unlock()
	if !ok {
		return "", fmt.Errorf("файл не был выбран в SubLETool: %s", p)
	}
	return clean, nil
}

// POST /api/browse → {"files": [{"path", "kind": "video|subtitle|other"}]} (empty when cancelled).
// One dialog for both kinds; the UI decides the queue mode from the kinds.
func (s *Server) handleBrowse(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	paths, err := platform.PickFiles("Добавить видео или субтитры",
		platform.FileFilter{Name: "Видео и субтитры", Exts: append(append([]string{}, media.VideoExts...), media.SubtitleExts...)},
		platform.FileFilter{Name: "Видео", Exts: media.VideoExts},
		platform.FileFilter{Name: "Субтитры", Exts: media.SubtitleExts},
	)
	if err != nil {
		http.Error(w, "dialog error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.allowPaths(paths)
	type file struct {
		Path string     `json:"path"`
		Kind media.Kind `json:"kind"`
	}
	files := make([]file, len(paths))
	for i, p := range paths {
		files[i] = file{Path: p, Kind: media.KindOf(p)}
	}
	writeJSON(w, map[string]any{"files": files})
}

// GET /api/status → {"running": bool}
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]bool{"running": s.isJobRunning()})
}

// POST /api/probe {"video_file"} → {"streams": [...]}
func (s *Server) handleProbe(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var req struct {
		VideoFile string `json:"video_file"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	video, err := s.checkPath(req.VideoFile)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	log.Printf("[probe] %s", filepath.Base(video))
	streams, err := media.Probe(r.Context(), video)
	if err != nil {
		log.Printf("[probe] error: %v", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"streams": streams})
}

// POST /api/check-resume {"srt_file"} → {"has_progress", "done", "total"}
func (s *Server) handleCheckResume(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var req struct {
		SRTFile string `json:"srt_file"`
		Lang    string `json:"lang"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	src, err := s.checkPath(req.SRTFile)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	done, total := translate.ResumeState(src, req.Lang)
	writeJSON(w, map[string]any{"has_progress": done > 0, "done": done, "total": total})
}

// POST /api/output-name {"path", "lang", "stream"?} → {"extracted"?, "output"}: file names the job
// would write, so the UI can show them without duplicating the naming rules.
func (s *Server) handleOutputName(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var req struct {
		Path   string        `json:"path"`
		Lang   string        `json:"lang"`
		Stream *media.Stream `json:"stream"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	src, err := s.checkPath(req.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	resp := map[string]string{}
	if req.Stream != nil {
		src = media.OutputPath(src, *req.Stream)
		resp["extracted"] = filepath.Base(src)
	}
	resp["output"] = filepath.Base(subs.OutputPath(src, req.Lang))
	writeJSON(w, resp)
}

// GET /api/key → {"source": "env|file|none", "masked"}; POST {"key"} saves ~/.openai_key.
func (s *Server) handleKey(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		key, source := apikey.Lookup()
		masked := ""
		if key != "" {
			masked = "…" + key[max(0, len(key)-4):]
		}
		writeJSON(w, map[string]string{"source": source, "masked": masked})
	case http.MethodPost:
		var req struct {
			Key string `json:"key"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "bad JSON", http.StatusBadRequest)
			return
		}
		if err := apikey.Save(req.Key); err != nil {
			http.Error(w, "не удалось сохранить ключ: "+err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "GET or POST required", http.StatusMethodNotAllowed)
	}
}

// POST /api/cancel
func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.cancelJob() {
		writeJSON(w, map[string]string{"status": "cancelling"})
	} else {
		writeJSON(w, map[string]string{"status": "no job running"})
	}
}

// batchItem is either a subtitle file (SRTFile) or a video stream to extract first.
type batchItem struct {
	SRTFile     string `json:"srt_file,omitempty"`
	VideoFile   string `json:"video_file,omitempty"`
	StreamIndex int    `json:"stream_index"`
	SelectionN  int    `json:"selection_n"`
	Codec       string `json:"codec"`
	Language    string `json:"language"`
	Title       string `json:"title"`

	// Only used by /api/estimate (from the probe; see media.Stream).
	Cues      int     `json:"cues,omitempty"`
	TextBytes int     `json:"text_bytes,omitempty"`
	Duration  float64 `json:"duration,omitempty"`
}

func (it batchItem) stream() media.Stream {
	return media.Stream{Index: it.StreamIndex, SelectionN: it.SelectionN, Codec: it.Codec, Language: it.Language, Title: it.Title}
}

// checkSingleKind enforces the queue rule: either only videos or only subtitle files.
func checkSingleKind(items []batchItem) error {
	videos := 0
	for _, it := range items {
		switch {
		case it.VideoFile != "" && it.SRTFile != "":
			return fmt.Errorf("item has both video_file and srt_file")
		case it.VideoFile != "":
			videos++
		case it.SRTFile == "":
			return fmt.Errorf("item has neither video_file nor srt_file")
		}
	}
	if videos != 0 && videos != len(items) {
		return fmt.Errorf("в очереди и видео, и субтитры — оставьте что-то одно")
	}
	return nil
}

// checkOutputs rejects a queue where two items would write the same file
// (e.g. Movie.mkv and Movie.mp4, or a.srt and a.eng.srt into a.ru.srt).
func checkOutputs(items []batchItem, lang string) error {
	seen := map[string]string{}
	claim := func(out, owner string) error {
		key := strings.ToLower(out)
		if prev, ok := seen[key]; ok {
			return fmt.Errorf("%s и %s запишут один и тот же файл %s — уберите один из них",
				filepath.Base(prev), filepath.Base(owner), filepath.Base(out))
		}
		seen[key] = owner
		return nil
	}
	for _, it := range items {
		if it.VideoFile != "" {
			extracted := media.OutputPath(it.VideoFile, it.stream())
			if err := claim(extracted, it.VideoFile); err != nil {
				return err
			}
			if err := claim(subs.OutputPath(extracted, lang), it.VideoFile); err != nil {
				return err
			}
		} else if err := claim(subs.OutputPath(it.SRTFile, lang), it.SRTFile); err != nil {
			return err
		}
	}
	return nil
}

// POST /api/batch → SSE stream. Extracts (if needed) and translates every item,
// file_parallel files at a time, all sharing one RPM limiter.
func (s *Server) handleBatch(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var req struct {
		Items        []batchItem `json:"items"`
		Model        string      `json:"model"`
		Lang         string      `json:"lang"`
		Parallel     int         `json:"parallel"`
		BatchSize    int         `json:"batch_size"`
		Temperature  *float64    `json:"temperature"`
		RPM          int         `json:"rpm"`
		FileParallel int         `json:"file_parallel"`
	}
	if err := decodeJSON(w, r, &req); err != nil || len(req.Items) == 0 {
		http.Error(w, "items required", http.StatusBadRequest)
		return
	}
	for i, it := range req.Items {
		var err error
		if it.VideoFile != "" {
			req.Items[i].VideoFile, err = s.checkPath(it.VideoFile)
		} else {
			req.Items[i].SRTFile, err = s.checkPath(it.SRTFile)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
	}
	if err := checkSingleKind(req.Items); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := checkOutputs(req.Items, req.Lang); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.Parallel = clamp(req.Parallel, 1, 64)
	req.BatchSize = clamp(req.BatchSize, 1, 500)
	req.FileParallel = clamp(req.FileParallel, 1, 10)
	req.RPM = clamp(req.RPM, 0, 100000)
	var temperature *float64 // nil = translate's default
	if req.Temperature != nil {
		t := min(max(*req.Temperature, 0), 2)
		temperature = &t
	}
	log.Printf("[batch] %d items file_parallel=%d rpm=%d", len(req.Items), req.FileParallel, req.RPM)

	s.runSSEJob(w, "batch", func(jobCtx context.Context, send events.Sink) error {
		// A fatal API error (bad key, exhausted quota, unknown model) fails every file the same
		// way, so it stops the whole queue instead of burning requests on the rest.
		ctx, stopAll := context.WithCancelCause(jobCtx)
		defer stopAll(nil)
		key := apikey.Load()
		if key == "" {
			return errors.New("нет ключа OpenAI — добавьте его в настройках")
		}
		opts := translate.NewOptions(key, req.Model, req.Lang, req.Parallel, req.BatchSize, temperature, req.RPM)
		rl := translate.NewRateLimiter(opts.RPM)
		defer rl.Stop()

		n := len(req.Items)
		var mu sync.Mutex
		failed, completed := 0, 0
		sem := make(chan struct{}, req.FileParallel)
		var wg sync.WaitGroup

		for i, item := range req.Items {
			if ctx.Err() != nil {
				break
			}
			sem <- struct{}{}
			fail := func(stage string, err error) {
				if ctx.Err() == nil {
					send.FileStatus(i, "failed", err.Error())
					send.Warn(fmt.Sprintf("%s: ошибка [%d/%d]: %v", stage, i+1, n, err))
				}
				mu.Lock()
				failed++
				mu.Unlock()
			}
			safeGo(&wg, func(p any) { fail("Внутренняя ошибка", fmt.Errorf("%v", p)) }, func() {
				defer func() { <-sem }()
				send.FileStatus(i, "running", "")
				fileLog := send.ForFile(i)

				srtPath := item.SRTFile
				if item.VideoFile != "" {
					fileLog.Log(fmt.Sprintf("── %d/%d: %s ──", i+1, n, filepath.Base(item.VideoFile)))
					var err error
					srtPath, err = media.Extract(ctx, fileLog, item.VideoFile, item.stream())
					if err != nil {
						fail("Извлечение", err)
						return
					}
				} else {
					fileLog.Log(fmt.Sprintf("── %d/%d: %s ──", i+1, n, filepath.Base(item.SRTFile)))
				}

				if _, err := translate.File(ctx, fileLog, rl, srtPath, opts); err != nil {
					fail("Перевод", err)
					if errors.Is(err, translate.ErrFatal) {
						stopAll(err)
					}
					return
				}

				send.FileStatus(i, "done", "")
				mu.Lock()
				completed++
				pct := completed * 100 / n
				mu.Unlock()
				send.Progress(pct)
			})
		}
		wg.Wait()

		if cause := context.Cause(ctx); cause != nil && jobCtx.Err() == nil {
			return fmt.Errorf("очередь остановлена: %w", cause) // fatal API error
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		send.Progress(100)
		if failed > 0 {
			send.Done(fmt.Sprintf("Готово: %d из %d, с ошибкой: %d", n-failed, n, failed))
		} else {
			send.Done(fmt.Sprintf("Готово: все %d", n))
		}
		return nil
	})
}

func clamp(v, lo, hi int) int { return min(max(v, lo), hi) }
