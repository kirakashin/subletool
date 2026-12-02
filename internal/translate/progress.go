package translate

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
)

// progressFile is the resume state written next to the source after each finished batch:
// {"total": 30, "batches": {"batch-1": "...", "batch-3": "..."}}
type progressFile struct {
	Total   int               `json:"total"`
	Batches map[string]string `json:"batches"`
}

func progressPath(srcFile string) string { return srcFile + ".progress.json" }
func batchKey(n int) string              { return "batch-" + strconv.Itoa(n) }

// loadProgress returns nil, nil when there is no progress file.
func loadProgress(srcFile string) (*progressFile, error) {
	data, err := os.ReadFile(progressPath(srcFile))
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

func saveProgress(srcFile string, pf *progressFile) error {
	data, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(progressPath(srcFile), data, 0644)
}

func deleteProgress(srcFile string) { _ = os.Remove(progressPath(srcFile)) }

// ResumeState reports how many batches of srcFile are already translated (0, 0 if none).
func ResumeState(srcFile string) (done, total int) {
	pf, _ := loadProgress(srcFile)
	if pf == nil {
		return 0, 0
	}
	return len(pf.Batches), pf.Total
}
