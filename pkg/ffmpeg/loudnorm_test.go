package ffmpeg

import (
	"reflect"
	"testing"
)

func TestFinalExportAudioFiltersReplacePerSourceNormalization(t *testing.T) {
	got := FinalExportAudioFilters([]string{"volume=2", "loudnorm=I=-12:TP=-1.5:LRA=11", "afade=t=in:st=0:d=1"})
	want := []string{"volume=2", "afade=t=in:st=0:d=1", ExportLoudnormFilter, ExportAudioFormatFilter}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filters=%v want=%v", got, want)
	}
}
