package wordalign

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestPatchCompatibleWordSpansRechecksRestoredAnchors(t *testing.T) {
	raw := json.RawMessage(`{"start":1,"end":5,"text":"one two three four","speaker":"A","words":[
		{"w":"one","start":1,"end":1.3,"speaker_id":9223372036854775807},
		{"w":"two","start":1.3,"end":1.6},
		{"w":"three","start":1.6,"end":2},
		{"w":"four","start":2,"end":2.2,"source_measured":true}
	]}`)
	spans := map[int]alignment.Word{
		0: {StartUS: 1100000, EndUS: 1400000},
		1: {StartUS: 2000000, EndUS: 2250000},
		2: {StartUS: 2250000, EndUS: 2500000},
		3: {StartUS: 2500000, EndUS: 2700000},
	}
	if result, err := PatchCueWordSpans(raw, spans); !errors.Is(err, ErrUnconfirmedWord) || result != nil {
		t.Fatalf("strict patch returned %s, %v", result, err)
	}
	updated, n, err := PatchCompatibleWordSpans(raw, spans)
	if err != nil || n != 1 || len(spans) != 4 {
		t.Fatalf("accepted %d: %s, %v", n, updated, err)
	}
	var c censor.RichCue
	if err := json.Unmarshal(updated, &c); err != nil {
		t.Fatal(err)
	}
	if *c.Words[0].Start != 1.1 || *c.Words[0].End != 1.4 || c.Words[0].SourceMeasured ||
		*c.Words[1].Start != 1.3 || *c.Words[2].Start != 1.6 || *c.Words[3].Start != 2 || !c.Words[3].SourceMeasured ||
		!bytes.Contains(updated, []byte(`"speaker_id":9223372036854775807`)) || !bytes.Contains(updated, []byte(`"speaker":"A"`)) {
		t.Fatalf("changed retained speech or metadata: %s", updated)
	}
}

func TestPatchCueWordSpansChecksFinalGroupAndAllowsOverlap(t *testing.T) {
	raw := json.RawMessage(`{"start":1,"end":5,"words":[{"w":"a","start":1,"end":1.4},{"w":"b","start":1.4,"end":1.6}]}`)
	spans := map[int]alignment.Word{
		0: {StartUS: 1800000, EndUS: 2180000},
		1: {StartUS: 2030000, EndUS: 2320000},
	}
	if _, err := PatchCueWordSpans(raw, spans); err != nil {
		t.Fatal(err)
	}
	spans[0] = alignment.Word{StartUS: 2320000, EndUS: 2400000}
	got, n, err := PatchCompatibleWordSpans(raw, spans)
	if err != nil || n != 0 || !bytes.Equal(got, raw) {
		t.Fatalf("accepted conflicting placements: %d %s, %v", n, got, err)
	}
}

func TestPatchCompatibleWordSpansRepairsExistingInversion(t *testing.T) {
	raw := json.RawMessage(`{"start":36813,"end":36815,"words":[
		{"w":"before","start":36814.58,"end":36814.8},
		{"w":"after","start":36814.2,"end":36814.44}
	]}`)
	updated, err := PatchCueWordSpans(raw, map[int]alignment.Word{
		1: {StartUS: 36814760000, EndUS: 36814980000, SourceMeasured: true},
	})
	if err != nil || !bytes.Contains(updated, []byte(`"source_measured":true`)) {
		t.Fatalf("could not restore order: %s %v", updated, err)
	}
}
