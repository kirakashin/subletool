package server

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckSingleKind(t *testing.T) {
	v := batchItem{VideoFile: "a.mkv"}
	s := batchItem{SRTFile: "a.srt"}
	cases := []struct {
		name  string
		items []batchItem
		ok    bool
	}{
		{"only videos", []batchItem{v, v}, true},
		{"only subtitles", []batchItem{s, s}, true},
		{"mixed", []batchItem{v, s}, false},
		{"both fields", []batchItem{{VideoFile: "a.mkv", SRTFile: "a.srt"}}, false},
		{"empty item", []batchItem{{}}, false},
	}
	for _, c := range cases {
		if err := checkSingleKind(c.items); (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestCheckOutputs(t *testing.T) {
	dir := t.TempDir()
	p := func(n string) string { return filepath.Join(dir, n) }
	eng := batchItem{StreamIndex: 2, SelectionN: 1, Codec: "subrip", Language: "eng"}

	mkv, mp4 := eng, eng
	mkv.VideoFile, mp4.VideoFile = p("Movie.mkv"), p("Movie.mp4")
	if err := checkOutputs([]batchItem{mkv, mp4}, "Russian"); err == nil || !strings.Contains(err.Error(), "Movie.sub.1.eng.srt") {
		t.Errorf("same-named videos: err = %v, want collision on the extracted file", err)
	}

	a, b := batchItem{SRTFile: p("a.srt")}, batchItem{SRTFile: p("a.eng.srt")}
	if err := checkOutputs([]batchItem{a, b}, "Russian"); err == nil {
		t.Error("a.srt and a.eng.srt both → a.ru.srt: collision not detected")
	}
	if err := checkOutputs([]batchItem{a, b}, "German"); err == nil {
		t.Error("collision must not depend on the language")
	}

	e1, e2 := eng, eng
	e1.VideoFile, e2.VideoFile = p("S01E01.mkv"), p("S01E02.mkv")
	if err := checkOutputs([]batchItem{e1, e2}, "Russian"); err != nil {
		t.Errorf("distinct episodes rejected: %v", err)
	}
}

func TestCheckPath(t *testing.T) {
	s, err := Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.ln.Close()
	picked := filepath.Join(t.TempDir(), "Movie.mkv")
	s.allowPaths([]string{picked})

	if got, err := s.checkPath(picked); err != nil || got != filepath.Clean(picked) {
		t.Errorf("picked file rejected: %q %v", got, err)
	}
	for _, bad := range []string{"", "-f", filepath.Join(filepath.Dir(picked), "Other.mkv"), "C:\\Windows\\win.ini"} {
		if _, err := s.checkPath(bad); err == nil {
			t.Errorf("checkPath(%q) accepted a file that was never picked", bad)
		}
	}
}

func TestClamp(t *testing.T) {
	if clamp(1_000_000, 1, 10) != 10 || clamp(-5, 0, 3) != 0 || clamp(4, 1, 64) != 4 {
		t.Error("clamp")
	}
}
