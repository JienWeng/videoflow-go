package composition

import (
	"strings"
	"testing"
)

func TestExportAndParseSRTAndVTT(t *testing.T) {
	cues := []Cue{
		{ID: "c1", Start: 0.5, End: 2.25, Text: "First line"},
		{ID: "c2", Start: 3.125, End: 5.5, Text: "Second line\nsecond half"},
	}
	srt := ExportSRT(cues)
	if !strings.Contains(srt, "00:00:00,500 --> 00:00:02,250") || !strings.Contains(srt, "Second line") {
		t.Fatalf("unexpected SRT export: %s", srt)
	}
	vtt := ExportVTT(cues)
	if !strings.HasPrefix(vtt, "WEBVTT\n\n") || !strings.Contains(vtt, "00:00:03.125 --> 00:00:05.500") {
		t.Fatalf("unexpected VTT export: %s", vtt)
	}

	parsedSRT, err := ParseSRTOrVTT("\uFEFF" + srt)
	if err != nil || len(parsedSRT) != 2 {
		t.Fatalf("ParseSRTOrVTT(SRT) failed: %v %+v", err, parsedSRT)
	}
	if parsedSRT[0].Start != 0.5 || parsedSRT[0].End != 2.25 || parsedSRT[1].Text != "Second line\nsecond half" {
		t.Fatalf("unexpected parsed SRT cues: %+v", parsedSRT)
	}

	vttShort := "WEBVTT\n\nNOTE ignore me\n\n01:02.500 --> 01:05.000 align:middle\nHello short VTT\n"
	parsedVTT, err := ParseSRTOrVTT(vttShort)
	if err != nil || len(parsedVTT) != 1 || parsedVTT[0].Start != 62.5 || parsedVTT[0].End != 65 || parsedVTT[0].Text != "Hello short VTT" {
		t.Fatalf("ParseSRTOrVTT(VTT) failed: %v %+v", err, parsedVTT)
	}
}

func TestSubtitlesBlankLinesCueIDsAndSanitization(t *testing.T) {
	vtt := "WEBVTT\n   \nintro-cue\n00:00:00.500 --> 00:00:02.000\nLine A\n\t\n00:00:02.500 --> 00:00:04.000\nLine B\n"
	cues, err := ParseSRTOrVTT(vtt)
	if err != nil || len(cues) != 2 || cues[0].ID != "intro-cue" || cues[1].Text != "Line B" {
		t.Fatalf("ParseSRTOrVTT whitespace/cueID failed: err=%v cues=%+v", err, cues)
	}

	dirty := []Cue{{ID: "c1", Start: 0.5, End: 2.0, Text: "Hello\n\nworld --> next"}}
	srt := ExportSRT(dirty)
	if strings.Contains(srt, "world --> next") || strings.Contains(srt, "Hello\n\nworld") {
		t.Fatalf("ExportSRT did not sanitize blank lines/arrow: %q", srt)
	}
	roundTrip, err := ParseSRTOrVTT(ExportVTT(dirty))
	if err != nil || len(roundTrip) != 1 || !strings.Contains(roundTrip[0].Text, "-> next") {
		t.Fatalf("sanitized roundTrip failed: err=%v cues=%+v", err, roundTrip)
	}
}
