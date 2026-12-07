package translate

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/kirakashin/subletool/internal/library"
	"github.com/kirakashin/subletool/internal/subs"
)

// The model never sees SRT: it gets {"context": [...], "lines": [{"id","text"}]} and must
// answer {"lines": [{"id","text"}]} (strict JSON schema). Numbers and timestamps stay here,
// which roughly halves the tokens and removes the most common cause of retries.

type line struct {
	ID   int    `json:"id"`
	Text string `json:"text"`
}

type linesPayload struct {
	Context []line `json:"context,omitempty"`
	Lines   []line `json:"lines"`
}

// contextLines is how many preceding source lines each batch gets for understanding only.
var contextLines = 6

func strictSchema(name string, schema map[string]any) map[string]any {
	return map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": name, "strict": true, "schema": schema}}
}

var linesFormat = strictSchema("subtitles", map[string]any{
	"type": "object", "additionalProperties": false, "required": []string{"lines"},
	"properties": map[string]any{"lines": map[string]any{"type": "array", "items": map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"id", "text"},
		"properties": map[string]any{"id": map[string]any{"type": "integer"}, "text": map[string]any{"type": "string"}},
	}}},
})

// translatePrompt is the same for every batch of a file, so OpenAI's prompt cache reuses it.
func translatePrompt(lang, title, glossary string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are a professional subtitle translator. Translate film and TV subtitles into natural, idiomatic %s.\n", lang)
	if title != "" {
		fmt.Fprintf(&b, "Source: %s\n", title)
	}
	b.WriteString(`Rules:
- Translate the meaning and tone the way a good subtitler would, not word for word, and never lose meaning. Keep jokes, slang, profanity and interjections at the same strength.
- Keep each subtitle's layout: the same number of lines as the source ("\n" between them), a leading dialogue dash exactly where the source has one, and the source's punctuation style (a hyphen stays a hyphen, round brackets stay round, square stay square).
- A sentence often runs across several subtitles: translate so that each subtitle holds a natural part of it. Never split a word between subtitles.
- Lines must stay quick to read (about 42 characters at most). Rephrase more compactly only when a line would be longer than that.
- Keep formatting tags such as <i>…</i>, <b>…</b> and {\an8} around the corresponding words. Keep ♪ marks and translate the lyrics. Translate speaker names and sound cues inside brackets, keeping the brackets.
- Follow the glossary for names, terms, characters' gender and how characters address each other.
- "context" holds the preceding lines for understanding only: never translate or return them.
- Return every id from "lines" exactly once, in the same order, with the translated text only.
`)
	if glossary != "" {
		b.WriteString("Glossary (JSON):\n")
		b.WriteString(glossary)
		b.WriteByte('\n')
	}
	return b.String()
}

// batchMessages builds the request for items, with up to contextLines preceding source lines.
func batchMessages(src []subs.Block, items []item, system string) []message {
	p := linesPayload{Lines: make([]line, len(items))}
	for k, it := range items {
		p.Lines[k] = line{ID: it.i, Text: it.b.Text}
	}
	first := items[0].i
	for j := max(0, first-contextLines); j < first; j++ {
		if needsTranslation(src[j]) {
			p.Context = append(p.Context, line{ID: j, Text: src[j].Text})
		}
	}
	data, _ := json.Marshal(p)
	return []message{{Role: "developer", Content: system}, {Role: "user", Content: string(data)}}
}

// parseLines checks the model's answer against items and returns translated blocks
// (numbers and timestamps taken from the source).
func parseLines(content string, items []item) ([]subs.Block, error) {
	var p linesPayload
	if err := json.Unmarshal([]byte(normalizeModelText(content)), &p); err != nil {
		return nil, fmt.Errorf("answer is not the expected JSON: %v", err)
	}
	if len(p.Lines) != len(items) {
		return nil, fmt.Errorf("got %d lines, want %d", len(p.Lines), len(items))
	}
	out := make([]subs.Block, len(items))
	for k, it := range items {
		if p.Lines[k].ID != it.i {
			return nil, fmt.Errorf("line %d: got id %d, want %d", k, p.Lines[k].ID, it.i)
		}
		text := cleanText(p.Lines[k].Text)
		if text == "" {
			return nil, fmt.Errorf("line id %d came back empty", it.i)
		}
		out[k] = subs.Block{Number: it.b.Number, Time: it.b.Time, Text: fixDashes(it.b.Text, text)}
	}
	return out, nil
}

