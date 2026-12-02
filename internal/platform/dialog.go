// Package platform wraps the OS-specific bits: native file dialogs and opening the browser.
package platform

import (
	"errors"

	"github.com/ncruces/zenity"
)

var dialogOwner any

// SetDialogOwner makes file dialogs modal to the given native window (HWND on Windows).
func SetDialogOwner(hwnd uintptr) { dialogOwner = hwnd }

// Filter selects which files the dialog offers.
type Filter int

const (
	FilterVideo Filter = iota
	FilterSubtitles
)

// PickFiles shows a native multi-select file dialog. A cancelled dialog returns nil, nil.
// On Linux it needs zenity, qarma or kdialog installed (present on most desktops).
func PickFiles(f Filter) ([]string, error) {
	opts := []zenity.Option{zenity.Title("Select video files"), zenity.FileFilters{
		{Name: "Video files", Patterns: []string{"*.mkv", "*.mp4", "*.avi", "*.mov", "*.m4v", "*.webm"}, CaseFold: true},
		{Name: "All files", Patterns: []string{"*"}},
	}}
	if f == FilterSubtitles {
		opts = []zenity.Option{zenity.Title("Select subtitle files"), zenity.FileFilters{
			{Name: "Subtitle files", Patterns: []string{"*.srt", "*.vtt", "*.ass", "*.ssa"}, CaseFold: true},
			{Name: "All files", Patterns: []string{"*"}},
		}}
	}
	if dialogOwner != nil {
		opts = append(opts, zenity.Attach(dialogOwner), zenity.Modal())
	}
	paths, err := zenity.SelectFileMultiple(opts...)
	if errors.Is(err, zenity.ErrCanceled) {
		return nil, nil
	}
	return paths, err
}
