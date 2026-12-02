// Package media lists and extracts subtitle streams from video files via ffprobe/ffmpeg.
package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/kirakashin/subtool/internal/events"
	"github.com/kirakashin/subtool/internal/platform"
)

// Stream is one subtitle stream of a video file.
type Stream struct {
	Index      int    `json:"index"`       // ffmpeg stream index (0:N)
	SelectionN int    `json:"selection_n"` // 1-based position among subtitle streams
	Codec      string `json:"codec"`
	Language   string `json:"language"`
	Title      string `json:"title"`
}

// lookTool returns an error with install instructions when name is not in PATH.
func lookTool(name string) error {
	if _, err := exec.LookPath(name); err == nil {
		return nil
	}
	var hint string
	switch runtime.GOOS {
	case "windows":
		hint = "winget install ffmpeg"
	case "darwin":
		hint = "brew install ffmpeg"
	default:
		hint = "sudo apt install ffmpeg (or your distro's package manager)"
	}
	return fmt.Errorf("%s not found in PATH — install ffmpeg: %s, then restart SubTool", name, hint)
}

// Probe lists the subtitle streams of videoFile.
func Probe(ctx context.Context, videoFile string) ([]Stream, error) {
	if err := lookTool("ffprobe"); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-select_streams", "s",
		"-show_entries", "stream=index,codec_name:stream_tags=language,title",
		"-of", "json",
		videoFile,
	)
	platform.HideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("ffprobe: %s", strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("ffprobe: %w", err)
	}

	var raw struct {
		Streams []struct {
			Index     int    `json:"index"`
			CodecName string `json:"codec_name"`
			Tags      struct {
				Language string `json:"language"`
				Title    string `json:"title"`
			} `json:"tags"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parse ffprobe: %w", err)
	}

	streams := make([]Stream, len(raw.Streams))
	for i, s := range raw.Streams {
		lang := s.Tags.Language
		if lang == "" {
			lang = "und"
		}
		streams[i] = Stream{Index: s.Index, SelectionN: i + 1, Codec: s.CodecName, Language: lang, Title: s.Tags.Title}
	}
	return streams, nil
}

func extension(codec string) string {
	switch strings.ToLower(codec) {
	case "ass", "ssa":
		return ".ass"
	case "webvtt":
		return ".vtt"
	case "hdmv_pgs_subtitle":
		return ".sup"
	case "dvd_subtitle":
		return ".sub"
	default:
		return ".srt"
	}
}

func codecArgs(codec string) []string {
	switch strings.ToLower(codec) {
	case "hdmv_pgs_subtitle", "dvd_subtitle", "ass", "ssa":
		return []string{"-c:s", "copy"}
	case "webvtt":
		return []string{"-c:s", "webvtt"}
	default:
		return []string{"-c:s", "srt"}
	}
}

var (
	reInvalidFN = regexp.MustCompile(`[\\/:*?"<>|]`)
	reSpaces    = regexp.MustCompile(`\s+`)
)

func cleanName(s string) string {
	s = reInvalidFN.ReplaceAllString(strings.TrimSpace(s), "_")
	return reSpaces.ReplaceAllString(s, " ")
}

// OutputPath is where Extract writes stream s of videoFile:
// {videobase}.sub.{N}.{lang}[.{title}].{ext}
func OutputPath(videoFile string, s Stream) string {
	base := strings.TrimSuffix(filepath.Base(videoFile), filepath.Ext(videoFile))
	lang := cleanName(s.Language)
	if lang == "" {
		lang = "und"
	}
	n := s.SelectionN
	if n < 1 {
		n = s.Index
	}
	parts := []string{"sub", strconv.Itoa(n), lang}
	if t := cleanName(s.Title); t != "" {
		parts = append(parts, t)
	}
	return filepath.Join(filepath.Dir(videoFile), base+"."+strings.Join(parts, ".")+extension(s.Codec))
}

// Extract writes stream s of videoFile next to it and returns the output path.
func Extract(ctx context.Context, log events.Sink, videoFile string, s Stream) (string, error) {
	if err := lookTool("ffmpeg"); err != nil {
		return "", err
	}
	outPath := OutputPath(videoFile, s)
	log.Log(fmt.Sprintf("Extracting stream 0:%d (%s / %s) → %s", s.Index, s.Codec, s.Language, outPath))

	args := []string{"-y", "-i", videoFile, "-map", fmt.Sprintf("0:%d", s.Index)}
	args = append(args, codecArgs(s.Codec)...)
	args = append(args, outPath)

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	platform.HideConsole(cmd)
	cmd.Stderr = &errorLineWriter{log: log}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("ffmpeg failed: %w", err)
	}
	return outPath, nil
}

// errorLineWriter forwards ffmpeg stderr lines that look like errors as warnings.
type errorLineWriter struct {
	log events.Sink
	buf strings.Builder
}

func (w *errorLineWriter) Write(p []byte) (int, error) {
	w.buf.Write(p)
	s := w.buf.String()
	for {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(s[:i], "\r")
		lower := strings.ToLower(line)
		if strings.Contains(lower, "error") || strings.Contains(lower, "invalid") || strings.Contains(lower, "failed") {
			w.log.Warn("[ffmpeg] " + line)
		}
		s = s[i+1:]
	}
	w.buf.Reset()
	w.buf.WriteString(s)
	return len(p), nil
}
