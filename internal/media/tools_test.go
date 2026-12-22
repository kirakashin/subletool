package media

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFindTool(t *testing.T) {
	file := "ffmpeg"
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	put := func(dir string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, file)
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	app, path := t.TempDir(), t.TempDir()
	old := exeDir
	exeDir = func() string { return app }
	t.Cleanup(func() { exeDir = old })
	t.Setenv("PATH", path)

	if _, err := findTool("ffmpeg"); err == nil || !strings.Contains(err.Error(), "ffmpeg not found") {
		t.Errorf("nothing installed: err = %v", err)
	}
	inPath := put(path)
	if got, err := findTool("ffmpeg"); err != nil || got != inPath {
		t.Errorf("only in PATH: got %q, %v; want %q", got, err, inPath)
	}
	bundled := put(filepath.Join(app, bundledDir))
	if got, err := findTool("ffmpeg"); err != nil || got != bundled {
		t.Errorf("bundled copy must win: got %q, %v; want %q", got, err, bundled)
	}
}
