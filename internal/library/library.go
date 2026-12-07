// Package library is SubLETool's local knowledge base: one JSON file per show with its
// names (aliases) and, per target language, the glossary built while translating its
// episodes (characters, terms, style) plus the list of translated episodes. Every new
// episode or season starts from what is already known and adds to it.
package library

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Character is one recurring person or group.
type Character struct {
	Name      string `json:"name"`      // as in the source
	Gender    string `json:"gender"`    // male | female | group | unknown
	Rendering string `json:"rendering"` // how it is written in the target language
	Notes     string `json:"notes"`     // forms of address, nicknames
}

// Term is a recurring name, catchphrase or running joke.
type Term struct {
	Source      string `json:"source"`
	Translation string `json:"translation"`
}

// Glossary is what a translation of the show must stay consistent with.
// Field names match the JSON schema the model answers with (translate.glossaryFormat).
type Glossary struct {
	Summary    string      `json:"summary"`
	Characters []Character `json:"characters"`
	Terms      []Term      `json:"terms"`
	Style      string      `json:"style"`
}

// Empty reports whether g holds nothing worth sending.
func (g *Glossary) Empty() bool {
	return g == nil || (g.Summary == "" && g.Style == "" && len(g.Characters) == 0 && len(g.Terms) == 0)
}

// Merge returns base extended with add. What base already has wins: an established
// rendering of a name never changes because a later episode guessed differently.
func Merge(base, add Glossary) Glossary {
	out := base
	out.Characters = append([]Character(nil), base.Characters...)
	out.Terms = append([]Term(nil), base.Terms...)
	if out.Summary == "" {
		out.Summary = add.Summary
	}
	if out.Style == "" {
		out.Style = add.Style
	}
	for _, c := range add.Characters {
		if normalize(c.Name) != "" && !knownCharacter(out.Characters, c) {
			out.Characters = append(out.Characters, c)
		}
	}
	seenT := map[string]bool{}
	for _, t := range out.Terms {
		seenT[normalize(t.Source)] = true
	}
	for _, t := range add.Terms {
		if k := normalize(t.Source); k != "" && !seenT[k] {
			seenT[k] = true
			out.Terms = append(out.Terms, t)
		}
	}
	return out
}

// knownCharacter reports whether c is already in list: same name or same rendering, or c
// is just the first name of someone known ("Josh" when "Josh Miller" is there).
func knownCharacter(list []Character, c Character) bool {
	n, r := normalize(c.Name), normalize(c.Rendering)
	for _, x := range list {
		xn, xr := normalize(x.Name), normalize(x.Rendering)
		switch {
		case n == xn, r != "" && r == xr, r != "" && r == xn, n == xr:
			return true
		case strings.HasPrefix(xn+" ", n+" ") || (r != "" && strings.HasPrefix(xr+" ", r+" ")):
			return true
		}
	}
	return false
}

// Relevant keeps the characters and terms that occur in text (the episode being
// translated), so a big show glossary doesn't bloat every request. Summary and style stay.
func (g Glossary) Relevant(text string) Glossary {
	hay := " " + normalize(text) + " "
	occurs := func(name string) bool {
		n := normalize(name)
		if n == "" {
			return false
		}
		if strings.Contains(hay, " "+n+" ") {
			return true
		}
		for _, w := range strings.Fields(n) { // "Tommy Reed" matches a line that only says "Tommy"
			if len([]rune(w)) >= 4 && strings.Contains(hay, " "+w+" ") {
				return true
			}
		}
		return false
	}
	out := Glossary{Summary: g.Summary, Style: g.Style}
	for _, c := range g.Characters {
		if occurs(c.Name) {
			out.Characters = append(out.Characters, c)
		}
	}
	for _, t := range g.Terms {
		if occurs(t.Source) {
			out.Terms = append(out.Terms, t)
		}
	}
	return out
}

// Episode is one translated file.
type Episode struct {
	Code string    `json:"code,omitempty"` // S06E02
	File string    `json:"file"`
	At   time.Time `json:"at"`
}

// Knowledge is everything known about a show for one target language.
type Knowledge struct {
	Glossary Glossary  `json:"glossary"`
	Episodes []Episode `json:"episodes"`
	Updated  time.Time `json:"updated"`
}

// Show is one file of the library.
type Show struct {
	ID      string                `json:"id"`
	Name    string                `json:"name"`
	Aliases []string              `json:"aliases"` // normalized
	Langs   map[string]*Knowledge `json:"langs"`   // by language code (subs.LangSuffix)
}

