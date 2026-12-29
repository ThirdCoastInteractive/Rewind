package ffmpeg

import (
	"strings"
	"testing"
	"time"
)

func TestFinalExportAudioNormalizationIsFixedAndLast(t *testing.T) {
	got := FinalExportAudioFilters([]string{"volume=2", "loudnorm=I=-12:TP=-1.5:LRA=11", "afade=t=in:st=0:d=1"})
	want := []string{"volume=2", "afade=t=in:st=0:d=1", ExportLoudnormFilter, ExportAudioFormatFilter}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("filters=%v want=%v", got, want)
	}
}

func TestStitchNormalizesAfterCensorMixOnce(t *testing.T) {
	seg := Segment{Type: SegmentClip, Input: "in.mp4", Duration: 2 * time.Second, HasAudio: true, AudioFilters: []string{"loudnorm=I=-12", "volume=2"}, CensorBed: "bed.wav", CensorEnable: `between(t\,0\,1)`}
	args := strings.Join(StitchCommandFPSStrict([]Segment{seg}, nil, "out.mp4", nil, nil, 1920, 1080, 30).Build(), " ")
	if strings.Count(args, "loudnorm=") != 1 {
		t.Fatalf("expected one normalization in final export graph: %s", args)
	}
	if !strings.Contains(args, "amix=inputs=2") || !strings.Contains(args, ExportLoudnormFilter) {
		t.Fatalf("normalization should be fixed and follow final censor mix: %s", args)
	}
}
