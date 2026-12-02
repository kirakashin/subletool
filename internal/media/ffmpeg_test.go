package media

import (
	"path/filepath"
	"testing"
)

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
