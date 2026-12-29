package video_api

import (
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
)

func TestLiveAnalysisRevision(t *testing.T) {
	before := db.GetLiveAnalysisProgressRow{IngestOpen: true, Playable: 1200, TranscriptRev: 101, SpeakerRev: 8, Coverage: []byte("[[0, 1150]]")}
	next := before
	next.TranscriptRev++
	next.Coverage = []byte("[[0,1180]]")
	if liveTailStart(&before, &next) != 1120 {
		t.Fatal("should request a small overlap on append")
	}
	if liveTailStart(nil, &next) != 0 {
		t.Fatal("reconnect should reload the index")
	}
	if !strings.Contains(liveRevElement(&before, &next), `data-previous-rev="101-8-true"`) {
		t.Fatal("missing previous revision")
	}
	next.SpeakerRev++
	if liveTailStart(&before, &next) != 0 {
		t.Fatal("speaker change must refresh historical cues")
	}
	next.SpeakerRev = before.SpeakerRev
	next.Coverage = []byte("[[0,1150],[1160,1180]]")
	if liveTailStart(&before, &next) != 0 || !strings.Contains(liveProgress(&next).CoveredLabel, "gaps") {
		t.Fatal("gap marked as continuous")
	}
	next.SpeakerCoverage = []byte("[[0,600]]")
	next.VideoPath = "/local/a.ts"
	next.SpeakerSource = diarize.LiveFingerprint("other.ts")
	if !strings.Contains(liveProgress(&next).Speakers, "Waiting") {
		t.Fatal("accepted stale speaker coverage")
	}
	next.SpeakerSource = diarize.LiveFingerprint(next.VideoPath)
	if !strings.Contains(liveProgress(&next).Speakers, "Through") {
		t.Fatal("missing verified coverage")
	}
}
