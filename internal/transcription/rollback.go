package transcription

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
)

var (
	ErrSnapshotMissing   = errors.New("transcript snapshot or its language track is unavailable")
	ErrTranscriptChanged = errors.New("transcript changed since preview")
)

const snapshotPrefix = "snapshot:"

// TranscriptRestore identifies the exact backup and track state shown at preview.
type TranscriptRestore struct {
	JobID        pgtype.UUID
	ExpectedHash string
}

func PreviewTranscriptRestore(ctx context.Context, dbc *db.DatabaseConnection, videoID, jobID pgtype.UUID, expectedHash string) (TranscriptRestore, error) {
	if dbc == nil || dbc.Pool == nil {
		return TranscriptRestore{}, errors.New("database unavailable")
	}
	plan, _, err := resolveRestore(ctx, dbc.Queries(ctx), videoID, jobID, expectedHash)
	return plan, err
}

// Confirm refuses incomplete web confirmations, including old links that
// selected the latest backup a second time.
func (p TranscriptRestore) Confirm(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) (string, error) {
	if !p.JobID.Valid || !strings.HasPrefix(p.ExpectedHash, snapshotPrefix) || len(p.ExpectedHash) != len(snapshotPrefix)+64 {
		return "", ErrTranscriptChanged
	}
	return RestoreTranscriptBackup(ctx, dbc, videoID, p.JobID, p.ExpectedHash)
}

// RestoreTranscriptBackup also supports direct MCP requests for a specific
// job or the latest snapshot, optionally guarded by a legacy fingerprint.
func RestoreTranscriptBackup(ctx context.Context, dbc *db.DatabaseConnection, videoID, jobID pgtype.UUID, expectedHash string) (string, error) {
	if dbc == nil || dbc.Pool == nil {
		return "", errors.New("database unavailable")
	}
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err := q.LockTranscriptRepair(ctx, videoID); err != nil {
		return "", err
	}
	plan, params, err := resolveRestore(ctx, q, videoID, jobID, expectedHash)
	if err != nil {
		return "", err
	}
	n, err := q.RestoreSavedTranscript(ctx, params)
	if err != nil {
		return "", err
	}
	if n != 1 {
		return "", ErrSnapshotMissing
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return plan.JobID.String(), nil
}

func resolveRestore(ctx context.Context, q *db.Queries, videoID, jobID pgtype.UUID, expectedHash string) (TranscriptRestore, *db.RestoreSavedTranscriptParams, error) {
	if !videoID.Valid {
		return TranscriptRestore{}, nil, errors.New("video_id is required")
	}
	row, err := q.TranscriptRestoreTarget(ctx, &db.TranscriptRestoreTargetParams{VideoID: videoID, JobID: jobID})
	if errors.Is(err, pgx.ErrNoRows) {
		return TranscriptRestore{}, nil, ErrSnapshotMissing
	}
	if err != nil {
		return TranscriptRestore{}, nil, fmt.Errorf("read transcript snapshot: %w", err)
	}
	plan := TranscriptRestore{JobID: row.JobID, ExpectedHash: snapshotPrefix + row.StateHash}
	if expectedHash != "" {
		current := plan.ExpectedHash
		if !strings.HasPrefix(expectedHash, snapshotPrefix) {
			current, err = q.GetTranscriptFingerprint(ctx, videoID)
			if err != nil {
				return TranscriptRestore{}, nil, err
			}
		}
		if current != expectedHash {
			return TranscriptRestore{}, nil, ErrTranscriptChanged
		}
	}
	params, err := decodeTranscriptSnapshot(row.Transcript)
	if err != nil {
		return TranscriptRestore{}, nil, err
	}
	params.VideoID = videoID
	return plan, params, nil
}

func decodeTranscriptSnapshot(raw []byte) (*db.RestoreSavedTranscriptParams, error) {
	var row struct {
		Lang string          `json:"lang"`
		Text string          `json:"text"`
		Raw  string          `json:"raw"`
		Cues json.RawMessage `json:"cues"`
	}
	if err := json.Unmarshal(raw, &row); err != nil || strings.TrimSpace(row.Lang) == "" {
		return nil, errors.New("transcript backup is unreadable")
	}
	params := &db.RestoreSavedTranscriptParams{Text: row.Text, Raw: row.Raw, Cues: row.Cues}
	if err := params.Lang.Scan(row.Lang); err != nil {
		return nil, err
	}
	// Older snapshots sometimes store the entire cue array as a JSON string.
	if len(row.Cues) > 0 && row.Cues[0] == '"' {
		var encoded string
		if err := json.Unmarshal(row.Cues, &encoded); err != nil {
			return nil, err
		}
		params.Cues = []byte(encoded)
	}
	var parsed []captions.Cue
	if err := json.Unmarshal(params.Cues, &parsed); err != nil || parsed == nil {
		return nil, errors.New("transcript backup cues are unreadable")
	}
	if strings.TrimSpace(params.Text) == "" {
		params.Text = captions.PlainText(parsed)
	}
	return params, nil
}
