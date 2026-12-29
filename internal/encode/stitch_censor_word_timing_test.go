package encode

import (
	"context"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestExportCaptionMeasurementSkipsWithoutWorkerDB(t *testing.T) {
	if err := measureExportCaptions(context.Background(), nil, &stitch.RenderSnapshot{
		Options: stitch.RenderOptions{Censor: &censor.Options{Enabled: true, Mode: "tone"}},
	}); err != nil {
		t.Fatal(err)
	}
}
