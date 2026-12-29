package stitch

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

const (
	// CensorWordTimingCaption marks a stitch alignment job that used to time swears.
	// New work does not insert that job. Word times come from the arrival transcription.
	CensorWordTimingCaption = "censor-word-timing"
	// CensorWordTimingModel is the old alignment job identity. It is not a Whisper prompt.
	CensorWordTimingModel = "censor-word-timing-v1"
)

// CensorWordTimingKey is the one timing job key for a project.
func CensorWordTimingKey() string { return CensorWordTimingCaption }

// QueueCensorWordTiming does not queue a later timing pass. Word times are
// written by the transcription job that runs when the video arrives.
func QueueCensorWordTiming(context.Context, *db.DatabaseConnection, pgtype.UUID, pgtype.UUID, string) error {
	return nil
}

// RunCensorWordTimingJob finishes a leftover timing job without calling the aligner.
func RunCensorWordTimingJob(_ context.Context, store *Store, _ AlignmentClaim) (alignmentResult, error) {
	if store == nil {
		return alignmentResult{}, errors.New("censor word timing: store is required")
	}
	return alignmentResult{State: "censor_word_timing"}, nil
}
