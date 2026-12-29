package thumbs

import (
	"testing"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

func TestScoreCandidateRisesWithSignals(t *testing.T) {
	base := thumbtmpl.FrameCandidate{Sharpness: 0.2, Intensity: 0.2, Box: [4]float64{0, 0, 20, 20}}
	want := thumbtmpl.SubjectRequest{}
	s0 := ScoreCandidate(base, want)
	sharper := base
	sharper.Sharpness = 0.8
	hotter := base
	hotter.Intensity = 0.8
	bigger := base
	bigger.Box = [4]float64{0, 0, 80, 80}
	if ScoreCandidate(sharper, want) <= s0 || ScoreCandidate(hotter, want) <= s0 || ScoreCandidate(bigger, want) <= s0 {
		t.Fatalf("score did not rise: base %v sharp %v hot %v big %v", s0, ScoreCandidate(sharper, want), ScoreCandidate(hotter, want), ScoreCandidate(bigger, want))
	}
	closed := 0.1
	open := 0.9
	shut := base
	shut.EyesOpen = &closed
	wide := base
	wide.EyesOpen = &open
	if ScoreCandidate(shut, want) >= ScoreCandidate(wide, want) {
		t.Fatal("closed eyes were not penalized")
	}
	if ScoreCandidate(base, want) != ScoreCandidate(wide, want) {
		t.Fatal("nil eyes were penalized")
	}
	matched := base
	matched.Sharpness = 0
	matched.Emotion = "laugh"
	if ScoreCandidate(matched, thumbtmpl.SubjectRequest{Emotion: "laugh"}) <= ScoreCandidate(sharper, thumbtmpl.SubjectRequest{Emotion: "laugh"}) {
		t.Fatal("matching emotion was not preferred")
	}
}

func TestPickCandidatesExtreme(t *testing.T) {
	cands := []thumbtmpl.FrameCandidate{
		{PersonID: "calm", Intensity: 0.2, Emotion: "shock", Sharpness: 1, Box: [4]float64{0, 0, 200, 200}},
		{PersonID: "mid", Intensity: 0.5, Emotion: "shock", Sharpness: 1, Box: [4]float64{0, 0, 180, 180}},
		{PersonID: "peak", Intensity: 0.9, Sharpness: 0.1, Box: [4]float64{0, 0, 12, 12}},
	}
	got, _ := PickCandidates(cands, thumbtmpl.SubjectRequest{Kind: thumbtmpl.RequestExtreme, Emotion: "shock"}, 0)
	if len(got) != 1 || got[0].PersonID != "peak" {
		t.Fatalf("extreme = %+v", got)
	}
}

func TestPickCandidatesTwoPeople(t *testing.T) {
	cands := []thumbtmpl.FrameCandidate{
		{PersonID: "a", Sharpness: 0.3, Box: [4]float64{0, 0, 40, 40}},
		{PersonID: "a", Sharpness: 0.9, Box: [4]float64{0, 0, 40, 40}},
		{PersonID: "b", Sharpness: 0.5, Box: [4]float64{0, 0, 40, 40}},
		{PersonID: "c", Sharpness: 0.2, Box: [4]float64{0, 0, 40, 40}},
	}
	got, _ := PickCandidates(cands, thumbtmpl.SubjectRequest{Kind: thumbtmpl.RequestTwoPeople}, 5)
	if len(got) != 2 || got[0].PersonID != "a" || got[1].PersonID != "b" || got[0].Sharpness != 0.9 {
		t.Fatalf("two people = %+v", got)
	}
	one, _ := PickCandidates(cands, thumbtmpl.SubjectRequest{Kind: thumbtmpl.RequestTwoPeople}, 1)
	if len(one) != 1 || one[0].PersonID != "a" {
		t.Fatalf("capped pair = %+v", one)
	}
	pair, _ := PickCandidates(cands, thumbtmpl.SubjectRequest{Kind: thumbtmpl.RequestTwoPeople}, 0)
	if len(pair) != 2 || pair[0].PersonID == pair[1].PersonID {
		t.Fatalf("default pair = %+v", pair)
	}
}

func TestPickCandidatesSpeaker(t *testing.T) {
	cands := []thumbtmpl.FrameCandidate{
		{Speaker: "host", PersonID: "h"},
		{Speaker: "guest", PersonID: "g1"},
		{Speaker: "host", PersonID: "h2"},
		{Speaker: "guest", PersonID: "g2", Sharpness: 0.4},
	}
	got, _ := PickCandidates(cands, thumbtmpl.SubjectRequest{Kind: thumbtmpl.RequestSpeaker, Speaker: "guest"}, 5)
	if len(got) != 2 {
		t.Fatalf("guests = %+v", got)
	}
	for _, c := range got {
		if c.Speaker != "guest" {
			t.Fatalf("kept %q", c.Speaker)
		}
	}
	miss, warns := PickCandidates(cands, thumbtmpl.SubjectRequest{Kind: thumbtmpl.RequestSpeaker, Speaker: "nobody"}, 5)
	if len(miss) != 0 || len(warns) != 0 {
		t.Fatalf("speaker miss = %+v warnings %+v", miss, warns)
	}
	people, _ := PickCandidates(cands, thumbtmpl.SubjectRequest{Kind: thumbtmpl.RequestPerson, PersonID: "g2"}, 5)
	if len(people) != 1 || people[0].PersonID != "g2" {
		t.Fatalf("person = %+v", people)
	}
}

func TestPickCandidatesEmotionMissing(t *testing.T) {
	cands := []thumbtmpl.FrameCandidate{
		{PersonID: "1", Speaker: "a"},
		{PersonID: "2", Speaker: "b"},
		{PersonID: "3", Speaker: "a"},
	}
	_, warns := PickCandidates(cands, thumbtmpl.SubjectRequest{Kind: thumbtmpl.RequestAny}, 3)
	if len(warns) != 1 || warns[0].Code != thumbtmpl.WarnEmotionMissing {
		t.Fatalf("warnings = %+v", warns)
	}
	labeled := append([]thumbtmpl.FrameCandidate(nil), cands...)
	labeled[1].Emotion = "laugh"
	_, warns = PickCandidates(labeled, thumbtmpl.SubjectRequest{Kind: thumbtmpl.RequestAny}, 3)
	if len(warns) != 0 {
		t.Fatalf("labeled warnings = %+v", warns)
	}
}

func TestPickCandidatesEyesOpen(t *testing.T) {
	closed := 0.1
	open := 0.9
	base := thumbtmpl.FrameCandidate{Sharpness: 0.4, Intensity: 0.4, Box: [4]float64{1, 2, 30, 40}, SourceW: 320, SourceH: 180}
	shut := base
	shut.PersonID = "shut"
	shut.EyesOpen = &closed
	wide := base
	wide.PersonID = "open"
	wide.EyesOpen = &open
	got, _ := PickCandidates([]thumbtmpl.FrameCandidate{shut, wide}, thumbtmpl.SubjectRequest{Kind: thumbtmpl.RequestAny}, 2)
	if len(got) != 2 || got[0].PersonID != "open" || got[1].PersonID != "shut" {
		t.Fatalf("eyes order = %+v", got)
	}
}
