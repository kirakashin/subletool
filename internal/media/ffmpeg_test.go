package media

import (
	"fmt"
	"strings"

	"github.com/kirakashin/subletool/internal/events"
	"path/filepath"
	"testing"
)

func TestParseProbe(t *testing.T) {
	out := []byte(`{"streams":[
	  {"index":2,"codec_name":"subrip","tags":{"language":"eng","DURATION":"01:43:10.476000000","NUMBER_OF_FRAMES":"1430","NUMBER_OF_BYTES":"40796"}},
	  {"index":3,"codec_name":"ass","tags":{"title":"Signs","NUMBER_OF_FRAMES-eng":"12"}},
	  {"index":4,"codec_name":"hdmv_pgs_subtitle"}],
	  "format":{"duration":"6190.5"}}`)
	s, err := parseProbe(out)
	if err != nil {
		t.Fatal(err)
	}
	if s[0].Cues != 1430 || s[0].TextBytes != 40796 || int(s[0].Duration) != 6190 || s[0].Language != "eng" || !s[0].Translatable {
		t.Errorf("stream 0 = %+v", s[0])
	}
	if s[1].Cues != 12 || s[1].Language != "und" || s[1].Title != "Signs" || s[1].Duration != 6190.5 {
		t.Errorf("stream 1 = %+v", s[1])
	}
	if s[2].Translatable || s[2].SelectionN != 3 {
		t.Errorf("stream 2 = %+v", s[2])
	}
}

func TestKindOf(t *testing.T) {
	for p, want := range map[string]Kind{
		"a.MKV": KindVideo, "a.mks": KindVideo, "x/y.m2ts": KindVideo,
		"a.srt": KindSubtitle, "a.ASS": KindSubtitle, "a.ssa": KindSubtitle, "a.vtt": KindSubtitle,
		"a.sup": KindOther, "a.txt": KindOther, "noext": KindOther,
	} {
		if got := KindOf(p); got != want {
			t.Errorf("KindOf(%q) = %s, want %s", p, got, want)
		}
	}
}

func TestOutputPath(t *testing.T) {
	dir := filepath.Join("films", "x")
	video := filepath.Join(dir, "Movie.2026.mkv")
	cases := []struct {
		s    Stream
		want string
	}{
		{Stream{Index: 3, SelectionN: 1, Codec: "subrip", Language: "eng"}, "Movie.2026.sub.1.eng.srt"},
		{Stream{Index: 4, SelectionN: 2, Codec: "ass", Language: "rus", Title: "Full: Signs/Songs"}, "Movie.2026.sub.2.rus.Full_ Signs_Songs.ass"},
		{Stream{Index: 5, SelectionN: 3, Codec: "webvtt", Language: ""}, "Movie.2026.sub.3.und.vtt"},
		{Stream{Index: 6, SelectionN: 4, Codec: "hdmv_pgs_subtitle", Language: "jpn", Title: "  SDH  "}, "Movie.2026.sub.4.jpn.SDH.sup"},
		{Stream{Index: 7, Codec: "dvd_subtitle", Language: "fre"}, "Movie.2026.sub.7.fre.sub"},
	}
	for _, c := range cases {
		if got := OutputPath(video, c.s); got != filepath.Join(dir, c.want) {
			t.Errorf("OutputPath(%+v) = %q, want %q", c.s, filepath.Base(got), c.want)
		}
	}
}

func TestTranslatable(t *testing.T) {
	for codec, want := range map[string]bool{
		"subrip": true, "ass": true, "webvtt": true, "mov_text": true, "": true,
		"hdmv_pgs_subtitle": false, "dvd_subtitle": false, "dvb_subtitle": false, "XSUB": false,
	} {
		if got := translatable(codec); got != want {
			t.Errorf("translatable(%q) = %v, want %v", codec, got, want)
		}
	}
}

func TestErrorLineWriterTail(t *testing.T) {
	var warns []string
	w := &errorLineWriter{log: func(e events.Event) { warns = append(warns, e.Message) }}
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(w, "line %d\r\n", i)
	}
	fmt.Fprint(w, "Invalid data found") // no trailing newline
	lines := strings.Split(w.tail(), "\n")
	if len(lines) != stderrTailLines || lines[0] != "line 32" || lines[len(lines)-1] != "Invalid data found" {
		t.Errorf("tail = %q", lines)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings %q", warns)
	}
}
