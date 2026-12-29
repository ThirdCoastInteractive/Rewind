package encode

import (
	"context"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// exportThreadBudget is the thread count for one export encode.
// processing.export_threads of 0, and a missing key, use the CPU count capped at 16.
func exportThreadBudget(ctx context.Context) int {
	return ffmpeg.ExportThreadCount(runtimecfg.Int(ctx, "processing.export_threads"))
}
