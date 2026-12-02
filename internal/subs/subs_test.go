package subs

import (
	"strings"
	"testing"
)

func TestParseSRT(t *testing.T) {
	in := "\r\n1\r\n00:00:01,000 --> 00:00:02,000\r\nHello\r\nworld\r\n\r\n\r\n" +
		"2\r\n00:00:03,000 --> 00:00:04,500\r\nBye\r\n"
	got, err := ParseSRT(in)
	if err != nil {
		t.Fatal(err)
	}
	want := []Block{
		{"1", "00:00:01,000 --> 00:00:02,000", "Hello\nworld"},
		{"2", "00:00:03,000 --> 00:00:04,500", "Bye"},
	}
	assertBlocks(t, got, want)
}

func TestParseSRTRejectsGarbageBlock(t *testing.T) {
	if _, err := ParseSRT("1\n00:00:01,000 --> 00:00:02,000\nHi\n\njust text\n"); err == nil {
		t.Fatal("expected error for block without timestamp")
	}
}

func TestJoinSRTRoundTrip(t *testing.T) {
	blocks := []Block{{"1", "00:00:01,000 --> 00:00:02,000", "a\nb"}, {"2", "00:00:03,000 --> 00:00:04,000", "c"}}
	out := JoinSRT(blocks)
	if want := "1\r\n00:00:01,000 --> 00:00:02,000\r\na\r\nb\r\n\r\n2\r\n00:00:03,000 --> 00:00:04,000\r\nc\r\n"; out != want {
		t.Fatalf("JoinSRT = %q, want %q", out, want)
	}
	back, err := ParseSRT(out)
	if err != nil {
		t.Fatal(err)
	}
	assertBlocks(t, back, blocks)
}

func TestParseVTT(t *testing.T) {
	in := "WEBVTT\n\nNOTE a comment\n\nSTYLE\n::cue { color: red }\n\n" +
		"intro\n00:01.000 --> 00:02.500 align:start\nFirst\n\n" +
		"01:02:03.004 --> 01:02:05.000\n<i>Second</i>\nline\n\n" +
		"00:10.000 --> 00:11.000\n\n" + // empty cue: skipped
		"00:12.000 --> 00:13.000\nThird\n"
	got, err := ParseVTT(in)
	if err != nil {
		t.Fatal(err)
	}
	want := []Block{
		{"1", "00:00:01,000 --> 00:00:02,500", "First"},
		{"2", "01:02:03,004 --> 01:02:05,000", "<i>Second</i>\nline"},
		{"3", "00:00:12,000 --> 00:00:13,000", "Third"},
	}
	assertBlocks(t, got, want)
}

func TestParseVTTEmpty(t *testing.T) {
	if _, err := ParseVTT("WEBVTT\n\nNOTE nothing here\n"); err == nil {
		t.Fatal("expected error for VTT without cues")
	}
}

