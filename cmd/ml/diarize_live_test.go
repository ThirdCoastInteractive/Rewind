package main

import (
	"encoding/json"
	"fmt"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
)

func TestLivePooledSpeechForcesGlobalArchivePass(t *testing.T) {
	turns := []diarize.Turn{{Start: 0, End: 100, Speaker: "speaker_0"}, {Start: 100, End: 110, Speaker: "speaker_19", Pooled: true}}
	data, _ := json.Marshal(turns)
	if !reusableLiveSpeakers(data) {
		t.Fatal("brief background speech should allow continuation")
	}
	turns[1].End = 140
	data, _ = json.Marshal(turns)
	if reusableLiveSpeakers(data) {
		t.Fatal("excess pooled speech needs a global archive pass")
	}
	turns = turns[:0]
	for n := 0; n < 19; n++ {
		turns = append(turns, diarize.Turn{Start: float64(n), End: float64(n + 1), Speaker: fmt.Sprintf("speaker_%d", n)})
	}
	data, _ = json.Marshal(turns)
	if reusableLiveSpeakers(data) {
		t.Fatal("all live slots are in use")
	}
}

func TestLiveSpeakerBoundsCheckSourceAndCompletion(t *testing.T) {
	path := "/downloads/video.live-job.ts"
	through := 300.0
	v := &db.Video{VideoPath: &path, IngestOpen: true, PlayableThrough: &through}
	source := diarize.LiveFingerprint(path)
	input := diarize.LiveInput(source, 150, 300)
	if a, b, ok := liveSpeakerBounds(v, input); !ok || a != 150 || b != 300 {
		t.Fatalf("got %v %v %t", a, b, ok)
	}
	for _, bad := range []string{
		input + "more", diarize.LiveInput(source, 1, 151), diarize.LiveInput(source, 0, 300), diarize.LiveInput(source, 300, 450),
		diarize.LiveInput(diarize.LiveFingerprint("/downloads/video.live-other.ts"), 150, 300),
	} {
		if _, _, ok := liveSpeakerBounds(v, bad); ok {
			t.Fatalf("accepted stale or incomplete job %s", bad)
		}
	}
	v.IngestOpen = false
	if _, _, ok := liveSpeakerBounds(v, input); ok {
		t.Fatal("live result could replace archive")
	}
}

func TestArchiveSpeakerGapFillsTailAndHoles(t *testing.T) {
	for _, tc := range []struct {
		coverage             [][2]float64
		duration, start, end float64
	}{
		{[][2]float64{{44100, 47550}}, 47622, 47550, 47622},
		{[][2]float64{{44100, 47622}}, 47622, 43500, 44100},
		{[][2]float64{{0, 175}, {300, 47622}}, 47622, 175, 300},
		{[][2]float64{{0, 47622}}, 47622, 0, 0},
		{[][2]float64{{0, 47622}}, 47621, 0, 0},
	} {
		a, b := archiveSpeakerGap(tc.coverage, tc.duration)
		if a != tc.start || b != tc.end {
			t.Fatalf("coverage %#v: got [%.0f,%.0f), want [%.0f,%.0f)", tc.coverage, a, b, tc.start, tc.end)
		}
	}
}
