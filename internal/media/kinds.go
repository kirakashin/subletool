package media

import (
	"path/filepath"
	"strings"
)

// Kind is what SubLETool does with a file: extract+translate a video, or translate a subtitle file.
type Kind string

const (
	KindVideo    Kind = "video"
	KindSubtitle Kind = "subtitle"
	KindOther    Kind = "other"
)

// VideoExts are containers ffprobe can list subtitle streams from (.mks = Matroska subtitles only).
var VideoExts = []string{".mkv", ".mks", ".mp4", ".m4v", ".mov", ".avi", ".webm", ".ts", ".m2ts", ".mts", ".wmv", ".flv", ".mpg", ".mpeg"}

// SubtitleExts are formats the translator can read.
var SubtitleExts = []string{".srt", ".vtt", ".ass", ".ssa"}

// KindOf classifies path by extension.
func KindOf(path string) Kind {
	ext := strings.ToLower(filepath.Ext(path))
	for _, e := range VideoExts {
		if ext == e {
			return KindVideo
		}
	}
	for _, e := range SubtitleExts {
		if ext == e {
			return KindSubtitle
		}
	}
	return KindOther
}
