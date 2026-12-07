package translate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kirakashin/subletool/internal/library"
	"github.com/kirakashin/subletool/internal/subs"
)

func TestBatchMessagesContext(t *testing.T) {
	src := srcBlocks(10)
	src[6].Text = "" // empty blocks are not sent as context either
	items := []item{{8, src[8]}, {9, src[9]}}
	msgs := batchMessages(src, items, "SYSTEM")
	if msgs[0].Content != "SYSTEM" {
		t.Error("developer prompt must come first (prompt caching)")
	}
	var p linesPayload
	if err := json.Unmarshal([]byte(msgs[1].Content), &p); err != nil {
		t.Fatal(err)
	}
	var ctxIDs []int
	for _, l := range p.Context {
		ctxIDs = append(ctxIDs, l.ID)
	}
	if len(p.Lines) != 2 || p.Lines[0].ID != 8 || p.Lines[0].Text != "line 09" {
		t.Errorf("lines = %+v", p.Lines)
	}
	if want := []int{2, 3, 4, 5, 7}; len(ctxIDs) != len(want) || ctxIDs[0] != 2 || ctxIDs[4] != 7 {
		t.Errorf("context ids = %v, want %v", ctxIDs, want)
	}
	if first := batchMessages(src, []item{{0, src[0]}}, ""); strings.Contains(first[1].Content, `"context"`) {
		t.Error("first batch must have no context")
	}
}

