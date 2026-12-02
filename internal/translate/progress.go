package translate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kirakashin/subletool/internal/subs"
)

const progressVersion = 2

// progressFile is the resume state written next to the source after each finished batch.
// Blocks maps the 0-based index of a source block to its translation.
type progressFile struct {
	Version     int                   `json:"version"`
	Fingerprint string                `json:"fingerprint"`
	Total       int                   `json:"total"` // blocks that need translating
	Blocks      map[string]subs.Block `json:"blocks"`
	Glossary    string                `json:"glossary,omitempty"` // reused on resume so names stay consistent
}

func progressPath(srcFile string) string { return srcFile + ".progress.json" }

// fingerprint identifies the source content and target language a progress file belongs to.
func fingerprint(src []subs.Block, lang string) string {
	if lang == "" {
		lang = DefaultLang
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", strings.ToLower(strings.TrimSpace(lang)))
	for _, b := range src {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", b.Number, b.Time, b.Text)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// needsTranslation: blocks without text are copied to the output unchanged.
func needsTranslation(b subs.Block) bool { return strings.TrimSpace(b.Text) != "" }

// loadProgress returns the saved translations that still fit src, keyed by block index,
// and the saved glossary. warning explains why saved work was (partly) discarded.
func loadProgress(srcFile string, src []subs.Block, lang string) (done map[int]subs.Block, glossary, warning string) {
	data, err := os.ReadFile(progressPath(srcFile))
	if os.IsNotExist(err) {
		return nil, "", ""
	}
	if err != nil {
		return nil, "", fmt.Sprintf("Progress file unreadable (%v) — starting fresh", err)
	}
	var pf progressFile
	if err := json.Unmarshal(data, &pf); err != nil {
		return nil, "", fmt.Sprintf("Progress file corrupt (%v) — starting fresh", err)
	}
	if pf.Version != progressVersion {
		return nil, "", "Progress file is from another version — starting fresh"
	}
	if pf.Fingerprint != fingerprint(src, lang) {
		return nil, "", "Source file or target language changed since the saved progress — starting fresh"
	}
	restored := make(map[int]subs.Block, len(pf.Blocks))
	dropped := 0
	for k, b := range pf.Blocks {
		i, err := strconv.Atoi(k)
		if err != nil || i < 0 || i >= len(src) || !needsTranslation(src[i]) ||
			b.Number != src[i].Number || b.Time != src[i].Time || strings.TrimSpace(b.Text) == "" {
			dropped++
			continue
		}
		restored[i] = b
	}
	if dropped > 0 {
		return restored, pf.Glossary, fmt.Sprintf("%d saved blocks did not match the source and were dropped", dropped)
	}
	return restored, pf.Glossary, ""
}

func saveProgress(srcFile, fp string, total int, done map[int]subs.Block, glossary string) error {
	pf := progressFile{Version: progressVersion, Fingerprint: fp, Total: total, Blocks: make(map[string]subs.Block, len(done)), Glossary: glossary}
	for i, b := range done {
		pf.Blocks[strconv.Itoa(i)] = b
	}
	data, err := json.Marshal(pf)
	if err != nil {
		return err
	}
	return writeFileAtomic(progressPath(srcFile), data)
}

func deleteProgress(srcFile string) { _ = os.Remove(progressPath(srcFile)) }

// writeFileAtomic writes to a temp file in the same directory and renames it over path.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// ResumeState reports how many of srcFile's blocks that need translating would be reused
// by a run into lang (0, 0 if there is nothing to resume).
func ResumeState(srcFile, lang string) (done, total int) {
	raw, err := os.ReadFile(srcFile)
	if err != nil {
		return 0, 0
	}
	blocks, _, err := subs.Parse(srcFile, raw)
	if err != nil {
		return 0, 0
	}
	restored, _, _ := loadProgress(srcFile, blocks, lang)
	if len(restored) == 0 {
		return 0, 0
	}
	for _, b := range blocks {
		if needsTranslation(b) {
			total++
		}
	}
	return len(restored), total
}
