package subs

import (
	"fmt"
	"strconv"
	"strings"
)

// vttTSToSRT converts "MM:SS.mmm" or "HH:MM:SS.mmm [cue settings]" to "HH:MM:SS,mmm".
func vttTSToSRT(ts string) string {
	ts = strings.TrimSpace(ts)
	if i := strings.IndexAny(ts, " \t"); i >= 0 {
		ts = ts[:i] // drop cue settings like "align:start"
	}
	ts = strings.ReplaceAll(ts, ".", ",")
	if strings.Count(ts, ":") == 1 {
		ts = "00:" + ts
	}
	return ts
}

// isVTTKeyword reports whether the first line of a block starts with kw as a whole word,
// so a cue id such as "note-1" is not mistaken for a NOTE block.
func isVTTKeyword(first, kw string) bool {
	if len(first) < len(kw) || !strings.EqualFold(first[:len(kw)], kw) {
		return false
	}
	return len(first) == len(kw) || first[len(kw)] == ' ' || first[len(kw)] == '\t'
}

// ParseVTT converts WebVTT cues to SRT blocks, renumbering from 1.
// Header, NOTE, STYLE and REGION blocks and empty cues are skipped.
func ParseVTT(content string) ([]Block, error) {
	var blocks []Block
	n := 1
	for _, lines := range splitGroups(content) {
		first := strings.TrimSpace(lines[0])
		if isVTTKeyword(first, "WEBVTT") || isVTTKeyword(first, "NOTE") ||
			isVTTKeyword(first, "STYLE") || isVTTKeyword(first, "REGION") {
			continue
		}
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
		text := strings.TrimRight(strings.Join(lines[tsIdx+1:], "\n"), " \t")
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
