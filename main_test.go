package main

import "testing"

func TestLangSuffix(t *testing.T) {
	cases := map[string]string{
		"Russian":     "ru",
		"  russian  ": "ru",
		"Русский":     "ru",
		"German":      "de",
		"немецкий":    "de",
		"Japanese":    "ja",
		"de":          "de",
		"pt-BR":       "pt-br",
		"Old English": "old-english",
		"Klingon":     "klingon",
		"":            "ru",
		"!!!":         "translated",
	}
	for in, want := range cases {
		if got := langSuffix(in); got != want {
			t.Errorf("langSuffix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOutputName(t *testing.T) {
	cases := []struct{ base, ext, lang, want string }{
		{"Movie.sub.1.eng.srt", ".srt", "Russian", "Movie.sub.1.ru.srt"},
		{"Movie.sub.1.ENG.srt", ".srt", "German", "Movie.sub.1.de.srt"},
		{"Movie.en.srt", ".srt", "French", "Movie.fr.srt"},
		{"Movie.srt", ".srt", "Russian", "Movie.ru.srt"},
		{"Movie.vtt", ".srt", "Spanish", "Movie.es.srt"},
		{"Movie.sub.2.eng.Full.ass", ".srt", "Russian", "Movie.sub.2.eng.Full.ru.srt"},
		{"Movie.Golden.srt", ".srt", "Russian", "Movie.Golden.ru.srt"}, // ".en" must match only as a whole suffix
	}
	for _, c := range cases {
		if got := outputName(c.base, c.ext, c.lang); got != c.want {
			t.Errorf("outputName(%q, %q, %q) = %q, want %q", c.base, c.ext, c.lang, got, c.want)
		}
	}
}
