package platform

import (
	"slices"
	"testing"
)

// With the window's own picker set, files and folders both go through it.
func TestOwnPicker(t *testing.T) {
	defer SetFilePicker(nil)
	var gotExts []string
	var gotFolder bool
	var answer []string
	SetFilePicker(func(_ string, exts []string, folder bool) ([]string, error) {
		gotExts, gotFolder = exts, folder
		return answer, nil
	})

	answer = []string{"/v/a.srt", "/v/b.mkv"}
	files, err := PickFiles("t", FileFilter{"All", []string{".srt", ".mkv"}}, FileFilter{"Subs", []string{".srt"}})
	if err != nil || !slices.Equal(files, answer) || gotFolder || !slices.Equal(gotExts, []string{".srt", ".mkv"}) {
		t.Errorf("files = %v, %v; asked exts=%v folder=%v", files, err, gotExts, gotFolder)
	}
	answer = []string{"/v"}
	if dir, err := PickFolder("t"); err != nil || dir != "/v" || !gotFolder {
		t.Errorf("folder = %q, %v; asked folder=%v", dir, err, gotFolder)
	}
	answer = nil
	if dir, err := PickFolder("t"); err != nil || dir != "" {
		t.Errorf("cancelled folder = %q, %v", dir, err)
	}
}
