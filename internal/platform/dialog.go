// Package platform wraps the OS-specific bits: native file dialogs, opening the browser,
// hiding console windows of child processes.
package platform

import (
	"errors"
	"slices"

	"github.com/ncruces/zenity"
)

var dialogOwner any

// SetDialogOwner makes file dialogs modal to the given native window (HWND on Windows).
func SetDialogOwner(hwnd uintptr) { dialogOwner = hwnd }

var filePicker func(title string, exts []string) ([]string, error)

// SetFilePicker replaces the dialog with the app window's own one (macOS: there zenity runs
// osascript, whose dialog can open behind the window and outlives the app). pick gets the
// extensions of all filters (".srt") and returns nil, nil when cancelled.
func SetFilePicker(pick func(title string, exts []string) ([]string, error)) { filePicker = pick }

// FileFilter is one entry of the dialog's file type list; Exts like ".srt".
type FileFilter struct {
	Name string
	Exts []string
}

// PickFiles shows a native multi-select file dialog. A cancelled dialog returns nil, nil.
// On Linux it needs zenity, qarma or kdialog installed (present on most desktops).
func PickFiles(title string, filters ...FileFilter) ([]string, error) {
	if filePicker != nil {
		var exts []string
		for _, f := range filters {
			for _, e := range f.Exts {
				if !slices.Contains(exts, e) {
					exts = append(exts, e)
				}
			}
		}
		return filePicker(title, exts)
	}
	zf := make(zenity.FileFilters, 0, len(filters)+1)
	for _, f := range filters {
		patterns := make([]string, len(f.Exts))
		for i, e := range f.Exts {
			patterns[i] = "*" + e
		}
		zf = append(zf, zenity.FileFilter{Name: f.Name, Patterns: patterns, CaseFold: true})
	}
	zf = append(zf, zenity.FileFilter{Name: "All files", Patterns: []string{"*"}})

	opts := []zenity.Option{zenity.Title(title), zf}
	if dialogOwner != nil {
		opts = append(opts, zenity.Attach(dialogOwner), zenity.Modal())
	}
	paths, err := zenity.SelectFileMultiple(opts...)
	if errors.Is(err, zenity.ErrCanceled) {
		return nil, nil
	}
	return paths, err
}
