package voicematch

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
)

func TestValidateVoicePair(t *testing.T) {
	turns := []analysistimeline.Turn{{Start: 1, End: 6, Speaker: "A"}, {Start: 2, End: 5, Speaker: "B"}}
	ids := map[string]pgtype.UUID{"one": {Valid: true}, "two": {Valid: true}}
	r := Region{Profile: "one", Start: 2, End: 5, Score: .89, Margin: .12, Labels: []string{"A", "B"}, Words: []analysistimeline.SeparatedWord{{At: 3, Text: "hi"}}}
	second := r
	second.Profile = "two"
	if !validRegions(turns, []Region{r, second}, ids) {
		t.Fatal("complete pair refused")
	}
	for _, rs := range [][]Region{{r}, {r, r}, {r, second, second}} {
		if validRegions(turns, rs, ids) {
			t.Fatal("malformed pair accepted")
		}
	}
	second.Words = nil
	if validRegions(turns, []Region{r, second}, ids) {
		t.Fatal("accepted one-sided ASR")
	}
	r.Partial = true
	if validRegions(turns, []Region{r, second}, ids) {
		t.Fatal("partial evidence flag must agree across both speakers")
	}
	second.Partial = true
	if !validRegions(turns, []Region{r, second}, ids) {
		t.Fatal("refused an explicitly identified single readable stream")
	}
	r.Words = nil
	if validRegions(turns, []Region{r, second}, ids) {
		t.Fatal("empty pair marked as readable")
	}
	r.Partial, second.Partial = false, false
	if !validRegions(turns, []Region{r, second}, ids) {
		t.Fatal("refused matched activity without ASR")
	}
	second.End = 6
	r.End = 6
	if validRegions(turns, []Region{r, second}, ids) {
		t.Fatal("outside overlap")
	}
	second.End = 5
	r.End = 5
	turns[1].Pooled = true
	if validRegions(turns, []Region{r, second}, ids) {
		t.Fatal("pooled speaker")
	}
}

func TestCompleteAndAnonymousTrios(t *testing.T) {
	var turns []analysistimeline.Turn
	ids := map[string]pgtype.UUID{}
	var rows []Region
	labels := []string{"a", "b", "c"}
	for _, name := range labels {
		turns = append(turns, analysistimeline.Turn{Start: 1, End: 5, Speaker: name})
		ids[name] = pgtype.UUID{Valid: true}
		rows = append(rows, Region{Profile: name, Labels: labels, Start: 2, End: 3, Score: .88, Margin: .1,
			Words: []analysistimeline.SeparatedWord{{At: 2.1, Text: "word"}}})
	}
	if !validRegions(turns, rows, ids) || validRegions(turns, rows[:2], ids) {
		t.Fatal("only complete groups are admissible")
	}
	for i, name := range []string{"stream_1", "stream_2", "stream_3"} {
		rows[i].Profile, rows[i].Anonymous, rows[i].Partial = name, true, true
	}
	rows[2].Words = nil
	if !validRegions(turns, rows, nil) {
		t.Fatal("partial unidentified trio rejected")
	}
	rows[1].Profile = "stream_1"
	if validRegions(turns, rows, nil) {
		t.Fatal("duplicate speaker in trio")
	}
}

func TestUnassignedTextCannotBecomeNamedSpeech(t *testing.T) {
	turns := []analysistimeline.Turn{{Start: 0, End: 4, Speaker: "a"}, {Start: 1, End: 4, Speaker: "b"}}
	ids := map[string]pgtype.UUID{"a": {Valid: true}, "b": {Valid: true}}
	first := Region{Profile: "a", Start: 2, End: 3, Score: .91, Margin: .1, Labels: []string{"a", "b"}}
	second := first
	second.Profile = "b"
	first.Unassigned = [][]analysistimeline.SeparatedWord{{{Text: "wait", At: 2.4}}, {}}
	if !validRegions(turns, []Region{first, second}, ids) {
		t.Fatal("valid unordered evidence rejected")
	}
	second.Words = first.Unassigned[0]
	if validRegions(turns, []Region{first, second}, ids) {
		t.Fatal("ambiguous words appeared on named track")
	}
	second.Words = nil
	first.Unassigned[0][0].At = 4
	if validRegions(turns, []Region{first, second}, ids) {
		t.Fatal("out-of-range words accepted")
	}
}
