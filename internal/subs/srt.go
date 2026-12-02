// Package subs parses subtitle formats into SRT blocks and names output files.
package subs

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Block is one SRT cue.
type Block struct {
	Number string
	Time   string
	Text   string
}

var reBlankLines = regexp.MustCompile(`\n{2,}`)

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// ParseSRT splits SRT content into blocks. Line endings are normalised to \n.
func ParseSRT(content string) ([]Block, error) {
	parts := reBlankLines.Split(strings.TrimSpace(normalizeNewlines(content)), -1)
	var blocks []Block
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lines := strings.Split(part, "\n")
		if len(lines) < 3 {
			return nil, fmt.Errorf("invalid SRT block (too few lines): %q", part)
		}
		blocks = append(blocks, Block{
			Number: strings.TrimSpace(lines[0]),
			Time:   strings.TrimSpace(lines[1]),
			Text:   strings.TrimRight(strings.Join(lines[2:], "\n"), "\n"),
		})
	}
	return blocks, nil
}

// JoinSRT renders blocks as SRT with \r\n line endings and a trailing newline.
func JoinSRT(blocks []Block) string {
	parts := make([]string, len(blocks))
	for i, b := range blocks {
		parts[i] = b.Number + "\r\n" + b.Time + "\r\n" + b.Text
	}
	return strings.Join(parts, "\r\n\r\n") + "\r\n"
}

// Parse picks the parser by file extension: .vtt, .ass/.ssa, anything else as SRT.
// A leading UTF-8 BOM is stripped.
func Parse(path string, content []byte) ([]Block, error) {
	s := strings.TrimPrefix(string(content), "\xEF\xBB\xBF")
	switch strings.ToLower(filepath.Ext(path)) {
	case ".vtt":
		b, err := ParseVTT(s)
		if err != nil {
			return nil, fmt.Errorf("parse VTT: %w", err)
		}
		return b, nil
	case ".ass", ".ssa":
		b, err := ParseASS(s)
		if err != nil {
			return nil, fmt.Errorf("parse ASS: %w", err)
		}
		return b, nil
	default:
		b, err := ParseSRT(s)
		if err != nil {
			return nil, fmt.Errorf("parse SRT: %w", err)
		}
		return b, nil
	}
}

// Validate checks that a translation kept block count, numbers and timestamps.
func Validate(source, translated []Block) error {
	if len(source) != len(translated) {
		return fmt.Errorf("block count mismatch: want %d got %d", len(source), len(translated))
	}
	for i := range source {
		if source[i].Number != translated[i].Number {
			return fmt.Errorf("block[%d] number: want %q got %q", i, source[i].Number, translated[i].Number)
		}
		if strings.TrimSpace(source[i].Time) != strings.TrimSpace(translated[i].Time) {
			return fmt.Errorf("block[%d] time: want %q got %q", i, source[i].Time, translated[i].Time)
		}
	}
	return nil
}
