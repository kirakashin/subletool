package server

import "testing"

func TestCheckSingleKind(t *testing.T) {
	v := batchItem{VideoFile: "a.mkv"}
	s := batchItem{SRTFile: "a.srt"}
	cases := []struct {
		name  string
		items []batchItem
		ok    bool
	}{
		{"only videos", []batchItem{v, v}, true},
		{"only subtitles", []batchItem{s, s}, true},
		{"mixed", []batchItem{v, s}, false},
		{"both fields", []batchItem{{VideoFile: "a.mkv", SRTFile: "a.srt"}}, false},
		{"empty item", []batchItem{{}}, false},
	}
	for _, c := range cases {
		if err := checkSingleKind(c.items); (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
	}
}
