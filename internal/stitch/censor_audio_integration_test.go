package stitch

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

// Opt-in: exercise source extraction and the installed aligner without editing
// archive transcripts. The fixture contains the caller's selected source cues.
func TestCensorSourceAudioIntegration(t *testing.T) {
	path, fixture := os.Getenv("REWIND_CENSOR_TEST_SOURCE"), os.Getenv("REWIND_CENSOR_TEST_CUES")
	if path == "" || fixture == "" {
		t.Skip("source audio fixture not configured")
	}
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	tr := &alignmentTranscript{path: path, lang: "en", baseRaw: raw, cues: cues, align: map[int]struct{}{}}
	for i, cue := range cues {
		if len(censor.WordHits([]censor.RichCue{cue}, censor.Options{Enabled: true})) > 0 {
			tr.align[i] = struct{}{}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := alignTranscriptCues(ctx, alignment.FromEnv(), tr, censor.Options{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	aligned, err := censor.LoadRich(tr.aligned)
	if err != nil {
		t.Fatal(err)
	}
	for _, hit := range censor.WordHits(aligned, censor.Options{Enabled: true}) {
		if !hit.Aligned {
			t.Fatalf("unaligned flagged word: %+v", hit)
		}
		t.Logf("source audio aligned %q: %.6f..%.6f", hit.Word, hit.Start, hit.End)
	}
	// Independently derive the required beep windows from source speech, then
	// inspect decoded export PCM at those windows. Do not trust the export's
	// stored success flag or its own requested windows as alignment evidence.
	if fixturePath := os.Getenv("REWIND_CENSOR_TEST_EXPORT"); fixturePath != "" {
		var exported struct {
			Path     string         `json:"path"`
			Document Document       `json:"document"`
			Options  censor.Options `json:"options"`
		}
		data, err := os.ReadFile(fixturePath)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &exported); err != nil {
			t.Fatal(err)
		}
		var spans []censor.Span
		for _, cut := range resolvedCensorCuts(exported.Document) {
			result, err := ResolveCensorCut(aligned, exported.Options, cut)
			if err != nil || len(result.Unaligned) != 0 {
				t.Fatalf("source timing unresolved: %v %+v", err, result)
			}
			for _, interval := range result.Intervals {
				spans = append(spans, censor.Span{Word: interval.Word, Start: float64(interval.StartUS) / 1e6, End: float64(interval.EndUS) / 1e6})
			}
		}
		if len(spans) == 0 {
			t.Fatal("fixture does not exercise any audible censored words")
		}
		verification := censor.VerifyRenderedAudio(ctx, exported.Path, spans, exported.Options)
		t.Logf("independent source-aligned export windows: %+v; PCM verification: %+v", spans, verification)
		if verification.Status != "passed" {
			t.Fatalf("actual export audio failed source-aligned check: %+v", verification)
		}
	}
}
