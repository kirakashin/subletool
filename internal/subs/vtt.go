package subs

import (
	"fmt"
	"strconv"
	"strings"
)

// vttTSToSRT converts "MM:SS.mmm" or "HH:MM:SS.mmm [cue settings]" to "HH:MM:SS,mmm".
func vttTSToSRT(ts string) string {
	ts = strings.TrimSpace(ts)
	if i := strings.IndexByte(ts, ' '); i >= 0 {
		ts = ts[:i] // drop cue settings like "align:start"
	}
	ts = strings.ReplaceAll(ts, ".", ",")
	if strings.Count(ts, ":") == 1 {
		ts = "00:" + ts
	}
	return ts
}

// ParseVTT converts WebVTT cues to SRT blocks, renumbering from 1.
// Header, NOTE, STYLE and REGION blocks and empty cues are skipped.
func ParseVTT(content string) ([]Block, error) {
	parts := reBlankLines.Split(strings.TrimSpace(normalizeNewlines(content)), -1)
	var blocks []Block
	n := 1
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		upper := strings.ToUpper(part)
		if strings.HasPrefix(upper, "WEBVTT") || strings.HasPrefix(upper, "NOTE") ||
			strings.HasPrefix(upper, "STYLE") || strings.HasPrefix(upper, "REGION") {
			continue
		}
		lines := strings.Split(part, "\n")
		tsIdx := -1
		for i, l := range lines {
			if strings.Contains(l, "-->") {
				tsIdx = i
				break
			}
		}
		if tsIdx < 0 {
			continue
		}
		tsParts := strings.SplitN(lines[tsIdx], "-->", 2)
		text := strings.TrimRight(strings.Join(lines[tsIdx+1:], "\n"), "\n")
		if text == "" {
			continue
		}
		blocks = append(blocks, Block{
			Number: strconv.Itoa(n),
			Time:   vttTSToSRT(tsParts[0]) + " --> " + vttTSToSRT(tsParts[1]),
			Text:   text,
		})
		n++
	}
	if len(blocks) == 0 {
		return nil, fmt.Errorf("no cue blocks found in VTT")
	}
	return blocks, nil
}
