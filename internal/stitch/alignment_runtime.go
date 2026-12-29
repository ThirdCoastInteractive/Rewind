package stitch

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/internal/db"
)

// StartAlignmentWorker connects queued editor requests to the forced aligner.
func StartAlignmentWorker(ctx context.Context, dbc *db.DatabaseConnection, workerID string) error {
	for ctx.Err() == nil {
		err := runAlignmentWorkerOnce(ctx, dbc, workerID)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.Error("caption alignment worker retrying", "error", err)
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func runAlignmentWorkerOnce(ctx context.Context, dbc *db.DatabaseConnection, workerID string) error {
	client := alignment.FromEnv()
	if err := client.WaitReady(ctx); err != nil {
		return err
	}
	store := NewStore(dbc)
	return RunAlignmentWorker(ctx, dbc, workerID, 2*time.Second,
		func(ctx context.Context, claim *AlignmentClaim) (any, error) {
			if claim.CaptionID == CensorWordTimingCaption {
				stopLease := touchAlignmentLease(ctx, dbc, claim.ID, workerID)
				defer stopLease()
				return RunCensorWordTimingJob(ctx, store, *claim)
			}
			id, err := parseUUID(claim.SourceVideoID)
			if err != nil {
				return nil, err
			}
			video, err := dbc.Queries(ctx).GetVideoByID(ctx, id)
			if err != nil {
				return nil, err
			}
			if video.VideoPath == nil {
				return nil, fmt.Errorf("alignment source media unavailable")
			}
			// The claim expires after ten minutes without a write. Touch it
			// while this worker still holds the lock. A short job deadline
			// abandoned captions the aligner was still reading.
			stopLease := touchAlignmentLease(ctx, dbc, claim.ID, workerID)
			defer stopLease()
			if err := client.WaitReady(ctx); err != nil {
				return nil, err
			}
			owner, err := parseUUID(claim.OwnerID)
			if err != nil {
				return nil, err
			}
			project, err := parseUUID(claim.ProjectID)
			if err != nil {
				return nil, err
			}
			snap, err := store.Get(ctx, owner, project)
			if err != nil {
				return nil, err
			}
			group, text, err := prepareCaptionAlignmentGroup(snap.Document, *claim)
			if err != nil {
				return nil, err
			}
			if group != nil {
				group.Revision = snap.Revision
				result, err := runCaptionAlignmentGroup(ctx, client, *video.VideoPath, *claim, group, text)
				if err != nil {
					return alignmentResult{State: "error", Error: err.Error(), Group: group}, nil
				}
				return result, nil
			}
			result, err := client.Align(ctx, alignment.Request{AudioPath: *video.VideoPath, Text: claim.Text, Language: claim.Language, StartUS: claim.SourceStartUS, EndUS: claim.SourceEndUS})
			if err != nil {
				return nil, err
			}
			return captionAlignmentResult(*claim, result)
		},
		func(ctx context.Context, claim *AlignmentClaim, result any) error {
			if claim.CaptionID == CensorWordTimingCaption {
				return FinishAlignmentJob(ctx, dbc, claim.ID, "completed", result, "")
			}
			raw, err := json.Marshal(result)
			if err != nil {
				return err
			}
			_, err = store.ApplyAlignmentResult(ctx, *claim, raw)
			return err
		})
}

func captionAlignmentResult(claim AlignmentClaim, result alignment.Result) (alignmentResult, error) {
	out := alignmentResult{State: "valid"}
	if len(result.Words) == 0 {
		return out, fmt.Errorf("alignment returned no words")
	}
	var prev int64 = -1
	for _, word := range result.Words {
		if word.StartUS < 0 || word.StartUS < prev || word.EndUS <= word.StartUS {
			return out, fmt.Errorf("invalid aligned source word")
		}
		out.SourceWords = append(out.SourceWords, Word{Text: word.Text, StartUS: word.StartUS, EndUS: word.EndUS})
		prev = word.EndUS
	}
	return out, nil
}
