package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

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
// One dialog for both kinds; the queue may mix them.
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

// pickFolder is replaced in tests.
var pickFolder = platform.PickFolder

// POST /api/browse-folder {"lang"} → {"folder", "files": [{"path", "kind", "subs"?}], "skipped", "truncated"}
// ("folder": "" when cancelled): videos and subtitles in the picked folder and below (media.ScanFolder).
func (s *Server) handleBrowseFolder(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var req struct {
		Lang string `json:"lang"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	dir, err := pickFolder("Добавить папку с видео или субтитрами")
	if err != nil {
		http.Error(w, "dialog error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if dir == "" {
		writeJSON(w, map[string]any{"folder": "", "files": []any{}})
		return
	}
	// Not r.Context(): the server's ReadTimeout ends it after 10 s, most of which the dialog may take.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	scan, err := media.ScanFolder(ctx, dir, subs.LangSuffix(req.Lang))
	if err != nil {
		http.Error(w, "папка не читается: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var paths []string
	for _, f := range scan.Files {
		paths = append(paths, f.Path)
		if f.Subs != "" {
			paths = append(paths, f.Subs)
		}
	}
	s.allowPaths(paths)
	log.Printf("[folder] %d files, %d skipped, truncated=%v", len(scan.Files), scan.Skipped, scan.Truncated)
	writeJSON(w, map[string]any{"folder": filepath.Base(dir), "files": scan.Files, "skipped": scan.Skipped, "truncated": scan.Truncated})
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
	resp := map[string]any{}
	if req.Stream != nil {
		src = media.OutputPath(src, *req.Stream)
		resp["extracted"] = filepath.Base(src)
	}
	out := subs.OutputPath(src, req.Lang)
	resp["output"] = filepath.Base(out)
	_, err = os.Stat(out)
	resp["exists"] = err == nil // a translation is already there: the UI offers to open it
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

	// Show from the library: ShowID of an existing show, or ShowName to create one.
	// ShowAlias is the name parsed from the file name; it is remembered for next time.
	ShowID    string `json:"show_id,omitempty"`
	ShowName  string `json:"show_name,omitempty"`
	ShowAlias string `json:"show_alias,omitempty"`

	// Only used by /api/estimate (from the probe; see media.Stream).
	Cues      int     `json:"cues,omitempty"`
	TextBytes int     `json:"text_bytes,omitempty"`
	Duration  float64 `json:"duration,omitempty"`
}

func (it batchItem) stream() media.Stream {
	return media.Stream{Index: it.StreamIndex, SelectionN: it.SelectionN, Codec: it.Codec, Language: it.Language, Title: it.Title}
}

// checkItems makes sure every item is one thing: a video or a subtitle file. A queue may mix them.
func checkItems(items []batchItem) error {
	for _, it := range items {
		switch {
		case it.VideoFile != "" && it.SRTFile != "":
			return fmt.Errorf("item has both video_file and srt_file")
		case it.VideoFile == "" && it.SRTFile == "":
			return fmt.Errorf("item has neither video_file nor srt_file")
		}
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
	if err := checkItems(req.Items); err != nil {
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

	s.runSSEJob(w, "batch", func(ctx context.Context, send events.Sink) error {
		key := apikey.Load()
		if key == "" {
			return errors.New("нет ключа OpenAI — добавьте его в настройках")
		}
		opts := translate.NewOptions(key, req.Model, req.Lang, req.Parallel, req.BatchSize, temperature, req.RPM)
		return s.runBatch(ctx, send, req.Items, opts, req.FileParallel)
	})
}

func clamp(v, lo, hi int) int { return min(max(v, lo), hi) }
