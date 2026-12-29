package youtube

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/clipjudge"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestVisualReadinessRequiresStoredPass(t *testing.T) {
	if err := visualReadinessError("passed"); err != nil {
		t.Fatal(err)
	}
	for _, status := range []any{nil, "", "unchecked", "failed", "missing"} {
		err := visualReadinessError(status)
		if err == nil || !strings.Contains(err.Error(), "stored face observations") || !strings.Contains(err.Error(), "does not create observations") {
			t.Fatalf("status %v: %v", status, err)
		}
	}
	if !strings.Contains(visualReadinessError(nil).Error(), "visual readiness is missing") {
		t.Fatal(visualReadinessError(nil))
	}
	if !strings.Contains(visualReadinessError("unchecked").Error(), "visual readiness is unchecked") {
		t.Fatal(visualReadinessError("unchecked"))
	}
	if !strings.Contains(visualReadinessError("unchecked").Error(), "missing evidence") || !strings.Contains(visualReadinessError("failed").Error(), "framing problem") {
		t.Fatal(visualReadinessError("failed"))
	}
}

func TestFrozenExportDocumentReadsTheRenderedProject(t *testing.T) {
	raw, err := json.Marshal(stitch.RenderSnapshot{Document: stitch.Document{Version: 1, Title: "kept"}})
	if err != nil {
		t.Fatal(err)
	}
	doc, ok := frozenExportDocument(stitch.RenderJob{Document: raw})
	if !ok || doc.Title != "kept" {
		t.Fatalf("snapshot document = %+v ok=%v", doc, ok)
	}
	if _, ok = frozenExportDocument(stitch.RenderJob{Document: []byte(`{}`)}); ok {
		t.Fatal("empty snapshot should not be treated as a rendered project")
	}
}

func TestPublicationGateRejectsShiftedOrMissingSourceCensors(t *testing.T) {
	expected := []censor.Span{{Start: 8.211334, End: 8.711334, Word: "fucking"}}
	for _, bad := range [][]censor.Span{nil, {{Start: 7.2, End: 7.7}}, {{Start: math.NaN(), End: 8.7}}} {
		if validateCensorSpans(bad, expected) == nil {
			t.Fatalf("accepted stale/missing spans: %+v", bad)
		}
	}
	if err := validateCensorSpans(expected, expected); err != nil {
		t.Fatal(err)
	}
}

func TestPublicationGateRejectsWeakAndUnknownEditorialEvidence(t *testing.T) {
	r := clipjudge.Result{Answers: map[string]clipjudge.Answer{}}
	for _, q := range clipjudge.Questions() {
		r.Answers[q.Key] = clipjudge.Answer{Type: q.Type, Score: .9, Confidence: .9}
	}
	a := r.Answers["primary_type"]
	a.Choice = "story"
	r.Answers["primary_type"] = a
	a = r.Answers["hook"]
	a.Legend = map[string]string{"0": "weak", "1": "strong"}
	r.Answers["hook"] = a
	raw, _ := json.Marshal(r)
	if err := validateEditorialJudgment(raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"payoff", "hook", "standalone", "interesting"} {
		original := r.Answers[key]
		a := original
		a.Score = .2
		r.Answers[key] = a
		raw, _ = json.Marshal(r)
		if validateEditorialJudgment(raw) == nil {
			t.Fatalf("accepted weak %s", key)
		}
		r.Answers[key] = original
	}
	if validateEditorialJudgment([]byte(`{}`)) == nil {
		t.Fatal("accepted missing evidence")
	}
}

func TestPublicationGateAcceptsOnlyMetadataCompatibleSnapshot(t *testing.T) {
	doc := stitch.Document{Version: 1, Title: "old", Width: 1080, Height: 1920, FPS: 30}
	raw, _ := json.Marshal(stitch.RenderSnapshot{Document: doc})
	current := stitch.Snapshot{Revision: 2, Document: doc}
	current.Document.Title = "new"
	job := stitch.RenderJob{Revision: 1, Document: raw}
	if !RevisionCompatible(job, current) {
		t.Fatal("title-only edit rejected")
	}
	current.Document.Width = 1920
	if RevisionCompatible(job, current) {
		t.Fatal("changed canvas accepted")
	}
}
