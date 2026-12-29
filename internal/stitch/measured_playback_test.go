package stitch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestPlaybackRechecksPlausibleWordAndCachesBothWindows(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EXPORTS_DIR", root)
	path := filepath.Join(root, "recording.mp4")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Pad  float64 `json:"context_pad"`
			Text string  `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		n := calls.Add(1)
		if input.Text != "say fuck now" || (n == 1 && input.Pad != .12) || (n == 2 && input.Pad != .5) {
			t.Errorf("unexpected request %+v", input)
		}
		start, end := 1.70, 1.97
		if input.Pad == .5 {
			start, end = 1.73, 2.0
		}
		fmt.Fprintf(w, `{"state":"valid","words":[{"text":"say","start":0.25,"end":0.6,"score":0.9},{"text":"fuck","start":%f,"end":%f,"score":0.95},{"text":"now","start":2.2,"end":2.6,"score":0.96}]}`, start, end)
	}))
	defer server.Close()
	t.Setenv("ALIGNMENT_URL", server.URL)
	original, err := censor.LoadRich([]byte(`[{"start":0,"end":3,"text":"say fuck now","words":[{"text":"say","start":0.2,"end":0.6},{"text":"fuck","start":0.8,"end":1.0},{"text":"now","start":2.2,"end":2.6}]},{"start":3,"end":4,"text":"now","words":[{"text":"now","start":3.1,"end":3.5}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	opt := censor.Options{Enabled: true, Mode: "silence", Extra: "fuck"}
	cuts := []censor.Cut{{SegmentID: "a", Duration: 4}}
	for _, wait := range []bool{true, false} {
		doc := Document{Captions: []Caption{{SegmentID: "a", SourceVideoID: "v", StartUS: 800000, EndUS: 1000000, Words: []Word{{Text: "fuck", StartUS: 800000, EndUS: 1000000}}}}}
		cues := append([]censor.RichCue(nil), original...)
		pending, err := ApplySourceTiming(context.Background(), &doc, "v", wordalign.OpenMeasurements(path, "en"), cues, opt, cuts, wait)
		if err != nil || pending {
			t.Fatalf("pending=%t err=%v", pending, err)
		}
		word := cues[0].Words[1]
		if !word.SourceMeasured || *word.Start != 1.7 || *word.End != 2 || *cues[0].Words[0].Start != .2 || *original[0].Words[1].Start != .8 {
			t.Fatalf("bad correction %+v", word)
		}
		if doc.Captions[0].StartUS != 1700000 || doc.Captions[0].EndUS != 2000000 {
			t.Fatalf("caption %+v", doc.Captions[0])
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("%d measurements", calls.Load())
	}
}
