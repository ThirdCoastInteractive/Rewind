package video_api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
)

// This opt-in fixture feeds the browser check with a full caption index.
// It uses no database, authentication, or archive content.
func TestTranscriptBrowserFixture(t *testing.T) {
	target := os.Getenv("TRANSCRIPT_BROWSER_FIXTURE")
	if target == "" {
		t.Skip("run make test-transcript-browser to generate the browser fixture")
	}
	ctx := context.Background()
	index := fixtureTranscriptIndex("Avery")
	refresh := fixtureTranscriptIndex("Avery renamed")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/fixture/attach", nil)
	sse := datastar.NewSSE(rec, req)
	if err := sse.PatchElements(`<div id="transcript-index-rev" data-transcript-rev="2" hidden></div>`, datastar.WithSelectorID("transcript-index-rev")); err != nil {
		t.Fatal(err)
	}
	var controls bytes.Buffer
	if err := components.VideoPlayerControls(true).Render(ctx, &controls); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"input_cues":  len(index.Cues),
		"index":       index,
		"refresh":     refresh,
		"refresh_sse": rec.Body.String(),
		"controls":    controls.String(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func fixtureTranscriptIndex(speaker string) transcriptIndexPayload {
	cues := make([]transcriptIndexCue, 10000)
	for i := range cues {
		cues[i] = transcriptIndexCue{
			Start:   float64(i),
			End:     float64(i) + 0.75,
			Text:    fmt.Sprintf("Fixture cue %d", i),
			Speaker: speaker,
			Color:   "#60a5fa",
		}
	}
	return transcriptIndexPayload{Cues: cues}
}
