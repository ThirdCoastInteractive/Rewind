package main

import (
	"encoding/json"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestContextBatchOrdinal(t *testing.T) {
	if got := contextBatchOrdinal(0, 0, false); got != 0 {
		t.Fatalf("chunk 0 parent 0 = %d, want 0", got)
	}
	if got := contextBatchOrdinal(0, 3, false); got != 3 {
		t.Fatalf("chunk 0 parent 3 = %d, want 3", got)
	}
	if got := contextBatchOrdinal(2, 4, false); got != 2004 {
		t.Fatalf("chunk 2 parent 4 = %d, want 2004", got)
	}
	if got := contextBatchOrdinal(0, 0, true); got != 500 {
		t.Fatalf("chunk 0 short 0 = %d, want 500", got)
	}
	if got := contextBatchOrdinal(1, 7, true); got != 1507 {
		t.Fatalf("chunk 1 short 7 = %d, want 1507", got)
	}
	if got := contextBatchOrdinal(0, 3, true); got == 10003 {
		t.Fatalf("short ordinal %d used the final pass band", got)
	}
	for chunk := 0; chunk < 8; chunk++ {
		for index := 0; index < 20; index++ {
			parent := contextBatchOrdinal(chunk, index, false)
			short := contextBatchOrdinal(chunk, index, true)
			if parent != int32(chunk*1000+index) {
				t.Fatalf("parent ordinal %d", parent)
			}
			if short != int32(chunk*1000+500+index) {
				t.Fatalf("short ordinal %d", short)
			}
			if short < int32(chunk*1000) || short >= int32((chunk+1)*1000) {
				t.Fatalf("short %d left chunk %d band", short, chunk)
			}
			if parent >= 10000 || short >= 10000 {
				t.Fatalf("ordinal parent %d short %d used the final pass band", parent, short)
			}
			if parent == short {
				t.Fatalf("parent and short share ordinal %d", parent)
			}
		}
	}
	if contextBatchOrdinal(1, 499, false) >= contextBatchOrdinal(1, 0, true) {
		t.Fatal("parent ordinals collided with the short band")
	}
}

func TestContextBatchTranscriptFinished(t *testing.T) {
	speech := mustBatchCues(t, []captions.Cue{{Start: 1, End: 4, Text: "hello there"}})
	long := float64(45*60 + 90)
	early := mustBatchCues(t, []captions.Cue{{Start: 0, End: 12, Text: "opening only"}})
	near := mustBatchCues(t, []captions.Cue{{Start: long - 30, End: long - 0.2, Text: "closing line"}})
	exact := mustBatchCues(t, []captions.Cue{{Start: long - 10, End: long - 1, Text: "end"}})
	silence := mustBatchCues(t, []captions.Cue{{Start: 0, End: 2, Text: "[no audio]"}})
	cases := []struct {
		name     string
		tr       *db.VideoTranscript
		duration float64
		finished bool
	}{
		{name: "nil transcript", duration: 30},
		{name: "zero duration", tr: &db.VideoTranscript{Text: "hello", Cues: speech}},
		{name: "short empty coverage", tr: &db.VideoTranscript{Text: "hello", Cues: speech}, duration: 30},
		{name: "exact long-file limit", tr: &db.VideoTranscript{Text: "hello", Cues: speech}, duration: 45 * 60},
		{name: "no speech", tr: &db.VideoTranscript{Text: "[no audio]", Cues: silence}, duration: 30},
		{name: "long without ending cue", tr: &db.VideoTranscript{Text: "hello", Cues: early}, duration: long},
		{name: "long with ending cue", tr: &db.VideoTranscript{Text: "hello", Cues: near}, duration: long},
		{name: "long cue one second before the end", tr: &db.VideoTranscript{Text: "hello", Cues: exact}, duration: long},
		{name: "legacy full cue union", tr: &db.VideoTranscript{Cues: mustBatchCues(t, []captions.Cue{{Start: 0, End: 95, Text: "conversation"}})}, duration: 100, finished: true},
		{name: "legacy partial overlapping cues", tr: &db.VideoTranscript{Cues: mustBatchCues(t, []captions.Cue{{Start: 0, End: 50, Text: "conversation"}, {Start: 20, End: 60, Text: "conversation"}})}, duration: 100},
		{name: "covered", tr: &db.VideoTranscript{Coverage: []byte(`[[0,100]]`)}, duration: 100, finished: true},
		{name: "covered to tolerance", tr: &db.VideoTranscript{Coverage: []byte(`[[0,99]]`)}, duration: 100, finished: true},
		{name: "gap", tr: &db.VideoTranscript{Text: "hello", Coverage: []byte(`[[0,40],[50,100]]`)}, duration: 100},
		{name: "one second gap", tr: &db.VideoTranscript{Coverage: []byte(`[[0,40],[41,100]]`)}, duration: 100, finished: true},
		{name: "invalid coverage", tr: &db.VideoTranscript{Text: "hello", Coverage: []byte(`{"start":0}`)}, duration: 30},
		{name: "empty array is empty coverage", tr: &db.VideoTranscript{Text: "hello", Cues: speech, Coverage: []byte(`[]`)}, duration: 30},
		{name: "json null coverage", tr: &db.VideoTranscript{Text: "hello", Cues: speech, Coverage: []byte(`null`)}, duration: 40},
		{name: "partial on a short video", tr: &db.VideoTranscript{Text: "hello", Cues: speech, Coverage: []byte(`[[0,10]]`)}, duration: 30},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := contextTranscriptFinished(tc.tr, tc.duration)
			if tc.finished {
				if err != nil {
					t.Fatalf("finished: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "waiting_assets") {
				t.Fatalf("err=%v, want waiting_assets", err)
			}
		})
	}
}

func mustBatchCues(t *testing.T, cues []captions.Cue) []byte {
	t.Helper()
	b, err := json.Marshal(cues)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