func TestAssTSToSRT(t *testing.T) {
	cases := map[string]string{
		"0:00:01.50":  "00:00:01,500",
		"1:23:45.67":  "01:23:45,670",
		"12:00:00.00": "12:00:00,000",
		"05:06.07":    "00:05:06,070",
	}
	for in, want := range cases {
		if got := assTSToSRT(in); got != want {
			t.Errorf("assTSToSRT(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseASS(t *testing.T) {
	in := strings.Join([]string{
		"[Script Info]",
		"Title: test",
		"",
		"[Events]",
		"Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text",
		`Dialogue: 0,0:00:01.00,0:00:02.50,Default,,0,0,0,,{\an8}Hello\Nworld`,
		`Comment: 0,0:00:02.00,0:00:03.00,Default,,0,0,0,,not dialogue`,
		`Dialogue: 0,0:00:03.00,0:00:04.00,Default,,0,0,0,,{\b1}{\i1}`, // only tags: skipped
		`Dialogue: 0,0:00:05.00,0:00:06.00,Default,,0,0,0,,Wait, what? No, really.`,
	}, "\r\n")
	got, err := ParseASS(in)
	if err != nil {
		t.Fatal(err)
	}
	want := []Block{
		{"1", "00:00:01,000 --> 00:00:02,500", "Hello\nworld"},
		{"2", "00:00:05,000 --> 00:00:06,000", "Wait, what? No, really."},
	}
	assertBlocks(t, got, want)
}

func TestParseASSErrors(t *testing.T) {
	if _, err := ParseASS("[Script Info]\nTitle: x\n"); err == nil {
		t.Error("expected error without [Events]")
	}
	if _, err := ParseASS("[Events]\nFormat: Layer, Style\n"); err == nil {
		t.Error("expected error without Start/End/Text columns")
	}
}

func TestParseByExtension(t *testing.T) {
	srt := "\uFEFF1\n00:00:01,000 --> 00:00:02,000\nHi\n"
	if b, _, err := Parse("x.SRT", []byte(srt)); err != nil || len(b) != 1 || b[0].Number != "1" {
		t.Errorf("Parse srt with BOM: %v %v", b, err)
	}
	if _, _, err := Parse("x.vtt", []byte(srt)); err != nil {
		t.Errorf("Parse vtt: %v", err) // SRT-looking content still has "-->" cues
	}
	if _, _, err := Parse("x.ass", []byte(srt)); err == nil {
		t.Error("Parse ass: expected error for non-ASS content")
	}
}

func TestValidate(t *testing.T) {
	src := []Block{{"1", "00:00:01,000 --> 00:00:02,000", "Hi"}, {"2", "00:00:03,000 --> 00:00:04,000", "Bye"}}
	ok := []Block{{"1", "00:00:01,000 --> 00:00:02,000 ", "Привет"}, {"2", "00:00:03,000 --> 00:00:04,000", "Пока"}}
	if err := Validate(src, ok); err != nil {
		t.Errorf("valid translation rejected: %v", err)
	}
	if err := Validate(src, ok[:1]); err == nil {
		t.Error("count mismatch not detected")
	}
	badNum := []Block{ok[0], {"3", ok[1].Time, "Пока"}}
	if err := Validate(src, badNum); err == nil {
		t.Error("number change not detected")
	}
	badTime := []Block{ok[0], {"2", "00:00:03,000 --> 00:00:04,001", "Пока"}}
	if err := Validate(src, badTime); err == nil {
		t.Error("timestamp change not detected")
	}
}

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
		if got := LangSuffix(in); got != want {
			t.Errorf("LangSuffix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOutputName(t *testing.T) {
	cases := []struct{ base, lang, want string }{
		{"Movie.sub.1.eng.srt", "Russian", "Movie.sub.1.ru.srt"},
		{"Movie.sub.1.ENG.srt", "German", "Movie.sub.1.de.srt"},
		{"Movie.en.srt", "French", "Movie.fr.srt"},
		{"Movie.srt", "Russian", "Movie.ru.srt"},
		{"Movie.vtt", "Spanish", "Movie.es.srt"},
		{"Movie.sub.2.eng.Full.ass", "Russian", "Movie.sub.2.eng.Full.ru.srt"},
		{"Movie.Golden.srt", "Russian", "Movie.Golden.ru.srt"}, // ".en" must match only as a whole suffix
	}
	for _, c := range cases {
		if got := OutputName(c.base, c.lang); got != c.want {
			t.Errorf("OutputName(%q, %q) = %q, want %q", c.base, c.lang, got, c.want)
		}
	}
}

func assertBlocks(t *testing.T, got, want []Block) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d blocks, want %d: %#v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("block %d:\n got  %#v\n want %#v", i, got[i], want[i])
		}
	}
}

func TestParseSRTWhitespaceSeparatorAndEmptyBlock(t *testing.T) {
	in := "1\r\n00:00:01,000 --> 00:00:02,000\r\nHello\r\n   \r\n2\r\n00:00:03,000 --> 00:00:04,000\r\n\t\r\n" +
		"3\r\n00:00:05,000 --> 00:00:06,000\r\nBye\r\n"
	got, err := ParseSRT(in)
	if err != nil {
		t.Fatal(err)
	}
	assertBlocks(t, got, []Block{
		{"1", "00:00:01,000 --> 00:00:02,000", "Hello"},
		{"2", "00:00:03,000 --> 00:00:04,000", ""},
		{"3", "00:00:05,000 --> 00:00:06,000", "Bye"},
	})
	back, err := ParseSRT(JoinSRT(got))
	if err != nil {
		t.Fatal(err)
	}
	assertBlocks(t, back, got)
}

func TestParseVTTKeywordNeedsBoundary(t *testing.T) {
	in := "WEBVTT\n\nnote-1\n00:01.000 --> 00:02.000\nKept\n\nNOTE\tcomment\n\nSTYLEfoo\n00:03.000 --> 00:04.000\nAlso kept\n\nNOTE\nskipped\n"
	got, err := ParseVTT(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Text != "Kept" || got[1].Text != "Also kept" {
		t.Errorf("got %#v", got)
	}
}

func TestDecode(t *testing.T) {
	utf16le := []byte{0xFF, 0xFE, 'H', 0, 'i', 0, 0x3F, 0x04, 0} // "Hi" + "п" + stray odd byte
	if s, w := Decode(utf16le); s != "Hiп" || w != "" {
		t.Errorf("utf16le: %q %q", s, w)
	}
	utf16be := []byte{0xFE, 0xFF, 0, 'H', 0x04, 0x3F}
	if s, _ := Decode(utf16be); s != "Hп" {
		t.Errorf("utf16be: %q", s)
	}
	// "Привет" in Windows-1251.
	if s, w := Decode([]byte{0xCF, 0xF0, 0xE8, 0xE2, 0xE5, 0xF2}); s != "Привет" || w == "" {
		t.Errorf("cp1251: %q %q", s, w)
	}
	// "café" in Windows-1252.
	if s, w := Decode([]byte("caf\xe9")); s != "café" || w == "" {
		t.Errorf("cp1252: %q %q", s, w)
	}
	if s, w := Decode([]byte("\xEF\xBB\xBFplain")); s != "plain" || w != "" {
		t.Errorf("utf8: %q %q", s, w)
	}
}

func TestParseASSDetails(t *testing.T) {
	in := strings.Join([]string{
		"[Events]",
		"Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text",
		`Dialogue: 0,0:00:09.5,0:00:10.00,Default,,0,0,0,,Late`,
		`Dialogue: 0,0:00:01.05,0:00:02.123,Default,,0,0,0,,Non\hbreaking`,
		`Dialogue: 0,0:00:03.00,0:00:04.00,Default,,0,0,0,,{\p1}m 0 0 l 100 0 100 100{\p0}`,
	}, "\n")
	got, err := ParseASS(in)
	if err != nil {
		t.Fatal(err)
	}
	assertBlocks(t, got, []Block{
		{"1", "00:00:01,050 --> 00:00:02,123", "Non breaking"},
		{"2", "00:00:09,500 --> 00:00:10,000", "Late"},
	})
	for in, want := range map[string]string{"0:00:01.5": "00:00:01,500", "0:00:01.05": "00:00:01,050", "0:00:01.123": "00:00:01,123"} {
		if got := assTSToSRT(in); got != want {
			t.Errorf("assTSToSRT(%q) = %q, want %q", in, got, want)
		}
	}
}
