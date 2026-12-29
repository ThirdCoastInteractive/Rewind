package db

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
)

// NotifyVideoTranscript publishes videoID on the video_transcripts channel.
// Callers that already stored the caption row ignore the error.
// The payload is the video id in standard UUID text.
func NotifyVideoTranscript(ctx context.Context, q *Queries, videoID pgtype.UUID) error {
	if q == nil || q.db == nil {
		return errors.New("nil queries")
	}
	_, err := q.NotifyVideoTranscript(ctx, videoID.String())
	return err
}
