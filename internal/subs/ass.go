package subs

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	// reASSTag matches ASS/SSA override blocks like {\an8} or {\b1\i0}.
	reASSTag = regexp.MustCompile(`\{[^}]*\}`)
	// reASSDrawing matches an override block that switches on vector drawing mode ({\p1}).
	reASSDrawing = regexp.MustCompile(`\{[^}]*\\p[1-9][^}]*\}`)
)

// parseASSTime converts an ASS timestamp (H:MM:SS.f, fraction of any length) to
// SRT format (HH:MM:SS,mmm) and milliseconds since the start.
func parseASSTime(ts string) (srt string, ms int) {
	ts = strings.TrimSpace(ts)
	frac := ""
	if dot := strings.LastIndex(ts, "."); dot >= 0 {
		ts, frac = ts[:dot], ts[dot+1:]
	}
	frac = (frac + "000")[:3] // "5" → "500", "05" → "050", "1234" → "123"
	parts := strings.Split(ts, ":")
	for len(parts) < 3 {
		parts = append([]string{"0"}, parts...)
	}
	h, _ := strconv.Atoi(parts[len(parts)-3])
	m, _ := strconv.Atoi(parts[len(parts)-2])
	s, _ := strconv.Atoi(parts[len(parts)-1])
	f, _ := strconv.Atoi(frac)
	ms = ((h*60+m)*60+s)*1000 + f
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, f), ms
}

func assTSToSRT(ts string) string {
	s, _ := parseASSTime(ts)
	return s
}

// ParseASS converts the Dialogue lines of an ASS/SSA [Events] section to SRT blocks,
// sorted by start time. Override tags are stripped, \N and \n become newlines, \h a space;
// drawing lines and empty lines are skipped.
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

	type cue struct {
		start int
		block Block
	}
	var cues []cue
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
		if reASSDrawing.MatchString(text) {
			continue
		}
		text = reASSTag.ReplaceAllString(text, "")
		text = strings.ReplaceAll(text, `\N`, "\n")
		text = strings.ReplaceAll(text, `\n`, "\n")
		text = strings.ReplaceAll(text, `\h`, " ")
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		startSRT, startMs := parseASSTime(fields[startCol])
		endSRT, _ := parseASSTime(fields[endCol])
		cues = append(cues, cue{startMs, Block{Time: startSRT + " --> " + endSRT, Text: text}})
	}
	if len(cues) == 0 {
		return nil, fmt.Errorf("no Dialogue lines found in ASS file")
	}
	sort.SliceStable(cues, func(i, j int) bool { return cues[i].start < cues[j].start })
	blocks := make([]Block, len(cues))
	for i, c := range cues {
		c.block.Number = strconv.Itoa(i + 1)
		blocks[i] = c.block
	}
	return blocks, nil
}
