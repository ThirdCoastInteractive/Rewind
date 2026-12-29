package builtin

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// LocalML is the OSS ML plugin: enqueue writes ml_jobs, rewind-ml claims them.
type LocalML struct {
	DB *db.DatabaseConnection
}

func (m *LocalML) Enqueue(ctx context.Context, job plugin.Job) (string, error) {
	return m.enqueue(ctx, job, false)
}

// Requeue explicitly retries or regenerates a job with the same identity.
func (m *LocalML) Requeue(ctx context.Context, job plugin.Job) (string, error) {
	return m.enqueue(ctx, job, true)
}

func (m *LocalML) enqueue(ctx context.Context, job plugin.Job, requeue bool) (string, error) {
	if m == nil || m.DB == nil {
		return "", fmt.Errorf("ml plugin has no database")
	}
	id, err := parseVideoUUID(job.VideoID)
	if err != nil {
		return "", fmt.Errorf("ml job video_id: %w", err)
	}
	q := m.DB.Queries(ctx)
	commit := func() error { return nil }
	if requeue {
		queries, tx, err := m.DB.NewWithTX(ctx)
		if err != nil {
			return "", err
		}
		defer tx.Rollback(ctx)
		q = queries
		commit = func() error { return tx.Commit(ctx) }
		if err := q.SupersedeStoppedMLJobPolicy(ctx, &db.SupersedeStoppedMLJobPolicyParams{
			VideoID: id, Kind: job.Kind, TranscriptHash: job.TranscriptHash, InputHash: job.InputHash, PromptVersion: job.PromptVersion,
		}); err != nil {
			return "", err
		}
	}
	// One full-file transcribe. An explicit captions replacement keeps its own
	// prompt. Range jobs keep their own identity.
	if job.Kind == plugin.KindTranscribe && job.RangeStart == nil && job.RangeEnd == nil && job.PromptVersion != transcription.ReplacePromptVersion {
		reusedRow, reused, err := transcription.ReuseExistingFull(ctx, q, id)
		if err != nil {
			return "", err
		}
		if reused {
			if reusedRow == nil || !reusedRow.ID.Valid {
				return "", fmt.Errorf("transcribe reuse did not return a job")
			}
			if err := retryFullTranscribe(ctx, q, reusedRow, requeue); err != nil {
				return "", err
			}
			return uuid.UUID(reusedRow.ID.Bytes).String(), commit()
		}
		row, _, handled, err := transcription.EnqueueIfIncomplete(ctx, q, id)
		if err != nil {
			return "", err
		}
		if handled {
			if row == nil || !row.ID.Valid {
				return "", fmt.Errorf("transcribe re-enqueue did not return a job")
			}
			if err := retryFullTranscribe(ctx, q, row, requeue); err != nil {
				return "", err
			}
			return uuid.UUID(row.ID.Bytes).String(), commit()
		}
	}
	if job.Kind == plugin.KindTranscribe && (job.RequestKey != "" || job.RangeStart != nil || job.RangeEnd != nil) {
		key := job.RequestKey
		if key == "" {
			key = "full"
		}
		promptVersion := job.PromptVersion
		if promptVersion == "" {
			promptVersion = "asr-v1"
		}
		row, err := q.EnqueueTranscription(ctx, &db.EnqueueTranscriptionParams{
			VideoID:       id,
			RequestKey:    key,
			PromptVersion: promptVersion,
			RangeStart:    job.RangeStart,
			RangeEnd:      job.RangeEnd,
		})
		if err != nil {
			return "", err
		}
		if requeue {
			if err := q.RequeueMLJob(ctx, &db.RequeueMLJobParams{
				VideoID: id, Kind: plugin.KindTranscribe, TranscriptHash: key,
				ModelDigest: "", PromptVersion: "asr-v1", InputHash: "",
			}); err != nil {
				return "", err
			}
		}
		return uuid.UUID(row.ID.Bytes).String(), commit()
	}
	params := &db.EnqueueMLJobParams{
		VideoID:        id,
		Kind:           job.Kind,
		Priority:       job.Priority,
		TranscriptHash: job.TranscriptHash,
		InputHash:      job.InputHash,
		ModelDigest:    job.ModelDigest,
		PromptVersion:  job.PromptVersion,
	}
	if err := q.EnqueueMLJob(ctx, params); err != nil {
		return "", err
	}
	if requeue {
		if err := q.RequeueMLJob(ctx, &db.RequeueMLJobParams{
			VideoID:        id,
			Kind:           job.Kind,
			TranscriptHash: job.TranscriptHash,
			InputHash:      job.InputHash,
			ModelDigest:    job.ModelDigest,
			PromptVersion:  job.PromptVersion,
		}); err != nil {
			return "", err
		}
		if job.Priority > 0 {
			if err := q.PromoteMLJobByKey(ctx, &db.PromoteMLJobByKeyParams{
				VideoID:        id,
				Kind:           job.Kind,
				Priority:       job.Priority,
				TranscriptHash: job.TranscriptHash,
				InputHash:      job.InputHash,
				ModelDigest:    job.ModelDigest,
				PromptVersion:  job.PromptVersion,
			}); err != nil {
				return "", err
			}
		}
	}
	return "", commit()
}

func retryFullTranscribe(ctx context.Context, q *db.Queries, row *db.MlJob, explicit bool) error {
	if row == nil || q == nil || !transcription.RetryExistingTranscribe(explicit, row.Status) {
		return nil
	}
	if _, err := q.RetryMLJob(ctx, row.ID); err != nil {
		return err
	}
	return nil
}

func parseVideoUUID(s string) (pgtype.UUID, error) {
	var id pgtype.UUID
	if err := id.Scan(s); err != nil {
		return id, err
	}
	if !id.Valid {
		return id, fmt.Errorf("invalid uuid %q", s)
	}
	return id, nil
}
