package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirakashin/subletool/internal/library"
)

func TestCheckItems(t *testing.T) {
	v := batchItem{VideoFile: "a.mkv"}
	s := batchItem{SRTFile: "a.srt"}
	cases := []struct {
		name  string
		items []batchItem
		ok    bool
	}{
		{"only videos", []batchItem{v, v}, true},
		{"only subtitles", []batchItem{s, s}, true},
		{"mixed", []batchItem{v, s}, true},
		{"both fields", []batchItem{{VideoFile: "a.mkv", SRTFile: "a.srt"}}, false},
		{"empty item", []batchItem{{}}, false},
	}
	for _, c := range cases {
		if err := checkItems(c.items); (err == nil) != c.ok {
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

func TestBrowseFolder(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"Film.mkv", "Film.en.srt", "Talk.srt", "Talk.de.srt"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	picked := dir
	defer func(old func(string) (string, error)) { pickFolder = old }(pickFolder)
	pickFolder = func(string) (string, error) { return picked, nil }

	s := startTestServer(t)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	if _, err := c.Get(s.URL()); err != nil {
		t.Fatal(err)
	}
	ask := func() (got struct {
		Folder string
		Files  []struct{ Path, Kind, Subs string }
	}) {
		resp, err := c.Post(s.Addr()+"/api/browse-folder", "application/json", strings.NewReader(`{"lang":"German"}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := ask()
	if got.Folder != filepath.Base(dir) || len(got.Files) != 2 || got.Files[0].Subs == "" {
		t.Fatalf("answer = %+v", got)
	}
	for _, n := range []string{"Film.mkv", "Film.en.srt", "Talk.srt"} {
		if _, err := s.checkPath(filepath.Join(dir, n)); err != nil {
			t.Errorf("%s must be allowed: %v", n, err)
		}
	}
	if _, err := s.checkPath(filepath.Join(dir, "Talk.de.srt")); err == nil {
		t.Error("a skipped file must not be allowed")
	}
	picked = "" // cancelled
	if got := ask(); got.Folder != "" || got.Files == nil || len(got.Files) != 0 {
		t.Errorf("cancelled: %+v", got)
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

func TestSettingsRoundTrip(t *testing.T) {
	s := startTestServer(t)
	s.SetConfigDir(t.TempDir())
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err := c.Get(s.URL())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	get := func() string {
		resp, err := c.Get(base(s) + "/api/settings")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if got := get(); got != "{}" {
		t.Errorf("empty settings = %q, want {}", got)
	}
	post := func(body string) int {
		req, _ := http.NewRequest(http.MethodPost, base(s)+"/api/settings", strings.NewReader(body))
		req.Header.Set("Origin", base(s))
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post(`{"options":{"lang":"Немецкий"}}`); code != http.StatusOK {
		t.Fatalf("save: HTTP %d", code)
	}
	if got := get(); !strings.Contains(got, "Немецкий") {
		t.Errorf("settings after save = %q", got)
	}
	if code := post(`[1,2]`); code != http.StatusBadRequest {
		t.Errorf("non-object accepted: HTTP %d", code)
	}
}

func TestEstimateSizes(t *testing.T) {
	if l, c, ok := videoSize(batchItem{Cues: 1430, TextBytes: 40796, Codec: "subrip"}); !ok || l != 1430 || c != 40796 {
		t.Errorf("stats tags: %d %d %v", l, c, ok)
	}
	if _, c, _ := videoSize(batchItem{Cues: 100, TextBytes: 10000, Codec: "ass"}); c != 6000 {
		t.Errorf("ASS markup not discounted: %d", c)
	}
	if l, c, ok := videoSize(batchItem{Duration: 600}); !ok || l != 120 || c != 120*charsPerCue {
		t.Errorf("duration fallback: %d %d %v", l, c, ok)
	}
	if _, _, ok := videoSize(batchItem{}); ok {
		t.Error("nothing known: must be reported as unknown")
	}

	p := filepath.Join(t.TempDir(), "a.eng.srt")
	os.WriteFile(p, []byte("1\n00:00:01,000 --> 00:00:02,000\nHello\n\n2\n00:00:03,000 --> 00:00:04,000\n\n\n3\n00:00:05,000 --> 00:00:06,000\nПривет!\n"), 0644)
	if l, c, ok := subtitleSize(p, "Russian"); !ok || l != 2 || c != 12 {
		t.Errorf("subtitleSize = %d lines %d chars %v, want 2/12", l, c, ok)
	}
}

func TestClamp(t *testing.T) {
	if clamp(1_000_000, 1, 10) != 10 || clamp(-5, 0, 3) != 0 || clamp(4, 1, 64) != 4 {
		t.Error("clamp")
	}
}

func TestCatalogAPI(t *testing.T) {
	s := startTestServer(t)
	s.SetConfigDir(t.TempDir())
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, _ := c.Get(s.URL())
	resp.Body.Close()
	call := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, base(s)+path, strings.NewReader(body))
		req.Header.Set("Origin", base(s))
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	lib := s.library()
	a, _ := lib.Create("Show A", "")
	b, _ := lib.Create("Show B", "")

	if code, body := call("GET", "/api/show?id="+a.ID, ""); code != 200 || !strings.Contains(body, `"Show A"`) {
		t.Errorf("get: %d %s", code, body)
	}
	if code, _ := call("GET", "/api/show?id=../../etc", ""); code != 404 {
		t.Errorf("path traversal id: %d", code)
	}
	if code, body := call("POST", "/api/show", `{"id":"`+a.ID+`","name":"Renamed","aliases":["alt name"],"glossaries":{"ru":{"characters":[{"name":"X","rendering":"Икс","gender":"male"}]}}}`); code != 200 || !strings.Contains(body, "Икс") {
		t.Errorf("save: %d %s", code, body)
	}
	if code, body := call("POST", "/api/show-merge", `{"from":"`+b.ID+`","into":"`+a.ID+`"}`); code != 200 || !strings.Contains(body, "show b") {
		t.Errorf("merge: %d %s", code, body)
	}
	if code, _ := call("POST", "/api/show-delete", `{"id":"`+a.ID+`"}`); code != 200 {
		t.Errorf("delete: %d", code)
	}
	if _, body := call("GET", "/api/shows", ""); !strings.Contains(body, `"shows":[]`) {
		t.Errorf("catalog after delete: %s", body)
	}
}

func TestPreviewAndSave(t *testing.T) {
	s := startTestServer(t)
	s.SetConfigDir(t.TempDir())
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, _ := c.Get(s.URL())
	resp.Body.Close()
	call := func(path, body string) (int, string) {
		req, _ := http.NewRequest("POST", base(s)+path, strings.NewReader(body))
		req.Header.Set("Origin", base(s))
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "Show.S01E01.eng.srt")
	os.WriteFile(src, []byte("1\n00:00:01,000 --> 00:00:02,000\nHi, Edgar!\n\n2\n00:00:03,000 --> 00:00:04,000\nBye\n"), 0644)
	s.allowPaths([]string{src})
	js := func(v string) string { b, _ := json.Marshal(v); return string(b) }

	if code, _ := call("/api/preview", `{"path":`+js(src)+`,"lang":"Russian"}`); code != 404 {
		t.Errorf("no translation yet: %d", code)
	}
	out := filepath.Join(dir, "Show.S01E01.ru.srt")
	os.WriteFile(out, []byte("\xEF\xBB\xBF1\r\n00:00:01,000 --> 00:00:02,000\r\nПривет, Эдгард!\r\n\r\n2\r\n00:00:03,000 --> 00:00:04,000\r\nПока\r\n"), 0644)
	code, body := call("/api/preview", `{"path":`+js(src)+`,"lang":"Russian"}`)
	if code != 200 || !strings.Contains(body, "Hi, Edgar!") || !strings.Contains(body, "Привет, Эдгард!") {
		t.Fatalf("preview: %d %s", code, body)
	}
	if code, body := call("/api/preview-save", `{"path":`+js(src)+`,"lang":"Russian","edits":[{"i":0,"text":" Привет, Эдгар! \r\nНу что?"}]}`); code != 200 {
		t.Fatalf("save: %d %s", code, body)
	}
	raw, _ := os.ReadFile(out)
	want := "\xEF\xBB\xBF1\r\n00:00:01,000 --> 00:00:02,000\r\nПривет, Эдгар!\r\nНу что?\r\n\r\n2\r\n00:00:03,000 --> 00:00:04,000\r\nПока\r\n"
	if string(raw) != want {
		t.Errorf("saved file:\n%q\nwant\n%q", raw, want)
	}
	if code, _ := call("/api/preview-save", `{"path":`+js(src)+`,"lang":"Russian","edits":[{"i":5,"text":"x"}]}`); code != 400 {
		t.Errorf("out-of-range edit: %d", code)
	}
	other := filepath.Join(dir, "Other.srt")
	if code, _ := call("/api/preview", `{"path":`+js(other)+`,"lang":"Russian"}`); code != 403 {
		t.Errorf("unpicked file: %d", code)
	}

	lib := s.library()
	sh, _ := lib.Create("Show", "")
	lib.AddGlossary(sh.ID, "ru", library.Glossary{Characters: []library.Character{{Name: "Edgar", Rendering: "Эдгард"}}})
	if code, body := call("/api/show-rename", `{"show_id":"`+sh.ID+`","lang":"Russian","from":"Эдгард","to":"Эдгар"}`); code != 200 || !strings.Contains(body, `"changed":1`) {
		t.Errorf("rename: %d %s", code, body)
	}
	if k, _ := lib.Knowledge(sh.ID, "ru"); k.Glossary.Characters[0].Rendering != "Эдгар" {
		t.Errorf("library not updated: %+v", k.Glossary)
	}
}
