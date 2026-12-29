package main

import (
	"context"
	"log/slog"

	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
)

func recoverFailedArchiveJobs(ctx context.Context, q *db.Queries) {
	kinds := []string{"transcribe", "context_windows", "speech_tone", "face_index", "visual_index"}
	if provider, _ := clipJudgmentConfiguredIdentity(ctx); provider == "ollama" || provider == "jev" {
		kinds = append(kinds, "clip_judgment")
	}
	if diarize.Enabled(ctx) {
		kinds = append(kinds, "diarize")
	}
	if audioevents.Enabled(ctx) {
		kinds = append(kinds, "audio_events")
	}
	jobs, err := q.RecoverFailedArchiveMLJobs(ctx, &db.RecoverFailedArchiveMLJobsParams{Kinds: kinds, LimitPerKind: 4})
	if err != nil {
		slog.Warn("recover archive processing", "error", err)
		return
	}
	for _, job := range jobs {
		slog.Info("automatically resumed archive processing", "id", job.ID.String(), "video_id", job.VideoID.String(), "kind", job.Kind, "reason", job.Reason)
	}
}