var reDash = regexp.MustCompile(`^\s*([-–—])\s*`)

// fixDashes makes dialogue dashes match the source: models sometimes drop or add the
// leading "- " that marks a new speaker. Line by line when the line counts match,
// otherwise for the first line only.
func fixDashes(src, tr string) string {
	sl, tl := strings.Split(src, "\n"), strings.Split(tr, "\n")
	n := 1
	if len(sl) == len(tl) {
		n = len(tl)
	}
	for i := 0; i < n; i++ {
		m := reDash.FindStringSubmatch(sl[i])
		has := reDash.MatchString(tl[i])
		switch {
		case m != nil && !has:
			tl[i] = m[1] + " " + tl[i]
		case m == nil && has:
			tl[i] = reDash.ReplaceAllString(tl[i], "")
		}
	}
	return strings.Join(tl, "\n")
}

func cleanText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), `\n`, "\n")
	ls := strings.Split(strings.TrimSpace(s), "\n")
	for i := range ls {
		ls[i] = strings.TrimSpace(ls[i])
	}
	return strings.Join(ls, "\n")
}

// ── Reasoning effort ──────────────────────────────────────────────────────────
// Reasoning models think before every answer, which translation doesn't need. Models
// differ in what they accept (gpt-6/gpt-5.1+: none…high; gpt-5: minimal…high), so we
// start low and step down when the API rejects a value (remembered per model).

var effortOverride sync.Map // model → effort that the API accepted after a rejection

func baseEffort(model string, glossaryPass bool) string {
	if !rejectsTemperature(model) { // gpt-4 / gpt-3.5: not reasoning models
		return ""
	}
	m := strings.ToLower(model)
	if glossaryPass || m == "gpt-5" || strings.HasPrefix(m, "gpt-5-") || reOSeries.MatchString(m) {
		return "low"
	}
	return "none"
}

func effortFor(model string, glossaryPass bool) string {
	e := baseEffort(model, glossaryPass)
	if v, ok := effortOverride.Load(model); ok && rank(v.(string)) < rank(e) {
		return v.(string)
	}
	return e
}

// rank orders efforts by how well they are supported: lower = more widely accepted.
func rank(e string) int {
	switch e {
	case "":
		return 0
	case "low":
		return 1
	}
	return 2 // none / minimal
}

// stepDown returns the next effort to try after the API rejected e, and false if none is left.
func stepDown(e string) (string, bool) {
	switch e {
	case "none", "minimal":
		return "low", true
	case "low":
		return "", true
	}
	return "", false
}

// ── Glossary pass ─────────────────────────────────────────────────────────────

var glossaryFormat = strictSchema("glossary", map[string]any{
	"type": "object", "additionalProperties": false,
	"required": []string{"summary", "characters", "terms", "style"},
	"properties": map[string]any{
		"summary": map[string]any{"type": "string"},
		"style":   map[string]any{"type": "string"},
		"characters": map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"name", "gender", "rendering", "notes"},
			"properties": map[string]any{
				"name":      map[string]any{"type": "string", "description": "exactly as written in the source subtitles (original language, original script)"},
				"rendering": map[string]any{"type": "string", "description": "how the name is written in the target language"},
				"notes":     map[string]any{"type": "string"},
				"gender":    map[string]any{"type": "string", "enum": []string{"male", "female", "group", "unknown"}},
			}}},
		"terms": map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"source", "translation"},
			"properties": map[string]any{
				"source":      map[string]any{"type": "string", "description": "exactly as written in the source subtitles"},
				"translation": map[string]any{"type": "string"},
			},
		}},
	},
})

const glossaryMaxChars = 120_000

