// Package subs parses subtitle formats into SRT blocks and names output files.
package subs

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Block is one SRT cue. Text is empty for a cue that has a number and timestamp only.
type Block struct {
	Number string `json:"number"`
	Time   string `json:"time"`
	Text   string `json:"text"`
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// splitGroups splits text into groups of consecutive non-blank lines.
// A line containing only whitespace counts as a separator.
func splitGroups(content string) [][]string {
	var groups [][]string
	var cur []string
	for _, l := range strings.Split(normalizeNewlines(content), "\n") {
		if strings.TrimSpace(l) == "" {
			if cur != nil {
				groups = append(groups, cur)
				cur = nil
			}
			continue
		}
		cur = append(cur, l)
	}
	if cur != nil {
		groups = append(groups, cur)
	}
	return groups
}

// ParseSRT splits SRT content into blocks. Line endings are normalised to \n.
// A block with a number and timestamp but no text is kept with empty Text.
func ParseSRT(content string) ([]Block, error) {
	var blocks []Block
	for _, lines := range splitGroups(content) {
		if len(lines) < 2 || !strings.Contains(lines[1], "-->") {
			return nil, fmt.Errorf("invalid SRT block: %q", strings.Join(lines, "\n"))
		}
		blocks = append(blocks, Block{
			Number: strings.TrimSpace(lines[0]),
			Time:   strings.TrimSpace(lines[1]),
			Text:   strings.TrimRight(strings.Join(lines[2:], "\n"), " \t"),
		})
	}
	return blocks, nil
}

// JoinSRT renders blocks as SRT with uniform \r\n line endings and a trailing newline.
func JoinSRT(blocks []Block) string {
	parts := make([]string, len(blocks))
	for i, b := range blocks {
		parts[i] = b.Number + "\r\n" + b.Time
		if b.Text != "" {
			parts[i] += "\r\n" + strings.ReplaceAll(b.Text, "\n", "\r\n")
		}
	}
	return strings.Join(parts, "\r\n\r\n") + "\r\n"
}

// Parse decodes content (UTF-8, UTF-16 with BOM, or legacy 8-bit; see Decode) and picks
// the parser by file extension: .vtt, .ass/.ssa, anything else as SRT.
// warning is non-empty when the text had to be re-encoded by guesswork.
func Parse(path string, content []byte) (blocks []Block, warning string, err error) {
	s, warning := Decode(content)
	switch strings.ToLower(filepath.Ext(path)) {
	case ".vtt":
		blocks, err = ParseVTT(s)
		if err != nil {
			err = fmt.Errorf("parse VTT: %w", err)
		}
	case ".ass", ".ssa":
		blocks, err = ParseASS(s)
		if err != nil {
			err = fmt.Errorf("parse ASS: %w", err)
		}
	default:
		blocks, err = ParseSRT(s)
		if err != nil {
			err = fmt.Errorf("parse SRT: %w", err)
		}
	}
	return blocks, warning, err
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
