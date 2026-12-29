package vision

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// FaceScanState describes enrollment, the worker state, and actual saved progress.
type FaceScanState struct {
	Enabled  bool
	Status   string
	Message  string
	Progress string
}

// ReadFaceScanState reports the same face scan state for page renders and live patches.
func ReadFaceScanState(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (FaceScanState, error) {
	state := FaceScanState{Status: "status unavailable"}
	enabled, err := q.FaceIndexEnabled(ctx, videoID)
	if err != nil {
		return state, err
	}
	state.Enabled = enabled
	scan, scanErr := q.FaceRoutesRegisterFaceRoutes(ctx, videoID)
	if scanErr != nil && !errors.Is(scanErr, pgx.ErrNoRows) {
		return state, scanErr
	}
	job, jobErr := q.FaceRoutesRegisterFaceRoutes2(ctx, videoID)
	if jobErr != nil && !errors.Is(jobErr, pgx.ErrNoRows) {
		return state, jobErr
	}
	state.Status = "not selected"
	if enabled {
		state.Status = "not scanned"
		if errors.Is(jobErr, pgx.ErrNoRows) {
			state.Progress = "Selected for automatic scanning. Waiting for the background worker to queue it."
		}
	}
	if scanErr == nil {
		state.Status = scan.Status
		state.Message = strings.TrimSpace(scan.Error)
		state.Progress = ""
	}
	if jobErr != nil {
		return state, nil
	}
	switch job.Status {
	case "queued", "processing", "retry_wait", "paused", "waiting_model", "waiting_assets", "failed", "cancelled":
		state.Status = job.Status
		if message := strings.TrimSpace(job.LastError); message != "" {
			state.Message = message
		}
	}
	if scanErr != nil || scan.ModelID != job.ModelDigest || scan.AssetFingerprint != job.TranscriptHash {
		return state, nil
	}
	if scan.Status == "succeeded" && (state.Status == "queued" || state.Status == "processing") {
		state.Progress = "Frame scan complete. Finishing face analysis."
	} else if scan.IntervalSeconds > 0 && (scan.Status != "succeeded" || state.Status != "succeeded") {
		total := scan.EndTs - scan.StartTs
		if total > 0 {
			state.Progress = fmt.Sprintf("Scanned through %.0f of %.0f seconds.", math.Min(float64(scan.NextSample)*scan.IntervalSeconds, total), total)
		}
	}
	return state, nil
}