func glossaryPrompt(lang, title string, prior *library.Glossary) string {
	p := fmt.Sprintf(`Several translators will translate these subtitles into %s in parallel. Prepare a short glossary so that their work is consistent.
Source: %s
Return:
- summary: 1–2 sentences on what this is (genre, situation, tone).
- characters: recurring named people or groups: name exactly as it appears in the source subtitles (original language — never translated), gender, rendering = the name as it must be written in %s, and notes on how they address others (formal or informal, nicknames). One entry per person: no separate entries for first names or nicknames. At most 30.
- terms: recurring names of places, shows, games, catchphrases and running jokes: source exactly as in the subtitles, translation in %s. At most 40.
- style: register and how strong the profanity should be.
Be brief; leave lists empty if there is nothing recurring.`, lang, cmpStr(title, "unknown"), lang, lang)
	if !prior.Empty() {
		data, _ := json.Marshal(prior)
		p += "\nThis show has been translated before. Already established (JSON) — keep these exactly and do NOT repeat them; " +
			"return only characters and terms that are new in these subtitles, and summary/style only if they are empty below:\n" + string(data)
	}
	return p
}

// sampleLines keeps text under glossaryMaxChars by taking every n-th line (evenly spread).
func sampleLines(text string) string {
	if len(text) <= glossaryMaxChars {
		return text
	}
	ls := strings.Split(text, "\n")
	step := len(text)/glossaryMaxChars + 1
	var s strings.Builder
	for i := 0; i < len(ls); i += step {
		s.WriteString(ls[i] + "\n")
	}
	return s.String()
}

func blockLines(b *strings.Builder, src []subs.Block) {
	for i, bl := range src {
		if needsTranslation(bl) {
			fmt.Fprintf(b, "%d: %s\n", i, strings.ReplaceAll(bl.Text, "\n", " / "))
		}
	}
}

// requestGlossary asks the model for a glossary of text, given what is already known.
func requestGlossary(ctx context.Context, rl *RateLimiter, opts Options, title, text string, prior *library.Glossary) (library.Glossary, error) {
	content, err := callOpenAI(ctx, rl, opts, chatRequest{
		Messages: []message{{Role: "developer", Content: glossaryPrompt(opts.Lang, title, prior)}, {Role: "user", Content: sampleLines(text)}},
		Format:   glossaryFormat,
		Glossary: true,
	})
	if err != nil {
		return library.Glossary{}, err
	}
	var g library.Glossary
	if err := json.Unmarshal([]byte(normalizeModelText(content)), &g); err != nil {
		return library.Glossary{}, fmt.Errorf("glossary is not valid JSON: %v: %w", err, errBadOutput)
	}
	return g, nil
}

// buildGlossary asks the model for a glossary of one file. The result is compact JSON.
func buildGlossary(ctx context.Context, rl *RateLimiter, opts Options, title string, src []subs.Block) (string, error) {
	var b strings.Builder
	blockLines(&b, src)
	g, err := requestGlossary(ctx, rl, opts, title, b.String(), nil)
	if err != nil {
		return "", err
	}
	return glossaryJSON(g), nil
}

func glossaryJSON(g library.Glossary) string {
	data, _ := json.Marshal(g)
	return string(data)
}

// BuildShowGlossary is the season pass: one request over several episodes of a show,
// starting from what the library already knows (prior). It returns only what the model
// found new; merging into the library is the caller's job (library.AddGlossary).
func BuildShowGlossary(ctx context.Context, rl *RateLimiter, opts Options, show string, episodes [][]subs.Block, prior library.Glossary) (library.Glossary, error) {
	var b strings.Builder
	for n, ep := range episodes {
		fmt.Fprintf(&b, "## Episode %d\n", n+1)
		blockLines(&b, ep)
	}
	text := b.String()
	relevant := prior.Relevant(text)
	return requestGlossary(ctx, rl, opts, show, text, &relevant)
}

func cmpStr(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// ── Title from the file name ──────────────────────────────────────────────────

var reQuality = regexp.MustCompile(`(?i)[ ._-](2160p|1080p|720p|480p|4k|uhd|web[ ._-]?dl|webrip|bdrip|blu[ ._-]?ray|bdremux|remux|hdtv|amzn|nf|dsnp|hmax|x26[45]|h[ ._]?26[45]|hevc)\b.*$`)

// titleFromPath turns "Show.S01E02.Name.1080p.WEB-DL.sub.1.eng.srt" into "Show S01E02 Name"
// so the model knows what it is translating.
func titleFromPath(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if i := strings.Index(strings.ToLower(base), ".sub."); i > 0 {
		base = base[:i]
	}
	base = reQuality.ReplaceAllString(base, "")
	base = strings.NewReplacer(".", " ", "_", " ").Replace(base)
	return strings.Join(strings.Fields(base), " ")
}

var reOSeries = regexp.MustCompile(`^o\d`)
