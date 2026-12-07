package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/kirakashin/subletool/internal/media"
	"github.com/kirakashin/subletool/internal/subs"
)

// previewReq names a queued file (as picked in the dialog) and, for a video, the stream
// whose extracted subtitles were translated.
type previewReq struct {
	Path   string        `json:"path"`
	Lang   string        `json:"lang"`
	Stream *media.Stream `json:"stream"`
}

// previewFiles resolves the source subtitle file and its translation for a queued file.
func (s *Server) previewFiles(req previewReq) (src, out string, err error) {
	src, err = s.checkPath(req.Path)
	if err != nil {
		return "", "", err
	}
	if req.Stream != nil {
		src = media.OutputPath(src, *req.Stream)
	}
	return src, subs.OutputPath(src, req.Lang), nil
}

func readBlocks(path string) ([]subs.Block, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b, _, err := subs.Parse(path, raw)
	return b, err
}

// POST /api/preview {path, lang, stream?} → {"source","output","rows":[{"n","time","src","dst"}],"mismatch"}
func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var req previewReq
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	srcPath, outPath, err := s.previewFiles(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	out, err := readBlocks(outPath)
	if err != nil {
		http.Error(w, "перевода ещё нет: "+filepath.Base(outPath), http.StatusNotFound)
		return
	}
	src, _ := readBlocks(srcPath) // the source may be gone; the translation alone is still editable
	type row struct {
		N    string `json:"n"`
		Time string `json:"time"`
		Src  string `json:"src"`
		Dst  string `json:"dst"`
	}
	rows := make([]row, len(out))
	for i, b := range out {
		rows[i] = row{N: b.Number, Time: b.Time, Dst: b.Text}
		if i < len(src) {
			rows[i].Src = src[i].Text
		}
	}
	writeJSON(w, map[string]any{"source": filepath.Base(srcPath), "output": filepath.Base(outPath),
		"rows": rows, "mismatch": src != nil && len(src) != len(out)})
}

// POST /api/preview-save {path, lang, stream?, edits:[{"i","text"}]} rewrites the translation
// file with the edited lines (UTF-8 with BOM, CRLF, written atomically).
func (s *Server) handlePreviewSave(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var req struct {
		previewReq
		Edits []struct {
			I    int    `json:"i"`
			Text string `json:"text"`
		} `json:"edits"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	_, outPath, err := s.previewFiles(req.previewReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	out, err := readBlocks(outPath)
	if err != nil {
		http.Error(w, "перевода нет: "+err.Error(), http.StatusNotFound)
		return
	}
	for _, e := range req.Edits {
		if e.I < 0 || e.I >= len(out) {
			http.Error(w, fmt.Sprintf("строка %d вне файла", e.I+1), http.StatusBadRequest)
			return
		}
		lines := strings.Split(strings.ReplaceAll(e.Text, "\r\n", "\n"), "\n")
		for j := range lines {
			lines[j] = strings.TrimSpace(lines[j])
		}
		out[e.I].Text = strings.Trim(strings.Join(lines, "\n"), "\n")
	}
	data := append([]byte("\xEF\xBB\xBF"), subs.JoinSRT(out)...)
	if err := writeAtomic(outPath, data); err != nil {
		http.Error(w, "не удалось сохранить: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "saved": len(req.Edits)})
}

// POST /api/show-rename {show_id, lang, from, to} → {"changed": n}: fix a name in the show's knowledge base.
func (s *Server) handleShowRename(w http.ResponseWriter, r *http.Request) {
	lib := s.libraryOr503(w)
	if lib == nil || !requirePost(w, r) {
		return
	}
	var req struct {
		ShowID string `json:"show_id"`
		Lang   string `json:"lang"`
		From   string `json:"from"`
		To     string `json:"to"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	n, err := lib.ReplaceRendering(req.ShowID, subs.LangSuffix(req.Lang), req.From, req.To)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]int{"changed": n})
}
