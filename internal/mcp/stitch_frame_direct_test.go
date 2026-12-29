package mcp

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchFrameDirectResultReturnsPNGAndMetadataWithoutJob(t *testing.T) {
	_, png := writeStitchFramePNG(t)
	project := uuid.New()
	snapshot := stitch.RenderSnapshot{
		Document: stitch.Document{Width: 1080, Height: 1920},
		Options:  stitch.RenderOptions{Format: "png", Quality: "high", CaptionMode: "burn", FrameTimeUS: 250_000},
	}
	result, structured, err := stitchFrameDirectResult(project, 7, 250_000, snapshot, png, true)
	if err != nil || structured != nil || result == nil || len(result.Content) != 2 {
		t.Fatalf("result=%+v structured=%v err=%v", result, structured, err)
	}
	var metadata map[string]any
	if err := json.Unmarshal([]byte(result.Content[0].(*mcpsdk.TextContent).Text), &metadata); err != nil {
		t.Fatal(err)
	}
	if metadata["project_id"] != project.String() || metadata["revision"] != float64(7) || metadata["status"] != "ready" || metadata["frame_time_us"] != float64(250_000) || metadata["width"] != float64(1080) || metadata["height"] != float64(1920) {
		t.Fatalf("metadata=%#v", metadata)
	}
	for _, key := range []string{"id", "job_id"} {
		if _, exists := metadata[key]; exists {
			t.Fatalf("direct frame invented %s: %#v", key, metadata)
		}
	}
	if metadata["warning"] == "" {
		t.Fatalf("legacy-format warning missing: %#v", metadata)
	}
	image, ok := result.Content[1].(*mcpsdk.ImageContent)
	if !ok || image.MIMEType != "image/png" || !bytes.Equal(image.Data, png) {
		t.Fatalf("image content=%#v", result.Content[1])
	}
}

func TestStitchFrameDirectResultRejectsInvalidOrOversizePNG(t *testing.T) {
	project := uuid.New()
	snapshot := stitch.RenderSnapshot{Document: stitch.Document{Width: 1, Height: 1}}
	for _, png := range [][]byte{{1, 2, 3}, append(append([]byte(nil), pngSignature...), bytes.Repeat([]byte{0}, stitchFrameRawBudget)...)} {
		if _, _, err := stitchFrameDirectResult(project, 1, 0, snapshot, png, false); err == nil {
			t.Fatalf("accepted PNG with %d bytes", len(png))
		}
	}
}
