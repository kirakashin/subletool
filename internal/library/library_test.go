package library

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseName(t *testing.T) {
	cases := map[string][2]string{
		filepath.Join("films", "Noras.Harbor.Lights.S06E02.The.Keepers.Letter.to.Uncle.Tim.1080p.NF.WEB-DL.MULTi.mkv"): {"Noras Harbor Lights", "S06E02"},
		"Quiet Room Show - S03E01 - A Letter in a Bottle.sub.1.eng.srt":                                                {"Quiet Room Show", "S03E01"},
		"the.bakery.us.s2e05.720p.hdtv.srt":                                                                            {"the bakery us", "S02E05"},
		"Midnight 1x07.mkv":                                                                                            {"Midnight", "S01E07"},
		"Harvest.2026.1080p.AMZN.WEB-DL.DDP5.1.H.264 (1).sub.1.eng.srt":                                                {"Harvest", ""},
		"Lantern (2024) S01E03.mkv":                                                                                    {"Lantern", "S01E03"},
		"Маяк.S02E01.mkv":                                                                                              {"Маяк", "S02E01"},
	}
	for in, want := range cases {
		if show, code := ParseName(in); show != want[0] || code != want[1] {
			t.Errorf("ParseName(%q) = %q, %q; want %q, %q", in, show, code, want[0], want[1])
		}
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"Nora's Harbor Lights": "noras harbor lights",
		"Law & Order: SVU":     "law and order svu",
		"Ёлки-палки":           "елки палки",
	} {
		if got := normalize(in); got != want {
			t.Errorf("normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLibraryMatchCreateAlias(t *testing.T) {
	l := Open(t.TempDir())
	if m := l.Match("Noras.Harbor.Lights.S06E01.mkv"); m.Show != nil || m.Guess != "Noras Harbor Lights" || m.Code != "S06E01" {
		t.Fatalf("empty library: %+v", m)
	}
	s, err := l.Create("Nora's Harbor Lights", "Noras Harbor Lights")
	if err != nil {
		t.Fatal(err)
	}
	if m := l.Match("Noras.Harbor.Lights.S06E02.mkv"); m.Show == nil || !m.Confident || m.Show.ID != s.ID {
		t.Errorf("exact alias: %+v", m)
	}
	// A differently named release: only a candidate until the user confirms it.
	m := l.Match("Nora.no.Minato.no.Akari.Harbor.Lights.S06E03.mkv")
	if m.Show != nil || len(m.Candidates) != 0 {
		t.Logf("weak similarity → %+v", m)
	}
	m = l.Match("Harbor.Lights.Noras.S06E03.mkv") // same words, other order
	if m.Show == nil && (len(m.Candidates) == 0 || m.Candidates[0].ID != s.ID) {
		t.Errorf("reordered name should be offered: %+v", m)
	}
	if err := l.AddAlias(s.ID, "Нора"); err != nil {
		t.Fatal(err)
	}
	if m := l.Match("Нора.S06E04.mkv"); m.Show == nil || m.Show.ID != s.ID {
		t.Errorf("Russian alias: %+v", m)
	}
	if s2, _ := l.Create("Nora's Harbor Lights", ""); s2.ID == s.ID {
		t.Error("second show with the same name must get its own id")
	}
	if got := len(l.List()); got != 2 {
		t.Errorf("List = %d shows", got)
	}
}

func TestMergeKeepsEstablished(t *testing.T) {
	base := Glossary{Summary: "S", Characters: []Character{{Name: "Edgar Moreau", Rendering: "Эдгар Моро"}}, Terms: []Term{{"Long Night Race", "Долгая ночь"}}}
	add := Glossary{Summary: "other", Style: "casual",
		Characters: []Character{{Name: "edgar moreau", Rendering: "Эдгард"}, {Name: "Tommy Reed", Rendering: "Томми Рид"}},
		Terms:      []Term{{"long night race", "LNR"}, {"Spin", "Вращение"}}}
	got := Merge(base, add)
	if got.Summary != "S" || got.Style != "casual" {
		t.Errorf("summary/style: %+v", got)
	}
	if len(got.Characters) != 2 || got.Characters[0].Rendering != "Эдгар Моро" || got.Characters[1].Name != "Tommy Reed" {
		t.Errorf("characters: %+v", got.Characters)
	}
	if len(got.Terms) != 2 || got.Terms[0].Translation != "Долгая ночь" {
		t.Errorf("terms: %+v", got.Terms)
	}
}

func TestRelevant(t *testing.T) {
	g := Glossary{Summary: "S", Style: "St",
		Characters: []Character{{Name: "Tommy Reed"}, {Name: "Victor Lane"}, {Name: "Lucy"}},
		Terms:      []Term{{"Long Night Race", ""}, {"Old Bell", ""}}}
	r := g.Relevant("Tommy, wait! The Long Night Race starts now.\nLUCY!")
	var names []string
	for _, c := range r.Characters {
		names = append(names, c.Name)
	}
	if !reflect.DeepEqual(names, []string{"Tommy Reed", "Lucy"}) || len(r.Terms) != 1 || r.Summary != "S" {
		t.Errorf("Relevant = %+v", r)
	}
}

func TestGlossaryAndEpisodes(t *testing.T) {
	l := Open(t.TempDir())
	s, _ := l.Create("Show", "")
	l.AddGlossary(s.ID, "ru", Glossary{Characters: []Character{{Name: "A", Rendering: "А"}}})
	g, _ := l.AddGlossary(s.ID, "ru", Glossary{Characters: []Character{{Name: "A", Rendering: "Эй"}, {Name: "B"}}})
	if len(g.Characters) != 2 || g.Characters[0].Rendering != "А" {
		t.Errorf("merged = %+v", g)
	}
	l.RecordEpisode(s.ID, "ru", "S01E01", `C:\x\Show.S01E01.srt`)
	l.RecordEpisode(s.ID, "ru", "S01E01", `C:\x\Show.S01E01.srt`) // re-translation: no duplicate
	l.RecordEpisode(s.ID, "ru", "S01E02", `C:\x\Show.S01E02.srt`)
	k, _ := l.Knowledge(s.ID, "ru")
	if len(k.Episodes) != 2 || len(k.Glossary.Characters) != 2 {
		t.Errorf("knowledge = %+v", k)
	}
	if k, _ := l.Knowledge(s.ID, "de"); len(k.Episodes) != 0 {
		t.Error("other language must be separate")
	}
	if l.List()[0].Episodes != 2 {
		t.Errorf("List episodes = %d", l.List()[0].Episodes)
	}
}

func TestMergeDropsDuplicatePeople(t *testing.T) {
	base := Glossary{Characters: []Character{{Name: "Josh Miller", Rendering: "Джош Миллер"}, {Name: "Сэм Филд", Rendering: "Сэм Филд"}}}
	add := Glossary{Characters: []Character{
		{Name: "Josh", Rendering: "Джош"},           // first name of a known person
		{Name: "Sam Field", Rendering: "Сэм Филд"},  // same person, name now in the source language
		{Name: "Zac Stone", Rendering: "Зак Стоун"}, // new
	}}
	got := Merge(base, add)
	if len(got.Characters) != 3 || got.Characters[2].Name != "Zac Stone" {
		t.Errorf("characters = %+v", got.Characters)
	}
}

func TestUpdateDeleteMerge(t *testing.T) {
	l := Open(t.TempDir())
	a, _ := l.Create("Nora", "noras harbor lights")
	b, _ := l.Create("Нора", "norochka")
	l.AddGlossary(a.ID, "ru", Glossary{Characters: []Character{{Name: "Edgar", Rendering: "Эдгар"}}})
	l.AddGlossary(b.ID, "ru", Glossary{Characters: []Character{{Name: "Edgar", Rendering: "Эдгард"}, {Name: "Lucy", Rendering: "Люси"}}})
	l.RecordEpisode(a.ID, "ru", "S06E01", "a1.srt")
	l.RecordEpisode(b.ID, "ru", "S06E01", "a1-dup.srt") // same episode code: not counted twice
	l.RecordEpisode(b.ID, "ru", "S06E02", "a2.srt")

	// Update: rename, edit aliases and fix a rendering by hand; junk rows are dropped.
	s, err := l.Update(a.ID, "Nora's Harbor Lights", []string{"Noras Harbor Lights", " ", "NHLT"},
		map[string]Glossary{"ru": {Characters: []Character{{Name: " Edgar ", Rendering: "Эдгар Моро", Gender: "male"}, {Name: ""}, {Name: "Tommy", Gender: "weird"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "Nora's Harbor Lights" || len(s.Aliases) != 2 { // the name and "Noras Harbor Lights" are one alias
		t.Errorf("name/aliases = %q %v", s.Name, s.Aliases)
	}
	g := s.Langs["ru"].Glossary
	if len(g.Characters) != 2 || g.Characters[0].Name != "Edgar" || g.Characters[0].Rendering != "Эдгар Моро" || g.Characters[1].Gender != "unknown" {
		t.Errorf("glossary = %+v", g)
	}
	if len(s.Langs["ru"].Episodes) != 1 {
		t.Error("update must keep episodes")
	}
	if m := l.Match("NHLT.S06E03.mkv"); m.Show == nil || m.Show.ID != a.ID {
		t.Errorf("new alias not matched: %+v", m)
	}
	if _, err := l.Update(a.ID, "  ", nil, nil); err == nil {
		t.Error("empty name accepted")
	}

	// Merge the duplicate into the edited show: its fixes win, new entries/episodes/aliases come along.
	m, err := l.MergeInto(b.ID, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	k := m.Langs["ru"]
	if k.Glossary.Characters[0].Rendering != "Эдгар Моро" || len(k.Glossary.Characters) != 3 || len(k.Episodes) != 2 {
		t.Errorf("merged = %+v", k)
	}
	if mm := l.Match("norochka.S06E09.mkv"); mm.Show == nil || mm.Show.ID != a.ID {
		t.Errorf("alias of the merged show not carried over: %+v", mm)
	}
	if _, err := l.Get(b.ID); err == nil {
		t.Error("merged show must be deleted")
	}
	if _, err := l.MergeInto(a.ID, a.ID); err == nil {
		t.Error("self-merge accepted")
	}
	if err := l.Delete(a.ID); err != nil || len(l.List()) != 0 {
		t.Errorf("delete: %v, left %d", err, len(l.List()))
	}
}
