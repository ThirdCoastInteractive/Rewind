package ingest

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

const (
	// CatchupCaptionImportKey is the runtime setting for sidecar import.
	CatchupCaptionImportKey = "ingest.catchup_caption_import"
	// DisableCatchupCaptionImportEnv forces sidecar import off.
	// It is not the setting's Env field: a bootstrap ParseBool("1") would turn import on.
	DisableCatchupCaptionImportEnv = "REWIND_DISABLE_CATCHUP_CAPTION_IMPORT"
)

// CaptionImportStatus is the pure import switch.
// Env "1" forces off. A missing setting stays off. A stored setting is used only when the env override is unset.
func CaptionImportStatus(env string, settingPresent, setting bool) (enabled bool, source string) {
	if env == "1" {
		return false, "env"
	}
	if !settingPresent {
		return false, "default"
	}
	return setting, "setting"
}

func captionImportEnabled(ctx context.Context) bool {
	if os.Getenv(DisableCatchupCaptionImportEnv) == "1" {
		return false
	}
	return runtimecfg.Bool(ctx, CatchupCaptionImportKey)
}

// catchupImportsCaptionSidecar is false when import is disabled or a primary row already exists.
// A false result must not call the sidecar upsert.
func catchupImportsCaptionSidecar(importEnabled, primaryExists bool) bool {
	return importEnabled && !primaryExists
}

var catchupCaptionImportLogged sync.Map

func logCatchupCaptionImportDisabled(videoID string) {
	if _, loaded := catchupCaptionImportLogged.LoadOrStore(videoID, struct{}{}); loaded {
		return
	}
	slog.Info("asset catchup caption import disabled", "video_id", videoID)
}

func videoDurationSeconds(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (float64, error) {
	if q == nil || !videoID.Valid {
		return 0, nil
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	if video == nil || video.DurationSeconds == nil {
		return 0, nil
	}
	return float64(*video.DurationSeconds), nil
}

func storedPrimaryTranscript(ctx context.Context, q *db.Queries, id pgtype.UUID) *db.VideoTranscript {
	if q == nil || !id.Valid {
		return nil
	}
	tr, err := q.GetVideoTranscript(ctx, id)
	if err != nil || tr == nil {
		return nil
	}
	return tr
}