func TestParseLines(t *testing.T) {
	items := []item{{4, subs.Block{Number: "5", Time: "T5", Text: "a"}}, {5, subs.Block{Number: "6", Time: "T6", Text: "b"}}}
	ok := `{"lines":[{"id":4,"text":"  Раз \\n два "},{"id":5,"text":"Три"}]}`
	out, err := parseLines(ok, items)
	if err != nil || out[0].Text != "Раз\nдва" || out[0].Time != "T5" || out[1].Number != "6" {
		t.Errorf("parseLines = %#v, %v", out, err)
	}
	for name, bad := range map[string]string{
		"not json": "1\n00:00:01 --> 00:00:02\nРаз",
		"too few":  `{"lines":[{"id":4,"text":"Раз"}]}`,
		"wrong id": `{"lines":[{"id":4,"text":"Раз"},{"id":7,"text":"Три"}]}`,
		"swapped":  `{"lines":[{"id":5,"text":"Три"},{"id":4,"text":"Раз"}]}`,
		"empty":    `{"lines":[{"id":4,"text":" "},{"id":5,"text":"Три"}]}`,
	} {
		if _, err := parseLines(bad, items); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestFixDashes(t *testing.T) {
	for _, c := range []struct{ src, tr, want string }{
		{"- Which brings us all\nthe way to round one.", "И вот мы добрались\nдо первого раунда.", "- И вот мы добрались\nдо первого раунда."},
		{"- Yeah.\n- That is not okay.", "Ага.\n— Так нельзя.", "- Ага.\n— Так нельзя."},
		{"Did I get it?\n- Full frame.", "— Получилось?\nВесь кадр.", "Получилось?\n- Весь кадр."},
		{"- Hi there, how are you\ndoing today?", "- Привет, как дела?", "- Привет, как дела?"},
		{"just text", "- просто текст", "просто текст"},
		{"-1 degrees", "-1 градус", "-1 градус"}, // a minus sign is not a dialogue dash only when the source has it too
	} {
		if got := fixDashes(c.src, c.tr); got != c.want {
			t.Errorf("fixDashes(%q, %q) = %q, want %q", c.src, c.tr, got, c.want)
		}
	}
}

func TestTitleFromPath(t *testing.T) {
	for in, want := range map[string]string{
		filepath.Join("films", "Noras.Harbor.Lights.S06E02.The.Keepers.Letter.1080p.NF.WEB-DL.sub.1.eng.srt"): "Noras Harbor Lights S06E02 The Keepers Letter",
		"Quiet Room Show - S03E01 - A Letter.sub.1.eng.srt":                                                       "Quiet Room Show - S03E01 - A Letter",
		"Movie.srt": "Movie",
	} {
		if got := titleFromPath(in); got != want {
			t.Errorf("titleFromPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReasoningEffortSteppedDown(t *testing.T) {
	effortOverride.Delete("gpt-test-6")
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req fakeRequest
		json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		seen = append(seen, req.ReasoningEffort)
		mu.Unlock()
		if req.ReasoningEffort == "none" {
			w.WriteHeader(400)
			w.Write([]byte(`{"error":{"message":"Unsupported value: 'reasoning_effort' does not support 'none' with this model."}}`))
			return
		}
		writeChoice(w, `{"lines":[]}`, "stop")
	}))
	defer srv.Close()
	old := apiURL
	apiURL = srv.URL
	defer func() { apiURL = old }()
	o := NewOptions("k", "gpt-test-6", "Russian", 1, 10, nil, 0)
	for range 2 {
		if _, err := callOpenAI(context.Background(), nil, o, chatRequest{}); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(seen, ",") != "none,low,low" {
		t.Errorf("efforts sent = %v, want none,low,low (step down once, then remember)", seen)
	}
	if NewOptions("k", "gpt-4o", "", 0, 0, nil, 0); effortFor("gpt-4o", false) != "" {
		t.Error("gpt-4o is not a reasoning model: no reasoning_effort")
	}
}

func TestGlossaryFailures(t *testing.T) {
	defer func(old func(http.ResponseWriter)) { glossaryReply = old }(glossaryReply)

	// A broken glossary is not fatal: warn and translate without it.
	glossaryReply = func(w http.ResponseWriter) { writeChoice(w, "not json", "stop") }
	calls := fakeAPI(t, func(string) bool { return false })
	sink, evs := collect()
	if _, err := File(context.Background(), sink, nil, writeSRT(t, 3), opts(1, 10)); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || !hasWarn(evs(), "Glossary failed") {
		t.Errorf("calls=%d, warned=%v", calls.Load(), hasWarn(evs(), "Glossary failed"))
	}

	// A fatal API error during the glossary stops the file before any translation request.
	glossaryReply = func(w http.ResponseWriter) { writeAPIError(w, 401, "invalid_api_key") }
	calls = fakeAPI(t, func(string) bool { return false })
	_, err := File(context.Background(), sink, nil, writeSRT(t, 3), opts(1, 10))
	if !errors.Is(err, ErrFatal) || calls.Load() != 0 {
		t.Errorf("err=%v calls=%d, want ErrFatal and no translation calls", err, calls.Load())
	}
}

func TestGlossaryReusedOnResume(t *testing.T) {
	var glossaryCalls atomic.Int32
	defer func(old func(http.ResponseWriter)) { glossaryReply = old }(glossaryReply)
	glossaryReply = func(w http.ResponseWriter) {
		glossaryCalls.Add(1)
		writeChoice(w, `{"summary":"S","characters":[],"terms":[],"style":""}`, "stop")
	}
	src := writeSRT(t, 6)
	fakeAPI(t, func(chunk string) bool { return strings.Contains(chunk, "line 05") })
	sink, _ := collect()
	if _, err := File(context.Background(), sink, nil, src, opts(1, 3)); err == nil {
		t.Fatal("expected first run to fail")
	}
	fakeAPI(t, func(string) bool { return false })
	if _, err := File(context.Background(), sink, nil, src, opts(1, 3)); err != nil {
		t.Fatal(err)
	}
	if glossaryCalls.Load() != 1 {
		t.Errorf("glossary built %d times, want once (reused on resume)", glossaryCalls.Load())
	}
}

func TestKnowledgeReplacesGlossaryPass(t *testing.T) {
	var glossaryCalls atomic.Int32
	defer func(old func(http.ResponseWriter)) { glossaryReply = old }(glossaryReply)
	glossaryReply = func(w http.ResponseWriter) {
		glossaryCalls.Add(1)
		writeChoice(w, `{"summary":"","characters":[],"terms":[],"style":""}`, "stop")
	}
	fakeAPI(t, func(string) bool { return false })
	o := opts(1, 10)
	o.Knowledge = &library.Glossary{Characters: []library.Character{
		{Name: "Line", Rendering: "Строчка"},    // occurs in "line 01…"
		{Name: "Moreau", Rendering: "Моро"}, // does not occur → not sent
	}}
	sink, _ := collect()
	if _, err := File(context.Background(), sink, nil, writeSRT(t, 3), o); err != nil {
		t.Fatal(err)
	}
	dev, _ := lastDeveloper.Load().(string)
	if glossaryCalls.Load() != 0 || !strings.Contains(dev, "Строчка") || strings.Contains(dev, "Моро") {
		t.Errorf("glossary calls=%d, developer prompt=%q", glossaryCalls.Load(), dev)
	}
}

func TestBuildShowGlossaryUsesPrior(t *testing.T) {
	defer func(old func(http.ResponseWriter)) { glossaryReply = old }(glossaryReply)
	glossaryReply = func(w http.ResponseWriter) {
		writeChoice(w, `{"summary":"","characters":[{"name":"Lucy","gender":"female","rendering":"Люси","notes":""}],"terms":[],"style":""}`, "stop")
	}
	fakeAPI(t, func(string) bool { return false })
	prior := library.Glossary{Characters: []library.Character{{Name: "Line", Rendering: "Строчка"}, {Name: "Nobody", Rendering: "Никто"}}}
	g, err := BuildShowGlossary(context.Background(), nil, opts(1, 10), "Show", [][]subs.Block{srcBlocks(2), srcBlocks(3)}, prior)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Characters) != 1 || g.Characters[0].Rendering != "Люси" {
		t.Errorf("parsed glossary = %+v", g)
	}
	p, _ := lastGlossaryPrompt.Load().(string)
	if !strings.Contains(p, "Строчка") || strings.Contains(p, "Никто") || !strings.Contains(p, "do NOT repeat") {
		t.Errorf("glossary prompt must carry the relevant prior only: %q", p)
	}
}
