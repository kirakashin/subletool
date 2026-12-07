package library

import (
	"reflect"
	"testing"
)

func TestParseName(t *testing.T) {
	cases := map[string][2]string{
		`C:\video\Noras.Harbor.Lights.S06E02.The.Keepers.Letter.to.Uncle.Tim.1080p.NF.WEB-DL.MULTi.mkv`: {"Noras Harbor Lights", "S06E02"},
		"Quiet Room Show - S03E01 - A Letter in a Bottle.sub.1.eng.srt":                                    {"Quiet Room Show", "S03E01"},
		"the.bakery.us.s2e05.720p.hdtv.srt":                                                                      {"the bakery us", "S02E05"},
		"Midnight 1x07.mkv":                                                                                     {"Midnight", "S01E07"},
		"Harvest.2026.1080p.AMZN.WEB-DL.DDP5.1.H.264 (1).sub.1.eng.srt":                                             {"Harvest", ""},
		"Lantern (2024) S01E03.mkv":                                                                               {"Lantern", "S01E03"},
		"Маяк.S02E01.mkv":                                                                                     {"Маяк", "S02E01"},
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
		"Law & Order: SVU":         "law and order svu",
		"Ёлки-палки":               "елки палки",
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
		{Name: "Josh", Rendering: "Джош"},          // first name of a known person
		{Name: "Sam Field", Rendering: "Сэм Филд"}, // same person, name now in the source language
		{Name: "Zac Stone", Rendering: "Зак Стоун"}, // new
	}}
	got := Merge(base, add)
	if len(got.Characters) != 3 || got.Characters[2].Name != "Zac Stone" {
		t.Errorf("characters = %+v", got.Characters)
	}
}
