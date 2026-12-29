package wordalign

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestBoundaryContext(t *testing.T) {
	start, end := 1.8, 2.0
	task := measureTask{
		cue:       censor.RichCue{Start: 1, End: 2, Words: []censor.RichWord{{Text: "the"}, {Text: "word", Start: &start, End: &end}}},
		neighbors: cueNeighbors{After: &censor.RichCue{Start: 2, End: 3, Text: "next line"}},
	}
	if a, b, ok := task.boundaryContext(1); !ok || a != "the" || b != "next" {
		t.Fatalf("expected cross-caption phrase, got %q %q %v", a, b, ok)
	}
	task.neighbors.After.Start = 2.5
	if _, _, ok := task.boundaryContext(1); ok {
		t.Fatal("crossed a gap")
	}
	task.neighbors.After.Start = 2
	task.neighbors.After.Text = "- next line"
	if _, _, ok := task.boundaryContext(1); ok {
		t.Fatal("crossed a speaker marker")
	}
}

func TestDistinctBoundaryNeighbor(t *testing.T) {
	for _, c := range []struct {
		name, neighbor, right string
		start                 float64
		want                  bool
	}{
		{"disjoint", "next another word here", "here", 3.5, true},
		{"no second anchor", "next another word", "here", 3.5, false},
		{"same phrase", "next the word next", "next", 3.5, false},
		{"ambiguous", "next another word here and word there", "here", 3.5, false},
		{"overlapping", "next another word here", "here", 2.02, false},
		{"different anchor", "next another word here", "there", 3.5, false},
		{"past edge", "next another word here", "here", 4.9, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req map[string]any
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req["boundary_phrase"] != true {
					t.Error("expected boundary phrase request")
				}
				var ws []map[string]any
				for _, d := range []float64{0, .03} {
					ws = append(ws, map[string]any{"text": "word", "start": c.start + d, "end": c.start + .25 + d, "score": .8, "context": []string{"next", "another", c.right, ""}})
				}
				json.NewEncoder(w).Encode(map[string]any{"measurements": ws})
			}))
			defer srv.Close()
			task := measureTask{source: &SourceMeasurements{path: "audio", lang: "en"}, neighbors: cueNeighbors{After: &censor.RichCue{Start: 2, End: 5, Text: c.neighbor}}}
			word := alignment.Word{Text: "word", StartUS: 1_850_000, EndUS: 2_100_000, SourceMeasured: true, SpeechContext: &[4]string{"", "the", "next", ""}}
			ok, err := task.distinctBoundaryNeighbor(context.Background(), alignment.Client{URL: srv.URL}, word)
			if err != nil || ok != c.want {
				t.Fatalf("got %v %v, want %v", ok, err, c.want)
			}
		})
	}
}
