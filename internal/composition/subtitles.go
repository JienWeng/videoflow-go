package composition

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

func formatSubTime(seconds float64, sep string) string {
	if seconds < 0 {
		seconds = 0
	}
	ms := int64(math.Round(seconds * 1000))
	h := ms / 3_600_000
	ms %= 3_600_000
	m := ms / 60_000
	ms %= 60_000
	s := ms / 1000
	rem := ms % 1000
	return fmt.Sprintf("%02d:%02d:%02d%s%03d", h, m, s, sep, rem)
}

func parseSubTime(token string) (float64, error) {
	token = strings.TrimSpace(token)
	token = strings.ReplaceAll(token, ",", ".")
	parts := strings.Split(token, ":")
	if len(parts) != 2 && len(parts) != 3 {
		return 0, fmt.Errorf("invalid subtitle timestamp %q", token)
	}
	var h, m int
	var s float64
	var err error
	if len(parts) == 3 {
		h, err = strconv.Atoi(parts[0])
		if err != nil || h < 0 {
			return 0, fmt.Errorf("invalid subtitle hours in %q", token)
		}
		m, err = strconv.Atoi(parts[1])
		if err != nil || m < 0 || m >= 60 {
			return 0, fmt.Errorf("invalid subtitle minutes in %q", token)
		}
		s, err = strconv.ParseFloat(parts[2], 64)
	} else {
		m, err = strconv.Atoi(parts[0])
		if err != nil || m < 0 {
			return 0, fmt.Errorf("invalid subtitle minutes in %q", token)
		}
		s, err = strconv.ParseFloat(parts[1], 64)
	}
	if err != nil || math.IsNaN(s) || math.IsInf(s, 0) || s < 0 || s >= 60 {
		return 0, fmt.Errorf("invalid subtitle seconds in %q", token)
	}
	return math.Round((float64(h*3600+m*60)+s)*1000) / 1000, nil
}

// ExportSRT serializes caption cues in SubRip (.srt) format ordered by start time.
func ExportSRT(cues []Cue) string {
	sorted := append([]Cue{}, cues...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })
	var b strings.Builder
	idx := 0
	for _, c := range sorted {
		text := strings.TrimSpace(c.Text)
		if text == "" || c.End <= c.Start {
			continue
		}
		idx++
		fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n\n", idx, formatSubTime(c.Start, ","), formatSubTime(c.End, ","), text)
	}
	return b.String()
}

// ExportVTT serializes caption cues in WebVTT (.vtt) format ordered by start time.
func ExportVTT(cues []Cue) string {
	sorted := append([]Cue{}, cues...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })
	var b strings.Builder
	b.WriteString("WEBVTT\n\n")
	for _, c := range sorted {
		text := strings.TrimSpace(c.Text)
		if text == "" || c.End <= c.Start {
			continue
		}
		fmt.Fprintf(&b, "%s --> %s\n%s\n\n", formatSubTime(c.Start, "."), formatSubTime(c.End, "."), text)
	}
	return b.String()
}

// ParseSRTOrVTT parses SRT or WebVTT subtitle content into validated composition Cues.
func ParseSRTOrVTT(data string) ([]Cue, error) {
	cleaned := strings.TrimPrefix(data, "\uFEFF")
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "\n")
	if strings.TrimSpace(cleaned) == "" {
		return nil, fmt.Errorf("subtitle text is empty")
	}

	blocks := strings.Split(cleaned, "\n\n")
	cues := make([]Cue, 0, len(blocks))
	for _, rawBlock := range blocks {
		rawLines := strings.Split(strings.TrimSpace(rawBlock), "\n")
		if len(rawLines) == 0 {
			continue
		}
		first := strings.TrimSpace(rawLines[0])
		if first == "" || strings.HasPrefix(first, "WEBVTT") || strings.HasPrefix(first, "NOTE") || strings.HasPrefix(first, "STYLE") || strings.HasPrefix(first, "REGION") {
			continue
		}
		arrowIdx := -1
		for i, line := range rawLines {
			if strings.Contains(line, "-->") {
				arrowIdx = i
				break
			}
		}
		if arrowIdx < 0 {
			continue
		}
		timingLine := rawLines[arrowIdx]
		halves := strings.SplitN(timingLine, "-->", 2)
		if len(halves) != 2 {
			return nil, fmt.Errorf("invalid cue timing line %q", timingLine)
		}
		start, err := parseSubTime(halves[0])
		if err != nil {
			return nil, err
		}
		endFields := strings.Fields(strings.TrimSpace(halves[1]))
		if len(endFields) == 0 {
			return nil, fmt.Errorf("missing cue end timestamp in %q", timingLine)
		}
		end, err := parseSubTime(endFields[0])
		if err != nil {
			return nil, err
		}
		if end <= start {
			return nil, fmt.Errorf("cue end %.3fs must be after start %.3fs", end, start)
		}
		textLines := make([]string, 0, len(rawLines)-arrowIdx-1)
		for _, line := range rawLines[arrowIdx+1:] {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				textLines = append(textLines, trimmed)
			}
		}
		text := strings.Join(textLines, "\n")
		if text == "" {
			continue
		}
		cues = append(cues, Cue{
			ID:     fmt.Sprintf("cap-import-%d", len(cues)+1),
			Start:  start,
			End:    end,
			Text:   text,
			Timing: "imported",
		})
	}
	if len(cues) == 0 {
		return nil, fmt.Errorf("no valid subtitle cues found in SRT/VTT input")
	}
	return cues, nil
}
