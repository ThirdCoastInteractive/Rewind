package wordalign

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

type checkpointAligner struct {
	err error
}

func (c checkpointAligner) Align(_ context.Context, req alignment.Request) (alignment.Result, error) {
	if req.Text == "missing" {
		return alignment.Result{}, c.err
	}
	return alignment.Result{Words: []alignment.Word{{Text: req.Text, StartUS: req.StartUS, EndUS: req.StartUS + 350000}}}, nil
}

func checkpointTranscript(t *testing.T) *Transcript {
	t.Helper()
	raw := []byte(`[
        {"start":0,"end":1,"text":"first","speaker":"A"},
        {"start":10,"end":11,"text":"missing","speaker":"B"},
        {"start":20,"end":21,"text":"last","speaker":"C"}
    ]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &Transcript{VideoID: "video", Path: "source", Lang: "en", BaseRaw: raw, Cues: cues, Align: map[int]struct{}{0: {}, 1: {}, 2: {}}}
}

func TestCheckpointVerifiedCuesDespiteUnresolvedNeighbor(t *testing.T) {
	tr := checkpointTranscript(t)
	aligner := checkpointAligner{err: &alignment.CueWindowError{Index: 0}}
	count, err := alignCues(context.Background(), aligner, tr, censorOn(), true)
	var window *alignment.CueWindowError
	if count != 2 || !errors.As(err, &window) || !strings.Contains(err.Error(), "1 of 3 cues unresolved") {
		t.Fatalf("count %d, error %v", count, err)
	}
	if err := SameText(tr.BaseRaw, tr.Aligned); err != nil {
		t.Fatal(err)
	}
	var records []struct {
		Speaker string `json:"speaker"`
		Receipt string `json:"censor_alignment"`
	}
	if err := json.Unmarshal(tr.Aligned, &records); err != nil {
		t.Fatal(err)
	}
	cues, err := censor.LoadRich(tr.Aligned)
	if err != nil {
		t.Fatal(err)
	}
	for i, cue := range cues {
		if records[i].Speaker != []string{"A", "B", "C"}[i] || (records[i].Receipt == "") != (i == 1) || censor.CueNeedsAlignment(cue, censorOn()) != (i == 1) {
			t.Fatalf("cue %d: %#v, metadata %#v", i, cue, records[i])
		}
	}
	// The next attempt must not publish or stamp a still-unresolved cue.
	tr.BaseRaw, tr.Cues, tr.Align = tr.Aligned, cues, map[int]struct{}{1: {}}
	if count, err := alignCues(context.Background(), aligner, tr, censorOn(), true); count != 0 || err == nil || tr.Aligned != nil {
		t.Fatalf("empty retry checkpoint: %d, %v, %s", count, err, tr.Aligned)
	}
}

func TestNoCheckpointForStrictCallersOrUnavailableService(t *testing.T) {
	tr := checkpointTranscript(t)
	err := AlignCues(context.Background(), checkpointAligner{err: &alignment.CueWindowError{Index: 0}}, tr, censorOn())
	if err == nil || tr.Aligned != nil {
		t.Fatalf("strict caller accepted partial timing: %v, %s", err, tr.Aligned)
	}
	unavailable := errors.New("alignment service unavailable")
	count, err := alignCues(context.Background(), checkpointAligner{err: unavailable}, tr, censorOn(), true)
	if count != 0 || !errors.Is(err, unavailable) || tr.Aligned != nil {
		t.Fatalf("unexpected checkpoint: %d, %v, %s", count, err, tr.Aligned)
	}
}

func TestShortPlacementAcceptsMaximumDuration(t *testing.T) {
	word := alignment.Word{StartUS: 10_000_000, EndUS: 10_000_000 + censor.WordMaxDur*1e6}
	if !shortPlacement(word) {
		t.Fatal("maximum word duration rejected")
	}
	word.EndUS++
	if shortPlacement(word) {
		t.Fatal("overlong word accepted")
	}
}

func TestRepairPreservesWordMetadataAndValidLongTiming(t *testing.T) {
	raw := []byte(`[{"start":1,"end":5,"speaker":"Anna","text":"Fuck shit now",
        "correction":{"user_id":9223372036854775807},"words":[
        {"w":"Fuck","start":1.125,"end":3.125,"speaker_id":9223372036854775807},
        {"word":"shit","speaker":"Anna","note":{"approved":true,"id":9007199254740993}},
        {"text":"now","speaker":"B","ignored":true}
        ]}]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	tr := &Transcript{Path: "source", Lang: "en", BaseRaw: raw, Cues: cues, Align: map[int]struct{}{0: {}}}
	aligner := scriptedAligner{result: alignment.Result{Words: []alignment.Word{
		{Text: "fuck", StartUS: 1100000, EndUS: 1500000},
		{Text: "shit", StartUS: 3400000, EndUS: 3800000},
		{Text: "now", Untimed: true},
	}}}
	if err := AlignCues(context.Background(), aligner, tr, censorOn()); err != nil {
		t.Fatal(err)
	}
	got := string(tr.Aligned)
	for _, field := range []string{`"speaker_id":9223372036854775807`, `"user_id":9223372036854775807`, `"word":"shit"`, `"id":9007199254740993`, `"approved":true`, `"ignored":true`, `"speaker":"B"`, `"w":"Fuck"`} {
		if !strings.Contains(got, field) {
			t.Fatalf("missing %s in %s", field, got)
		}
	}
	repaired, err := censor.LoadRich(tr.Aligned)
	if err != nil || len(repaired) != 1 || len(repaired[0].Words) != 3 {
		t.Fatalf("unexpected cues %s, %v", got, err)
	}
	words := repaired[0].Words
	if *words[0].Start != 1.125 || *words[0].End != 3.125 || *words[1].Start != 3.4 || words[2].Start != nil {
		t.Fatalf("unrelated time changed in %s", got)
	}
}

func TestRepairDoesNotDiscardAmbiguousOrCorrectedTokens(t *testing.T) {
	for _, raw := range []string{
		`[{"start":1,"end":2,"text":"go go","words":[{"w":"go","start":1.1,"end":1.3,"speaker":"A"}]}]`,
		`[{"start":1,"end":2,"text":"go go","words":[{"w":"stop","corrected":true}]}]`,
	} {
		_, err := ReplaceCueWords([]byte(raw), 0, []alignment.Word{{Text: "go", StartUS: 1100000, EndUS: 1300000}, {Text: "go", StartUS: 1450000, EndUS: 1750000}})
		if !errors.Is(err, ErrUnconfirmedWord) {
			t.Fatalf("unsafe replacement accepted for %s: %v", raw, err)
		}
	}
}

func TestLeasedGapSelectionIncludesRollingEchoesBeyondModelBudget(t *testing.T) {
	tr := &Transcript{sourceKind: "yt_auto", Align: map[int]struct{}{}}
	for i := 0; i < alignmentBatchSize+1; i++ {
		tr.Cues = append(tr.Cues, censor.RichCue{Start: float64(i), End: float64(i + 1), Text: "hello"})
	}
	echo := len(tr.Cues)
	tr.Cues = append(tr.Cues, censor.RichCue{Start: 102, End: 102.01, Text: "hello"})
	tr.Cues = append(tr.Cues, censor.RichCue{Start: 110, End: 110.01, Text: "excluded by range"})
	next, earlier := tr.selectGaps(0, 105, censorOn(), 0, true)
	if _, ok := tr.Align[echo]; !ok || next != alignmentBatchSize || earlier != 0 || len(tr.Align) != alignmentBatchSize+1 {
		t.Fatalf("rolling echo did not run with first chunk: %d %d %d", next, earlier, len(tr.Align))
	}
	tr.Align = map[int]struct{}{}
	next, earlier = tr.selectGaps(0, 105, censorOn(), next, true)
	if _, ok := tr.Align[alignmentBatchSize]; !ok || next != 0 || earlier != alignmentBatchSize+1 || len(tr.Align) != 1 {
		t.Fatalf("retry failed to recount unresolved prefix and echo: %d %d %d", next, earlier, len(tr.Align))
	}
	tr.Align = map[int]struct{}{}
	next, earlier = tr.selectGaps(0, 105, censorOn(), 0, false)
	if next != 0 || earlier != 0 || len(tr.Align) != alignmentBatchSize+2 {
		t.Fatalf("unleased work was truncated: %d %d %d", next, earlier, len(tr.Align))
	}
}
