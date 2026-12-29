package voicematch

import (
	"context"
	"math"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
)

func TestSelectedSoloFragments(t *testing.T) {
	turns := []analysistimeline.Turn{{Start: 0, End: 80, Speaker: "s"}}
	var spans []SampleSpan
	for i := 0; i < 24; i++ {
		start := float64(i * 3)
		spans = append(spans, SampleSpan{start, start + 1.75})
	}
	if got, err := measureSelection(turns, "s", spans, true); err != nil || got != 42 {
		t.Fatalf("fragments: %v %v", got, err)
	}
	for _, bad := range [][]SampleSpan{nil, spans[:20], append(spans, SampleSpan{72, 74}), append(spans, SampleSpan{70, 72})[1:], append(spans[1:], SampleSpan{72, 73.74})} {
		if _, err := measureSelection(turns, "s", bad, true); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	turns = append(turns, analysistimeline.Turn{Start: 30.3, End: 30.4, Speaker: "other"})
	if _, err := measureSelection(turns, "s", spans, true); err == nil {
		t.Fatal("accepted crosstalk")
	}
}

func TestVoiceprintCuratedIntervals(t *testing.T) {
	turns := []analysistimeline.Turn{
		{Start: 0, End: 62, Speaker: "s"},
		{Start: 32, End: 34, Speaker: "other"},
		{Start: 40, End: 41, Speaker: "s", Pooled: true},
		{Start: 63, End: 75, Speaker: "s"},
	}
	ok := []SampleSpan{{0, 8}, {8, 16}, {16, 24}, {24, 30}}
	if got, err := curatedSeconds(turns, "s", ok); err != nil || got != 30 {
		t.Fatalf("exact 30s failed: %v, %v", got, err)
	}
	for _, bad := range []SampleSpan{{29, 32}, {30, 32}, {30, 37}, {36, 45}, {38, 42}, {60, 64}, {74, 78}, {-4, 1}, {math.NaN(), 34}, {34, math.Inf(1)}} {
		if _, err := curatedSeconds(turns, "s", append(ok, bad)); err == nil {
			t.Errorf("accepted invalid interval %v", bad)
		}
	}
	for _, bad := range [][]SampleSpan{nil, {}, ok[:3], make([]SampleSpan, 17), {{8, 16}, {0, 8}, {16, 24}, {24, 32}}} {
		if _, err := curatedSeconds(turns, "s", bad); err == nil {
			t.Errorf("accepted invalid intervals %v", bad)
		}
	}
}

func TestResemblyzerGatesAreNotECAPA(t *testing.T) {
	if Model != "resemblyzer" || minimumSamples != 3 || minimumSpeechSeconds != 12 || minimumScore != 0.85 || minimumMargin != 0.10 {
		t.Fatalf("gates changed: model=%s samples=%d seconds=%v score=%v margin=%v", Model, minimumSamples, minimumSpeechSeconds, minimumScore, minimumMargin)
	}
	// 0.60 clears the spec's 0.55 ECAPA threshold and fails the live gate.
	if _, ok := chooseMatch([]candidateScore{{profileID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, score: 0.60}}); ok {
		t.Fatal("ECAPA-sized score matched")
	}
}

func TestDecideEnrollMinimumsHumanAndShow(t *testing.T) {
	base := EnrollFacts{PersonFound: true, VideoFound: true, TurnsAvailable: true, SpeakerFound: true, PersonID: "ppp", SampleCount: 3, SpeechSeconds: 12}
	status, err := DecideEnroll(base)
	if err != nil || status != StatusEnrolled {
		t.Fatalf("status=%s err=%v", status, err)
	}
	base.DryRun = true
	status, err = DecideEnroll(base)
	if err != nil || status != StatusWouldEnroll {
		t.Fatalf("dry status=%s err=%v", status, err)
	}
	short := base
	short.DryRun = false
	short.SpeechSeconds = 11.9
	status, err = DecideEnroll(short)
	if err != nil || status != StatusPartial {
		t.Fatalf("short seconds status=%s err=%v", status, err)
	}
	short.SpeechSeconds = 20
	short.SampleCount = 2
	status, err = DecideEnroll(short)
	if err != nil || status != StatusPartial {
		t.Fatalf("short samples status=%s err=%v", status, err)
	}
	replaced := base
	replaced.DryRun = false
	replaced.Manual = &ManualName{PersonID: "warski", Name: "Warski"}
	if _, err = DecideEnroll(replaced); err != ErrHumanLabel {
		t.Fatalf("replace err=%v", err)
	}
	same := replaced
	same.Manual = &ManualName{PersonID: "ppp", Name: "PPP"}
	if status, err = DecideEnroll(same); err != nil || status != StatusEnrolled {
		t.Fatalf("same person status=%s err=%v", status, err)
	}
	if _, err = DecideEnroll(EnrollFacts{ShowCreator: true, PersonID: "kino"}); err != ErrShowCreator {
		t.Fatalf("show err=%v", err)
	}
	if _, err = DecideEnroll(EnrollFacts{PersonID: "missing"}); err != ErrPersonNotFound {
		t.Fatalf("person err=%v", err)
	}
}

func TestDecideRelabelMarginCandidatesAndManual(t *testing.T) {
	ppp := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	warski := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	turns := []SpeechTurn{{Start: 1, End: 5, Speaker: "speaker_7"}}
	facts := RelabelFacts{
		VideoFound: true, PersonFound: true, SpeakerFound: true, EmbeddingReady: true,
		PersonID: idString(ppp), VideoID: "video-b", Speaker: "speaker_7", Turns: turns,
		Scores: []personScore{
			{personID: idString(ppp), name: "PPP", profileID: ppp, score: 0.91},
			{personID: idString(warski), name: "Warski", profileID: warski, score: 0.79},
		},
	}
	got, err := DecideRelabel(facts)
	if err != nil || got.Status != StatusRelabeled || !got.Stored || len(got.Turns) != 1 || got.Turns[0].Start != 1 || got.Score != 0.91 || got.Margin < minimumMargin {
		t.Fatalf("relabel=%+v err=%v", got, err)
	}
	facts.DryRun = true
	got, err = DecideRelabel(facts)
	if err != nil || got.Status != StatusWouldRelabel || got.Stored || len(got.Turns) != 1 {
		t.Fatalf("dry=%+v err=%v", got, err)
	}
	facts.DryRun = false
	facts.Scores[1].score = 0.82
	got, err = DecideRelabel(facts)
	if err != nil || got.Status != StatusAmbiguous || got.Stored || len(got.Turns) != 0 || len(got.Candidates) != 2 {
		t.Fatalf("ambiguous=%+v err=%v", got, err)
	}
	facts.Scores = []personScore{{personID: idString(ppp), name: "PPP", profileID: ppp, score: 0.60}}
	got, err = DecideRelabel(facts)
	if err != nil || got.Status != StatusUnmatched || len(got.Candidates) != 0 || got.Stored {
		t.Fatalf("weak=%+v err=%v", got, err)
	}
	facts.Manual = true
	facts.Scores = []personScore{{personID: idString(ppp), name: "PPP", profileID: ppp, score: 0.99}}
	got, err = DecideRelabel(facts)
	if err != nil || got.Status != StatusUnchanged || got.Reason != manualNameStays || len(got.Turns) != 0 || got.Stored {
		t.Fatalf("manual=%+v err=%v", got, err)
	}
	facts.Manual = false
	facts.SpeakerFound = false
	if _, err = DecideRelabel(facts); err != ErrNotFound {
		t.Fatalf("missing speaker err=%v", err)
	}
}

func TestDecideRelabelWithoutPersonRanksAllCandidatesAndAppliesOnlyClearWinner(t *testing.T) {
	ppp := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	warski := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	facts := RelabelFacts{VideoFound: true, SpeakerFound: true, EmbeddingReady: true, VideoID: "video-b", Speaker: "speaker_7", Turns: []SpeechTurn{{Start: 1, End: 5, Speaker: "speaker_7"}}, Scores: []personScore{
		{personID: idString(ppp), name: "PPP", profileID: ppp, score: 0.91},
		{personID: idString(warski), name: "Warski", profileID: warski, score: 0.79},
	}}
	result, err := DecideRelabel(facts)
	if err != nil || result.Status != StatusRelabeled || !result.Stored || !result.WouldLabel || result.PersonID != idString(ppp) || len(result.Candidates) != 2 || result.Candidates[0].Margin < minimumMargin {
		t.Fatalf("automatic relabel=%+v err=%v", result, err)
	}
	facts.DryRun = true
	result, err = DecideRelabel(facts)
	if err != nil || result.Status != StatusWouldRelabel || result.Stored || !result.WouldLabel || result.PersonID != idString(ppp) || len(result.Candidates) != 2 {
		t.Fatalf("automatic dry-run=%+v err=%v", result, err)
	}
	facts.DryRun = false
	facts.Scores[1].score = 0.89
	result, err = DecideRelabel(facts)
	if err != nil || result.Status != StatusAmbiguous || result.Stored || result.WouldLabel || len(result.Candidates) != 2 {
		t.Fatalf("ambiguous automatic relabel=%+v err=%v", result, err)
	}
	facts.Scores[0].score, facts.Scores[1].score = .92, .89
	facts.Scores[0].rejected = true
	result, err = DecideRelabel(facts)
	if err != nil || result.Status != StatusUnmatched || result.Stored || result.WouldLabel || len(result.Candidates) != 1 || result.Candidates[0].PersonID != idString(warski) {
		t.Fatalf("rejection promoted ambiguous runner-up: %+v err=%v", result, err)
	}
}

func TestMemoryEnrollKeepsOneProfileAndRefusesReplacement(t *testing.T) {
	ctx := context.Background()
	store := NewMemory()
	store.PutPerson("ppp", "PPP")
	store.PutPerson("warski", "Warski")
	store.PutShowCreator("kino")
	store.PutVideo("video-a", append(speechTurns("speaker_3", 3, 4), speechTurns("speaker_4", 3, 4)...), map[string]ManualName{
		"speaker_4": {PersonID: "warski", Name: "Warski"},
	})
	store.PutVideo("video-b", speechTurns("speaker_7", 3, 5), nil)
	store.PutVideo("video-short", speechTurns("speaker_3", 2, 10), nil)

	if _, err := store.Enroll(ctx, EnrollRequest{PersonID: "missing", VideoID: "video-a", Speaker: "speaker_3"}); err != ErrPersonNotFound {
		t.Fatalf("missing person %v", err)
	}
	if _, err := store.Enroll(ctx, EnrollRequest{PersonID: "kino", VideoID: "video-a", Speaker: "speaker_3"}); err != ErrShowCreator {
		t.Fatalf("show %v", err)
	}
	partial, err := store.Enroll(ctx, EnrollRequest{PersonID: "ppp", VideoID: "video-short", Speaker: "speaker_3"})
	if err != nil || partial.Status != StatusPartial || partial.SampleCount != 2 || partial.SpeechSeconds != 20 {
		t.Fatalf("partial=%+v err=%v", partial, err)
	}
	if _, err = store.Enroll(ctx, EnrollRequest{PersonID: "ppp", VideoID: "video-a", Speaker: "speaker_4"}); err != ErrHumanLabel {
		t.Fatalf("replace %v", err)
	}
	manual, ok := store.manualPerson("video-a", "speaker_4")
	if !ok || manual.PersonID != "warski" || manual.Name != "Warski" {
		t.Fatalf("manual changed %+v ok=%v", manual, ok)
	}
	dry, err := store.Enroll(ctx, EnrollRequest{PersonID: "ppp", VideoID: "video-a", Speaker: "speaker_3", DryRun: true})
	if err != nil || dry.Status != StatusWouldEnroll || dry.Version != 1 {
		t.Fatalf("dry=%+v err=%v", dry, err)
	}
	listed, err := store.List(ctx, "ppp")
	if err != nil || len(listed) != 0 {
		t.Fatalf("dry run wrote %+v err=%v", listed, err)
	}
	first, err := store.Enroll(ctx, EnrollRequest{PersonID: "ppp", VideoID: "video-a", Speaker: "speaker_3"})
	if err != nil || first.Status != StatusEnrolled || first.Version != 1 || first.VoiceprintID == "" || first.Model != Model {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	if first.MinimumSamples != minimumSamples || first.MinimumSpeechSeconds != minimumSpeechSeconds {
		t.Fatalf("minimums %+v", first)
	}
	second, err := store.Enroll(ctx, EnrollRequest{PersonID: "ppp", VideoID: "video-b", Speaker: "speaker_7"})
	if err != nil || second.VoiceprintID != first.VoiceprintID || second.Version != 2 {
		t.Fatalf("second=%+v first=%s err=%v", second, first.VoiceprintID, err)
	}
	again, err := store.Enroll(ctx, EnrollRequest{PersonID: "ppp", VideoID: "video-b", Speaker: "speaker_7"})
	if err != nil || again.Version != 2 || again.SampleCount != 3 {
		t.Fatalf("repeat=%+v err=%v", again, err)
	}
	all, err := store.List(ctx, "")
	if err != nil || len(all) != 1 || all[0].PersonID != "ppp" || all[0].SpeechSeconds != 27 || len(all[0].Videos) != 2 {
		t.Fatalf("list=%+v err=%v", all, err)
	}
	empty, err := store.List(ctx, "warski")
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty=%+v err=%v", empty, err)
	}
	if _, err = store.Enroll(ctx, EnrollRequest{PersonID: "warski", VideoID: "video-a", Speaker: "speaker_9"}); err != ErrSpeakerNotFound {
		t.Fatalf("speaker %v", err)
	}
}

func TestMemoryRelabelStaysOnOneVideo(t *testing.T) {
	ctx := context.Background()
	store := NewMemory()
	store.PutPerson("ppp", "PPP")
	store.PutPerson("warski", "Warski")
	store.PutVideo("video-a", speechTurns("speaker_3", 3, 4), nil)
	store.PutVideo("video-b", append(speechTurns("speaker_7", 4, 4), speechTurns("speaker_1", 3, 4)...), nil)
	store.PutVideo("video-c", speechTurns("speaker_3", 3, 4), map[string]ManualName{
		"speaker_3": {PersonID: "warski", Name: "Warski"},
	})
	store.PutVideo("video-e", speechTurns("speaker_4", 3, 4), nil)
	if _, err := store.Enroll(ctx, EnrollRequest{PersonID: "ppp", VideoID: "video-a", Speaker: "speaker_3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Enroll(ctx, EnrollRequest{PersonID: "warski", VideoID: "video-e", Speaker: "speaker_4"}); err != nil {
		t.Fatal(err)
	}
	probe := unitAxis(0)
	if err := store.PutProfileEmbedding("ppp", probe); err != nil {
		t.Fatal(err)
	}
	if err := store.PutProfileEmbedding("warski", unitAxis(1)); err != nil {
		t.Fatal(err)
	}
	if err := store.PutSpeakerEmbedding("video-b", "speaker_7", probe, 3, 16); err != nil {
		t.Fatal(err)
	}
	dry, err := store.Relabel(ctx, RelabelRequest{PersonID: "ppp", VideoID: "video-b", Speaker: "speaker_7", DryRun: true})
	if err != nil || dry.Status != StatusWouldRelabel || dry.Stored || len(dry.Turns) != 4 {
		t.Fatalf("dry=%+v err=%v", dry, err)
	}
	for _, turn := range dry.Turns {
		if turn.Speaker != "speaker_7" {
			t.Fatalf("turn %+v", turn)
		}
	}
	if store.assignment("video-b", "speaker_7") != "" || store.assignment("video-a", "speaker_3") != "" {
		t.Fatal("dry run stored a label")
	}
	wrote, err := store.Relabel(ctx, RelabelRequest{PersonID: "ppp", VideoID: "video-b", Speaker: "speaker_7"})
	if err != nil || !wrote.Stored || wrote.VideoID != "video-b" || store.assignment("video-b", "speaker_7") != "ppp" {
		t.Fatalf("wrote=%+v assignment=%s err=%v", wrote, store.assignment("video-b", "speaker_7"), err)
	}
	if store.assignment("video-a", "speaker_3") != "" || store.assignment("video-e", "speaker_4") != "" || store.assignment("video-c", "speaker_3") != "" {
		t.Fatal("label copied onto another video")
	}
	kept, err := store.Relabel(ctx, RelabelRequest{PersonID: "ppp", VideoID: "video-c", Speaker: "speaker_3"})
	if err != nil || kept.Status != StatusUnchanged || kept.Stored || store.assignment("video-c", "speaker_3") != "" {
		t.Fatalf("manual=%+v err=%v", kept, err)
	}
	manual, ok := store.manualPerson("video-c", "speaker_3")
	if !ok || manual.Name != "Warski" {
		t.Fatalf("manual name %+v", manual)
	}
	if _, err = store.Relabel(ctx, RelabelRequest{PersonID: "nobody", VideoID: "video-b", Speaker: "speaker_7"}); err != ErrNotFound {
		t.Fatalf("unknown person %v", err)
	}
	if _, err = store.Relabel(ctx, RelabelRequest{PersonID: "ppp", VideoID: "missing", Speaker: "speaker_7"}); err != ErrNotFound {
		t.Fatalf("unknown video %v", err)
	}
	closePPP := mix(1, 0.45)
	closeWarski := mix(1, 0.70)
	if err = store.PutProfileEmbedding("ppp", closePPP); err != nil {
		t.Fatal(err)
	}
	if err = store.PutProfileEmbedding("warski", closeWarski); err != nil {
		t.Fatal(err)
	}
	if err = store.PutSpeakerEmbedding("video-b", "speaker_1", unitAxis(0), 3, 12); err != nil {
		t.Fatal(err)
	}
	scorePPP, ok := cosine(unitAxis(0), closePPP)
	scoreWarski, ok2 := cosine(unitAxis(0), closeWarski)
	if !ok || !ok2 || scorePPP < minimumScore || scorePPP-scoreWarski >= minimumMargin {
		t.Fatalf("fixture scores %v %v", scorePPP, scoreWarski)
	}
	ambiguous, err := store.Relabel(ctx, RelabelRequest{PersonID: "ppp", VideoID: "video-b", Speaker: "speaker_1"})
	if err != nil || ambiguous.Status != StatusAmbiguous || ambiguous.Stored || len(ambiguous.Candidates) != 2 {
		t.Fatalf("ambiguous=%+v err=%v", ambiguous, err)
	}
	if store.assignment("video-b", "speaker_1") != "" || store.assignment("video-a", "speaker_3") != "" {
		t.Fatal("ambiguous relabel stored a label")
	}
	if math.Abs(ambiguous.Candidates[0].Score-scorePPP) > 1e-9 {
		t.Fatalf("candidates %+v", ambiguous.Candidates)
	}
}

func speechTurns(speaker string, n int, seconds float64) []analysistimeline.Turn {
	turns := make([]analysistimeline.Turn, n)
	for i := 0; i < n; i++ {
		start := float64(i) * (seconds + 1)
		turns[i] = analysistimeline.Turn{Start: start, End: start + seconds, Speaker: speaker}
	}
	return turns
}

func unitAxis(axis int) []float64 {
	vector := make([]float64, VectorDimensions)
	vector[axis] = 1
	return vector
}

func mix(a, b float64) []float64 {
	vector := make([]float64, VectorDimensions)
	vector[0] = a
	vector[1] = b
	return vector
}
