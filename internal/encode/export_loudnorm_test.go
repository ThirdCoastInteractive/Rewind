package encode

import (
	"strings"
	"testing"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestExportAudioNormalizationPrecedesOutputFormat(t *testing.T) {
	filters := ffmpeg.FinalExportAudioFilters([]string{"volume=2", "loudnorm=I=-12:TP=-1.5:LRA=11", "afade=t=in:st=0:d=1"})
	if len(filters) != 4 || filters[len(filters)-2] != ffmpeg.ExportLoudnormFilter || filters[len(filters)-1] != ffmpeg.ExportAudioFormatFilter {
		t.Fatalf("final export filters = %v", filters)
	}
	if strings.Contains(strings.Join(filters[:len(filters)-2], ","), "loudnorm") {
		t.Fatalf("legacy per-source loudnorm remains: %v", filters)
	}
}
