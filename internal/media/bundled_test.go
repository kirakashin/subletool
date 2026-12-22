package media

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirakashin/subletool/internal/events"
)

// TestBundledTools checks the ffmpeg shipped with the app on real files. It runs only where
// SUBLETOOL_EXE_DIR names the folder of an assembled program (see scripts/build-mac-app.sh).
func TestBundledTools(t *testing.T) {
	dir := os.Getenv("SUBLETOOL_EXE_DIR")
	if dir == "" {
		t.Skip("SUBLETOOL_EXE_DIR is not set")
	}
	old := exeDir
	exeDir = func() string { return dir }
	t.Cleanup(func() { exeDir = old })
	t.Setenv("PATH", t.TempDir())

	ffmpeg, err := findTool("ffmpeg")
	if err != nil || strings.HasPrefix(ffmpeg, "/opt/") || strings.HasPrefix(ffmpeg, "/usr/") {
		t.Fatalf("bundled ffmpeg not found: %q, %v", ffmpeg, err)
	}
	tmp := t.TempDir()
	src := filepath.Join(tmp, "in.srt")
	os.WriteFile(src, []byte("1\n00:00:01,000 --> 00:00:02,000\nHello there\n\n2\n00:00:03,000 --> 00:00:04,000\nBye\n"), 0o644)
	for _, c := range []struct{ file, codec string }{{"srt.mkv", "srt"}, {"ass.mkv", "ass"}, {"text.mp4", "mov_text"}} {
		t.Run(c.file, func(t *testing.T) {
			video := filepath.Join(tmp, c.file)
			if out, err := exec.Command(ffmpeg, "-v", "error", "-y", "-i", src, "-c:s", c.codec, video).CombinedOutput(); err != nil {
				t.Fatalf("make sample: %v\n%s", err, out)
			}
			streams, err := Probe(context.Background(), video)
			if err != nil || len(streams) != 1 {
				t.Fatalf("Probe = %+v, %v", streams, err)
			}
			out, err := Extract(context.Background(), events.Sink(func(events.Event) {}), video, streams[0])
			if err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(out); !strings.Contains(string(b), "Hello there") {
				t.Errorf("extracted %s: %q", out, b)
			}
		})
	}
}
