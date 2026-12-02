package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"sync"

	"github.com/kirakashin/subtool/internal/apikey"
	"github.com/kirakashin/subtool/internal/events"
	"github.com/kirakashin/subtool/internal/media"
	"github.com/kirakashin/subtool/internal/platform"
	"github.com/kirakashin/subtool/internal/translate"
)

func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(v)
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

// POST /api/browse → {"files": [{"path", "kind": "video|subtitle|other"}]} (empty when cancelled).
// One dialog for both kinds; the UI decides the queue mode from the kinds.
func (s *Server) handleBrowse(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	paths, err := platform.PickFiles("Add video or subtitle files",
		platform.FileFilter{Name: "Video and subtitles", Exts: append(append([]string{}, media.VideoExts...), media.SubtitleExts...)},
		platform.FileFilter{Name: "Video", Exts: media.VideoExts},
		platform.FileFilter{Name: "Subtitles", Exts: media.SubtitleExts},
	)
	if err != nil {
		http.Error(w, "dialog error: "+err.Error(), http.StatusInternalServerError)
		return
	}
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
	if err := decodeJSON(r, &req); err != nil || req.VideoFile == "" {
		http.Error(w, "video_file required", http.StatusBadRequest)
		return
	}
	log.Printf("[probe] %s", req.VideoFile)
	streams, err := media.Probe(r.Context(), req.VideoFile)
	if err != nil {
		log.Printf("[probe] error: %v", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("[probe] found %d subtitle streams", len(streams))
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
	if err := decodeJSON(r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	done, total := translate.ResumeState(req.SRTFile, req.Lang)
	if done == 0 {
		writeJSON(w, map[string]any{"has_progress": false})
		return
	}
	writeJSON(w, map[string]any{"has_progress": true, "done": done, "total": total})
}

// GET /api/key → {"source": "env|file|none", "masked"}; POST {"key"} saves ~/.openai_key.
func (s *Server) handleKey(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		key, source := apikey.Lookup()
		masked := ""
		if key != "" {
			masked = apikey.Mask(key)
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
		if err := apikey.Save(req.Key); err != nil {
			http.Error(w, "save key: "+err.Error(), http.StatusBadRequest)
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
		writeJSON(w, map[string]string{"status": "cancelled"})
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
		return fmt.Errorf("mixed queue: use either only video files or only subtitle files")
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
		Temperature  float64     `json:"temperature"`
		RPM          int         `json:"rpm"`
		FileParallel int         `json:"file_parallel"`
	}
	if err := decodeJSON(r, &req); err != nil || len(req.Items) == 0 {
		http.Error(w, "items required", http.StatusBadRequest)
		return
	}
	if err := checkSingleKind(req.Items); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.FileParallel < 1 {
		req.FileParallel = 3
	}
	log.Printf("[batch] %d items file_parallel=%d rpm=%d", len(req.Items), req.FileParallel, req.RPM)

	s.runSSEJob(w, "batch", func(ctx context.Context, send events.Sink) error {
		key := apikey.Load()
		if key == "" {
			return fmt.Errorf("OpenAI API key not found — set OPENAI_API_KEY or create ~/.openai_key")
		}
		var temp *float64 // 0 from the UI means "default"
		if req.Temperature != 0 {
			temp = &req.Temperature
		}
		opts := translate.NewOptions(key, req.Model, req.Lang, req.Parallel, req.BatchSize, temp, req.RPM)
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
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				fail := func(stage string, err error) {
					if ctx.Err() == nil {
						send.FileStatus(i, "failed", err.Error())
						send.Warn(fmt.Sprintf("%s failed [%d/%d]: %v", stage, i+1, n, err))
					}
					mu.Lock()
					failed++
					mu.Unlock()
				}

				send.FileStatus(i, "running", "")
				fileLog := send.ForFile(i)

				srtPath := item.SRTFile
				if item.VideoFile != "" {
					fileLog.Log(fmt.Sprintf("── %d/%d: %s ──", i+1, n, filepath.Base(item.VideoFile)))
					var err error
					srtPath, err = media.Extract(ctx, fileLog, item.VideoFile, media.Stream{
						Index: item.StreamIndex, SelectionN: item.SelectionN,
						Codec: item.Codec, Language: item.Language, Title: item.Title,
					})
					if err != nil {
						fail("Extract", err)
						return
					}
				} else {
					fileLog.Log(fmt.Sprintf("── %d/%d: %s ──", i+1, n, filepath.Base(item.SRTFile)))
				}

				if _, err := translate.File(ctx, fileLog, rl, srtPath, opts); err != nil {
					fail("Translate", err)
					return
				}

				send.FileStatus(i, "done", "")
				mu.Lock()
				completed++
				pct := completed * 100 / n
				mu.Unlock()
				send.Progress(pct)
			}()
		}
		wg.Wait()

		if ctx.Err() != nil {
			return fmt.Errorf("cancelled")
		}
		send.Progress(100)
		if failed > 0 {
			send.Done(fmt.Sprintf("Batch done — %d/%d succeeded, %d failed", n-failed, n, failed))
		} else {
			send.Done(fmt.Sprintf("Batch complete — all %d file(s) done", n))
		}
		return nil
	})
}