// Summary is what the catalog lists.
type Summary struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Episodes int    `json:"episodes"` // translated, all languages
}

// Library is a directory of show files. Safe for concurrent use.
type Library struct {
	dir string
	mu  sync.Mutex
}

// Open uses dir (created on first write).
func Open(dir string) *Library { return &Library{dir: dir} }

var reSlug = regexp.MustCompile(`[^a-z0-9а-яё]+`)

func slug(name string) string {
	s := strings.Trim(reSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if s == "" {
		s = "show"
	}
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}

func (l *Library) path(id string) string { return filepath.Join(l.dir, id+".json") }

func (l *Library) load(id string) (*Show, error) {
	if id == "" || strings.ContainsAny(id, `/\.`) {
		return nil, fmt.Errorf("bad show id %q", id)
	}
	data, err := os.ReadFile(l.path(id))
	if err != nil {
		return nil, err
	}
	var s Show
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("library file %s: %w", id, err)
	}
	if s.Langs == nil {
		s.Langs = map[string]*Knowledge{}
	}
	return &s, nil
}

func (l *Library) save(s *Show) error {
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(l.dir, s.ID+".*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), l.path(s.ID))
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

func (l *Library) all() []*Show {
	ents, _ := os.ReadDir(l.dir)
	var out []*Show
	for _, e := range ents {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok && !e.IsDir() {
			if s, err := l.load(id); err == nil {
				out = append(out, s)
			}
		}
	}
	return out
}

// List returns the catalog sorted by name.
func (l *Library) List() []Summary {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Summary
	for _, s := range l.all() {
		n := 0
		for _, k := range s.Langs {
			n += len(k.Episodes)
		}
		out = append(out, Summary{ID: s.ID, Name: s.Name, Episodes: n})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// Get returns a show by id.
func (l *Library) Get(id string) (*Show, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.load(id)
}

// Create adds a show named name; alias (the name as seen in file names) is remembered too.
func (l *Library) Create(name, alias string) (*Show, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("empty show name")
	}
	id := slug(name)
	for i := 2; ; i++ { // keep ids unique
		if _, err := os.Stat(l.path(id)); os.IsNotExist(err) {
			break
		}
		id = fmt.Sprintf("%s-%d", slug(name), i)
	}
	s := &Show{ID: id, Name: name, Langs: map[string]*Knowledge{}}
	addAlias(s, name)
	addAlias(s, alias)
	return s, l.save(s)
}

// AddAlias remembers that files named like alias belong to show id.
func (l *Library) AddAlias(id, alias string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := l.load(id)
	if err != nil {
		return err
	}
	if !addAlias(s, alias) {
		return nil
	}
	return l.save(s)
}

func addAlias(s *Show, alias string) bool {
	a := normalize(alias)
	if a == "" {
		return false
	}
	for _, x := range s.Aliases {
		if x == a {
			return false
		}
	}
	s.Aliases = append(s.Aliases, a)
	return true
}

// Knowledge returns what is known about show id in lang (empty if nothing yet).
func (l *Library) Knowledge(id, lang string) (Knowledge, error) {
	s, err := l.Get(id)
	if err != nil {
		return Knowledge{}, err
	}
	if k := s.Langs[lang]; k != nil {
		return *k, nil
	}
	return Knowledge{}, nil
}

// AddGlossary merges g into the show's glossary for lang (existing entries win).
func (l *Library) AddGlossary(id, lang string, g Glossary) (Glossary, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := l.load(id)
	if err != nil {
		return Glossary{}, err
	}
	k := s.Langs[lang]
	if k == nil {
		k = &Knowledge{}
		s.Langs[lang] = k
	}
	k.Glossary = Merge(k.Glossary, g)
	k.Updated = time.Now()
	return k.Glossary, l.save(s)
}

// RecordEpisode notes that file (episode code) was translated into lang.
func (l *Library) RecordEpisode(id, lang, code, file string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := l.load(id)
	if err != nil {
		return err
	}
	k := s.Langs[lang]
	if k == nil {
		k = &Knowledge{}
		s.Langs[lang] = k
	}
	file = filepath.Base(file)
	for i, e := range k.Episodes {
		if e.File == file || (code != "" && e.Code == code) {
			k.Episodes[i] = Episode{Code: code, File: file, At: time.Now()}
			return l.save(s)
		}
	}
	k.Episodes = append(k.Episodes, Episode{Code: code, File: file, At: time.Now()})
	k.Updated = time.Now()
	return l.save(s)
}

// ── Editing (catalog) ────────────────────────────────────────────────────────

var genders = map[string]bool{"male": true, "female": true, "group": true, "unknown": true}

// Clean trims every field, drops rows without a source name and normalizes gender,
// so whatever the editor sends is safe to store.
func (g Glossary) Clean() Glossary {
	out := Glossary{Summary: strings.TrimSpace(g.Summary), Style: strings.TrimSpace(g.Style)}
	for _, c := range g.Characters {
		c = Character{Name: strings.TrimSpace(c.Name), Gender: strings.TrimSpace(c.Gender),
			Rendering: strings.TrimSpace(c.Rendering), Notes: strings.TrimSpace(c.Notes)}
		if c.Name == "" {
			continue
		}
		if !genders[c.Gender] {
			c.Gender = "unknown"
		}
		out.Characters = append(out.Characters, c)
	}
	for _, t := range g.Terms {
		t = Term{Source: strings.TrimSpace(t.Source), Translation: strings.TrimSpace(t.Translation)}
		if t.Source != "" {
			out.Terms = append(out.Terms, t)
		}
	}
	return out
}

// Update replaces the editable parts of a show: its name, aliases and the glossary of every
// language given in glossaries (other languages and the episode lists stay as they are).
func (l *Library) Update(id, name string, aliases []string, glossaries map[string]Glossary) (*Show, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := l.load(id)
	if err != nil {
		return nil, err
	}
	if name = strings.TrimSpace(name); name == "" {
		return nil, errors.New("у сериала должно быть название")
	}
	s.Name = name
	s.Aliases = nil
	addAlias(s, name)
	for _, a := range aliases {
		addAlias(s, a)
	}
	for lang, g := range glossaries {
		k := s.Langs[lang]
		if k == nil {
			k = &Knowledge{}
			s.Langs[lang] = k
		}
		k.Glossary = g.Clean()
		k.Updated = time.Now()
	}
	return s, l.save(s)
}

// Delete removes a show and everything known about it.
func (l *Library) Delete(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := l.load(id); err != nil {
		return err
	}
	return os.Remove(l.path(id))
}

// MergeInto moves show from into show into (for duplicates created under different names):
// aliases are joined, glossaries merged with into's entries winning, episode lists joined;
// then from is deleted.
func (l *Library) MergeInto(from, into string) (*Show, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if from == into {
		return nil, errors.New("нельзя слить сериал сам с собой")
	}
	src, err := l.load(from)
	if err != nil {
		return nil, err
	}
	dst, err := l.load(into)
	if err != nil {
		return nil, err
	}
	for _, a := range append([]string{src.Name}, src.Aliases...) {
		addAlias(dst, a)
	}
	for lang, sk := range src.Langs {
		dk := dst.Langs[lang]
		if dk == nil {
			dk = &Knowledge{}
			dst.Langs[lang] = dk
		}
		dk.Glossary = Merge(dk.Glossary, sk.Glossary)
		for _, e := range sk.Episodes {
			dup := false
			for _, d := range dk.Episodes {
				if d.File == e.File || (e.Code != "" && d.Code == e.Code) {
					dup = true
					break
				}
			}
			if !dup {
				dk.Episodes = append(dk.Episodes, e)
			}
		}
		dk.Updated = time.Now()
	}
	if err := l.save(dst); err != nil {
		return nil, err
	}
	return dst, os.Remove(l.path(from))
}

// ReplaceRendering changes how a name or term is written in lang: every character whose
// rendering is exactly from, and every term translated as from, becomes to.
// It returns how many entries changed.
func (l *Library) ReplaceRendering(id, lang, from, to string) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	if from == "" || to == "" {
		return 0, errors.New("пустая замена")
	}
	s, err := l.load(id)
	if err != nil {
		return 0, err
	}
	k := s.Langs[lang]
	if k == nil {
		return 0, nil
	}
	n := 0
	for i := range k.Glossary.Characters {
		if k.Glossary.Characters[i].Rendering == from {
			k.Glossary.Characters[i].Rendering = to
			n++
		}
	}
	for i := range k.Glossary.Terms {
		if k.Glossary.Terms[i].Translation == from {
			k.Glossary.Terms[i].Translation = to
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	k.Updated = time.Now()
	return n, l.save(s)
}

// ── Matching file names to shows ─────────────────────────────────────────────

var (
	reEpisode  = regexp.MustCompile(`(?i)(?:^|[\s._-])(S(\d{1,2})[\s._-]?E(\d{1,3})|(\d{1,2})x(\d{2,3}))(?:$|[\s._-])`)
	reQuality  = regexp.MustCompile(`(?i)[\s._-](2160p|1080p|720p|480p|4k|uhd|web[\s._-]?dl|webrip|bdrip|blu[\s._-]?ray|bdremux|remux|hdtv|amzn|nf|dsnp|hmax|x26[45]|h[\s._]?26[45]|hevc)\b.*$`)
	reYear     = regexp.MustCompile(`[\s(]((19|20)\d{2})\)?\s*$`)
	reSeason   = regexp.MustCompile(`(?i)\s(season|сезон)\s*\d+\s*$`)
	reSubTrail = regexp.MustCompile(`(?i)\.sub\.\d+(\.[^.]+)*$`)
)

// ParseName extracts the show name and episode code from a video or subtitle file name:
// "Noras.Harbor.Lights.S06E02.The.Keepers.Letter.1080p.NF.mkv" → ("Noras Harbor Lights", "S06E02").
// Without an episode code the whole title (minus year and release tags) is the name.
func ParseName(path string) (show, code string) {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	base = reSubTrail.ReplaceAllString(base, "")
	base = strings.TrimSuffix(strings.TrimSuffix(base, ".eng"), ".en")
	base = reQuality.ReplaceAllString(base, "")
	if m := reEpisode.FindStringSubmatchIndex(base); m != nil {
		sub := reEpisode.FindStringSubmatch(base)
		if sub[2] != "" {
			code = fmt.Sprintf("S%02sE%02s", sub[2], sub[3])
		} else {
			code = fmt.Sprintf("S%02sE%s", sub[4], sub[5])
		}
		base = base[:m[0]]
	}
	show = strings.NewReplacer(".", " ", "_", " ").Replace(base)
	show = strings.Join(strings.Fields(show), " ")
	show = strings.Trim(show, " -–—")
	show = reYear.ReplaceAllString(show, "")
	show = reSeason.ReplaceAllString(show, "")
	return strings.TrimSpace(show), code
}

// normalize makes names comparable: lower case, letters and digits only, single spaces,
// "&" = "and", apostrophes dropped (Nora's = Noras).
func normalize(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "&", " and "))
	s = strings.NewReplacer("'", "", "’", "", "`", "", "ё", "е").Replace(s)
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Match is the result of looking a file name up in the catalog.
type Match struct {
	Guess      string    `json:"guess"`      // show name parsed from the file name
	Code       string    `json:"code"`       // episode code, if any
	Show       *Summary  `json:"show"`       // the matched show, nil if none
	Confident  bool      `json:"confident"`  // exact alias match
	Candidates []Summary `json:"candidates"` // similar shows, best first
}

// Match finds the show a file belongs to: an exact alias match is confident; otherwise
// shows whose names share most words with the guess are offered as candidates.
func (l *Library) Match(path string) Match {
	guess, code := ParseName(path)
	m := Match{Guess: guess, Code: code}
	key := normalize(guess)
	if key == "" {
		return m
	}
	l.mu.Lock()
	shows := l.all()
	l.mu.Unlock()
	type scored struct {
		s     *Show
		score float64
	}
	var cands []scored
	for _, s := range shows {
		best := 0.0
		for _, a := range s.Aliases {
			if a == key {
				sum := summarize(s)
				m.Show, m.Confident = &sum, true
				return m
			}
			best = max(best, similarity(key, a))
		}
		if best >= 0.5 {
			cands = append(cands, scored{s, best})
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].score > cands[j].score })
	for i, c := range cands {
		if i == 5 {
			break
		}
		m.Candidates = append(m.Candidates, summarize(c.s))
	}
	return m
}

func summarize(s *Show) Summary {
	n := 0
	for _, k := range s.Langs {
		n += len(k.Episodes)
	}
	return Summary{ID: s.ID, Name: s.Name, Episodes: n}
}

// similarity is the share of words two normalized names have in common (Jaccard).
func similarity(a, b string) float64 {
	wa, wb := map[string]bool{}, map[string]bool{}
	for _, w := range strings.Fields(a) {
		wa[w] = true
	}
	for _, w := range strings.Fields(b) {
		wb[w] = true
	}
	inter := 0
	for w := range wa {
		if wb[w] {
			inter++
		}
	}
	union := len(wa) + len(wb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}
