package templates

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/templates/components"
)

func TestAudioPersonLanesGroupCanonicalIdentityPreserveClusters(t *testing.T) {
	turns := []AudioSpeakerTurn{
		{Start: 1, End: 3, Speaker: "speaker_10", Identity: components.SpeakerBadge{PersonID: "08ba2b6d-d46a-407a-8062-afafd9309c0c"}},
		{Start: 10, End: 12, Speaker: "speaker_18", Identity: components.SpeakerBadge{PersonID: "08ba2b6d-d46a-407a-8062-afafd9309c0c"}},
		{Start: 20, End: 21, Speaker: "speaker_2", Identity: components.SpeakerBadge{PersonID: "another-person"}},
		{Start: 30, End: 31, Speaker: "speaker_3"},
		{Start: 40, End: 41, Speaker: "speaker_4"},
	}
	original := append([]AudioSpeakerTurn(nil), turns...)
	names := map[string]string{"speaker_10": "PPP", "speaker_18": "PPP", "speaker_2": "PPP", "speaker_3": "PPP", "speaker_4": "PPP"}
	lanes, _ := BuildAudioLanes(60, turns, names, nil, nil)
	if len(lanes) != 4 || lanes[0].Label != "PPP" || len(lanes[0].Segments) != 2 {
		t.Fatalf("canonical grouping failed: %+v", lanes)
	}
	for i, speaker := range []string{"speaker_10", "speaker_18"} {
		if lanes[0].Segments[i].Speaker != speaker || !strings.Contains(lanes[0].Segments[i].Title, speaker) || lanes[0].Segments[i].Start != turns[i].Start {
			t.Fatalf("source cluster or seek changed: %+v", lanes[0].Segments[i])
		}
	}
	if !reflect.DeepEqual(turns, original) {
		t.Fatal("visual grouping mutated raw turn evidence")
	}
	html := renderAudioAnalysis(t, AudioAnalysisView{VideoID: "kino", Duration: 60, Lanes: lanes})
	for _, want := range []string{`data-analysis-speaker="speaker_10"`, `data-analysis-speaker="speaker_18"`, `data-context-seek="10.000"`} {
		if !strings.Contains(html, want) {
			t.Fatalf("rendered mark lost source or seek %s", want)
		}
	}
}

func TestAudioPersonLanesRemainBoundedWithOriginalSeekSpeaker(t *testing.T) {
	turns := make([]AudioSpeakerTurn, 1000)
	for i := range turns {
		turns[i] = AudioSpeakerTurn{Start: float64(i) * 2, End: float64(i)*2 + 1, Speaker: fmt.Sprintf("speaker_%d", 10+i%2), Identity: components.SpeakerBadge{PersonID: "same-person"}}
	}
	lanes, _ := BuildAudioLanes(2000, turns, map[string]string{"speaker_10": "PPP", "speaker_11": "PPP"}, nil, nil)
	if len(lanes) != 1 || len(lanes[0].Segments) > maxLaneMarks {
		t.Fatalf("grouped row lost bound: %d lanes", len(lanes))
	}
	for _, mark := range lanes[0].Segments {
		found := false
		for _, turn := range turns {
			if turn.Speaker == mark.Speaker && mark.Start >= turn.Start && mark.Start < turn.End {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("binned seek %f no longer refers to original %s", mark.Start, mark.Speaker)
		}
	}
}
