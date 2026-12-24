package media

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func touch(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, n := range names {
		p := filepath.Join(root, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScanFolder(t *testing.T) {
	root := t.TempDir()
	touch(t, root,
		"Show S01/Show.S01E01.mkv", "Show S01/Show.S01E01.sub.1.eng.srt", "Show S01/Show.S01E01.sub.1.ru.srt",
		"Show S01/Show.S01E02.mkv", "Show S01/Show.S01E02.fr.srt", "Show S01/Show.S01E02.en.srt", "Show S01/Show.S01E02.ru.srt",
		"Show S01/Show.S01E02.eng.forced.srt",
		"Show S01/Subs/2_English.srt", "Show S01/Sample/show-sample.mkv", "Show S01/cover.jpg", "Show S01/show.sample.mkv",
		"Film/Film.2025.mkv",
		"Only subs/Talk.S02E01.srt", "Only subs/Talk.S02E01.ru.srt", "Only subs/Talk.S02E02.fr.srt", "Only subs/Talk.S02E02.eng.srt",
		"Only subs/Talk.S02E03.sub.1.eng.srt",
		"Only subs/Subs/Other.srt",
		".hidden/x.mkv")
	r, err := ScanFolder(context.Background(), root, "ru")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range r.Files {
		rel, _ := filepath.Rel(root, f.Path)
		sub := ""
		if f.Subs != "" {
			sub = filepath.Base(f.Subs)
		}
		got[filepath.ToSlash(rel)] = string(f.Kind) + " " + sub
	}
	want := map[string]string{
		"Show S01/Show.S01E01.mkv":            "video ",
		"Show S01/Show.S01E02.mkv":            "video Show.S01E02.en.srt",
		"Film/Film.2025.mkv":                  "video ",
		"Only subs/Talk.S02E01.srt":           "subtitle ",
		"Only subs/Talk.S02E02.eng.srt":       "subtitle ",
		"Only subs/Talk.S02E03.sub.1.eng.srt": "subtitle ",
		"Only subs/Subs/Other.srt":            "subtitle ",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("files:\n got %v\nwant %v", got, want)
	}
	if r.Skipped != 9 || r.Truncated {
		t.Errorf("skipped = %d, truncated = %v; want 9, false", r.Skipped, r.Truncated)
	}
}

func TestScanFolderLimits(t *testing.T) {
	root := t.TempDir()
	for i := range MaxFolderFiles + 1 {
		touch(t, root, fmt.Sprintf("%04d.srt", i))
	}
	if r, err := ScanFolder(context.Background(), root, "ru"); err != nil || len(r.Files) != MaxFolderFiles || !r.Truncated {
		t.Errorf("%d files, truncated %v, err %v", len(r.Files), r.Truncated, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, err := ScanFolder(ctx, root, "ru"); err != nil || !r.Truncated {
		t.Errorf("cancelled: %+v, %v", r, err)
	}
	if _, err := ScanFolder(context.Background(), filepath.Join(root, "none"), "ru"); err == nil {
		t.Error("missing folder: want an error")
	}
}
