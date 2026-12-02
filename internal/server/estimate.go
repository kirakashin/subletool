package server

import (
	"net/http"
	"os"
	"strings"

	"github.com/kirakashin/subletool/internal/subs"
	"github.com/kirakashin/subletool/internal/translate"
)

// Typical density of subtitles when a video carries no statistics tags.
const (
	cuesPerMinute = 12
	charsPerCue   = 31
)

// POST /api/estimate {items, model, lang, parallel, batch_size, file_parallel}
// → {"total": Estimate, "approx": bool, "unknown": n, "prices_date": "…"}.
// Subtitle files are counted exactly (minus what a resume would skip); videos use
// mkvmerge's statistics tags or, failing that, their duration (approx = true).
func (s *Server) handleEstimate(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var req struct {
		Items        []batchItem `json:"items"`
		Model        string      `json:"model"`
		Lang         string      `json:"lang"`
		Parallel     int         `json:"parallel"`
		BatchSize    int         `json:"batch_size"`
		FileParallel int         `json:"file_parallel"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	opts := translate.NewOptions("", req.Model, req.Lang, clamp(req.Parallel, 1, 64), clamp(req.BatchSize, 1, 500), nil, 0)

	var files []translate.Estimate
	approx, unknown := false, 0
	for _, it := range req.Items {
		var lines, chars int
		var ok bool
		if it.VideoFile != "" {
			lines, chars, ok = videoSize(it)
			approx = approx || (ok && it.Cues == 0)
		} else if src, err := s.checkPath(it.SRTFile); err == nil {
			lines, chars, ok = subtitleSize(src, opts.Lang)
		}
		if !ok {
			unknown++
			continue
		}
		files = append(files, translate.EstimateText(lines, chars, opts))
	}
	writeJSON(w, map[string]any{
		"total":       translate.Sum(files, clamp(req.FileParallel, 1, 10)),
		"approx":      approx,
		"unknown":     unknown,
		"prices_date": translate.PricesDate,
	})
}

// subtitleSize counts the lines and characters a run would still send (resume-aware).
func subtitleSize(path, lang string) (lines, chars int, ok bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false
	}
	blocks, _, err := subs.Parse(path, raw)
	if err != nil {
		return 0, 0, false
	}
	for _, b := range blocks {
		if t := strings.TrimSpace(b.Text); t != "" {
			lines++
			chars += len([]rune(t))
		}
	}
	if done, total := translate.ResumeState(path, lang); total > 0 && done > 0 {
		left := float64(total-done) / float64(total)
		lines, chars = int(float64(lines)*left), int(float64(chars)*left)
	}
	return lines, chars, true
}

// videoSize estimates a subtitle stream from its statistics tags or the video's duration.
func videoSize(it batchItem) (lines, chars int, ok bool) {
	switch {
	case it.Cues > 0 && it.TextBytes > 0:
		chars = it.TextBytes
		if c := strings.ToLower(it.Codec); c == "ass" || c == "ssa" {
			chars = chars * 6 / 10 // ASS events carry style fields and override tags
		}
		return it.Cues, chars, true
	case it.Duration > 0:
		lines = int(it.Duration / 60 * cuesPerMinute)
		return lines, lines * charsPerCue, lines > 0
	}
	return 0, 0, false
}
