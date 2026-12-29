package main

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// promoteOpenFollowOns pulls claimable jobs for an open video into that video's band.
func promoteOpenFollowOns(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	if q == nil || !videoID.Valid {
		return nil
	}
	priority, ok, err := q.MinOpenPriority(ctx, videoID)
	if err != nil || !ok {
		return err
	}
	return q.PromoteArchivedVideoJobs(ctx, &db.PromoteArchivedVideoJobsParams{
		VideoID:  videoID,
		Priority: priority,
	})
}

// enqueueOpenSpeechTone queues speech tone for open videos whose transcript is finished.
// Archive-wide tone stays on the sweep pass.
func enqueueOpenSpeechTone(ctx context.Context, dbc *db.DatabaseConnection) error {
	if runtimecfg.Bool(ctx, "ml.paused") {
		return nil
	}
	if dbc == nil {
		return nil
	}
	ids, err := dbc.Queries(ctx).ListActiveOpenVideoIDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := enqueueSpeechToneForVideo(ctx, dbc, id); err != nil {
			slog.Warn("enqueue speech tone", "error", err)
		}
	}
	return nil
}

// promoteOpenVideo moves follow-on jobs when this claim itself is open work.
func promoteOpenVideo(ctx context.Context, q *db.Queries, videoID pgtype.UUID, priority int32) {
	if q == nil || priority >= plugin.PriorityBackground {
		return
	}
	if err := q.PromoteArchivedVideoJobs(ctx, &db.PromoteArchivedVideoJobsParams{
		VideoID:  videoID,
		Priority: priority,
	}); err != nil {
		slog.Warn("promote open video jobs", "error", err)
	}
}
