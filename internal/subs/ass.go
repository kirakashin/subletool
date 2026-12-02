package subs

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// reASSTag matches ASS/SSA override blocks like {\an8} or {\b1\i0}.
var reASSTag = regexp.MustCompile(`\{[^}]*\}`)

// assTSToSRT converts an ASS timestamp (H:MM:SS.cc) to SRT format (HH:MM:SS,mmm).
func assTSToSRT(ts string) string {
	ts = strings.TrimSpace(ts)
	if dot := strings.LastIndex(ts, "."); dot >= 0 {
		ts = ts[:dot] + "," + ts[dot+1:] + "0" // centiseconds → milliseconds: "45" → "450"
	}
	if strings.Count(ts, ":") == 1 {
		ts = "0:" + ts
	}
	parts := strings.SplitN(ts, ":", 3)
	if len(parts) == 3 {
		ts = fmt.Sprintf("%02s:%02s:%s", parts[0], parts[1], parts[2])
	}
	return ts
}

// ParseASS converts the Dialogue lines of an ASS/SSA [Events] section to SRT blocks.
// Override tags are stripped, \N and \n become newlines, empty lines are skipped.
func ParseASS(content string) ([]Block, error) {
	lines := strings.Split(normalizeNewlines(content), "\n")

	eventsIdx := -1
	for i, l := range lines {
		if strings.TrimSpace(strings.ToLower(l)) == "[events]" {
			eventsIdx = i
			break
		}
	}
	if eventsIdx < 0 {
		return nil, fmt.Errorf("no [Events] section found in ASS file")
	}

	startCol, endCol, textCol := -1, -1, -1
	for i := eventsIdx + 1; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		if strings.HasPrefix(strings.ToLower(l), "format:") {
			for j, c := range strings.Split(l[len("format:"):], ",") {
				switch strings.TrimSpace(strings.ToLower(c)) {
				case "start":
					startCol = j
				case "end":
					endCol = j
				case "text":
					textCol = j
				}
			}
			break
		}
	}
	if startCol < 0 || endCol < 0 || textCol < 0 {
		return nil, fmt.Errorf("ASS Format: line missing Start, End, or Text column")
	}

	var blocks []Block
	n := 1
	for _, l := range lines[eventsIdx+1:] {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(strings.ToLower(l), "dialogue:") {
			continue
		}
		// Text is the last column and may itself contain commas.
		fields := strings.SplitN(l[len("dialogue:"):], ",", textCol+1)
		if len(fields) < textCol+1 {
			continue
		}
		text := strings.TrimSpace(fields[textCol])
		text = reASSTag.ReplaceAllString(text, "")
		text = strings.ReplaceAll(text, `\N`, "\n")
		text = strings.ReplaceAll(text, `\n`, "\n")
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		blocks = append(blocks, Block{
			Number: strconv.Itoa(n),
			Time:   assTSToSRT(fields[startCol]) + " --> " + assTSToSRT(fields[endCol]),
			Text:   text,
		})
		n++
	}
	if len(blocks) == 0 {
		return nil, fmt.Errorf("no Dialogue lines found in ASS file")
	}
	return blocks, nil
}
