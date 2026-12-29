package transcription

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// ParseRepairTime reads seconds or HH:MM:SS. Minutes and seconds must be below 60.
func ParseRepairTime(raw string) (float64, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) > 3 {
		return 0, fmt.Errorf("invalid time")
	}
	var total float64
	for i, part := range parts {
		n, err := strconv.ParseFloat(part, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || (i > 0 && n >= 60) {
			return 0, fmt.Errorf("invalid time")
		}
		total = total*60 + n
	}
	if math.IsInf(total, 0) {
		return 0, fmt.Errorf("invalid time")
	}
	return total, nil
}

var (
	ErrRangeBusy     = errors.New("work is already queued")
	ErrNoTranscript  = errors.New("transcript not found")
	ErrVideoMissing  = errors.New("video not found")
	ErrRangeDuration = errors.New("end is outside the video duration")
)

// RepairRange is a guided transcription replacement, distinct from gap-only alignment.
type RepairRange struct {
	Start, End   float64
	Instructions string
}

func (r RepairRange) Validate() error {
	switch {
	case len(r.Instructions) > 4000:
		return errors.New("instructions must be at most 4000 bytes")
	case math.IsNaN(r.Start) || math.IsNaN(r.End) || math.IsInf(r.Start, 0) || math.IsInf(r.End, 0) || r.Start < 0:
		return errors.New("invalid time")
	case r.End <= r.Start:
		return errors.New("end must be greater than start")
	case r.End-r.Start > 3600:
		return errors.New("span is longer than 3600 seconds")
	}
	return nil
}

func (r RepairRange) check(id pgtype.UUID, state *db.TranscriptRangeStateRow) error {
	if err := r.Validate(); err != nil {
		return err
	}
	switch {
	case !id.Valid || state == nil:
		return ErrVideoMissing
	case state.DurationSeconds == nil || r.End > float64(*state.DurationSeconds):
		return ErrRangeDuration
	case state.Fingerprint == "":
		return ErrNoTranscript
	case state.Busy:
		return ErrRangeBusy
	}
	return nil
}

// Plan builds job parameters only after checking the request against the video.
func (r RepairRange) Plan(id pgtype.UUID, state *db.TranscriptRangeStateRow) (*db.EnqueueGenerationRetryParams, error) {
	if err := r.check(id, state); err != nil {
		return nil, err
	}
	return &db.EnqueueGenerationRetryParams{
		VideoID: id, Kind: plugin.KindTranscribe, TranscriptHash: state.Fingerprint,
		PromptVersion: "repair-v1:" + uuid.NewString(), RangeStart: &r.Start, RangeEnd: &r.End,
		RetryInstructions: strings.TrimSpace(r.Instructions), RepairTranscript: true,
	}, nil
}

func (r RepairRange) Prepare(ctx context.Context, q *db.Queries, id pgtype.UUID) (*db.EnqueueGenerationRetryParams, error) {
	state, err := LoadRangeState(ctx, q, id)
	if err != nil {
		return nil, err
	}
	return r.Plan(id, state)
}

func LoadRangeState(ctx context.Context, q *db.Queries, id pgtype.UUID) (*db.TranscriptRangeStateRow, error) {
	state, err := q.TranscriptRangeState(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrVideoMissing
	}
	if err != nil {
		return nil, err
	}
	return state, nil
}

// Confirmation ties a web preview to the exact range, guidance and transcript.
// The random job version changes on every request and is deliberately excluded.
func (r RepairRange) Confirmation(id pgtype.UUID, fingerprint string) string {
	payload := fmt.Sprintf("%s/%s/%x/%x/%s", id.String(), fingerprint, r.Start, r.End, strings.TrimSpace(r.Instructions))
	return fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
}

// QueueRangeRepair rechecks the preview after serializing competing requests.
// Never replace the caller's fingerprint with the hash of a newer transcript.
func QueueRangeRepair(ctx context.Context, dbc *db.DatabaseConnection, arg *db.EnqueueGenerationRetryParams) (*db.MlJob, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if arg == nil || arg.RangeStart == nil || arg.RangeEnd == nil || !arg.VideoID.Valid {
		return nil, errors.New("missing repair")
	}
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = q.LockVideoForContext(ctx, arg.VideoID); err != nil {
		return nil, err
	}
	r := RepairRange{Start: *arg.RangeStart, End: *arg.RangeEnd, Instructions: arg.RetryInstructions}
	state, err := LoadRangeState(ctx, q, arg.VideoID)
	if err != nil {
		return nil, err
	}
	if err := r.check(arg.VideoID, state); err != nil {
		return nil, err
	}
	if state.Fingerprint != arg.TranscriptHash {
		return nil, ErrTranscriptChanged
	}
	params := *arg
	params.Kind = plugin.KindTranscribe
	params.RepairTranscript = true
	job, err := q.EnqueueGenerationRetry(ctx, &params)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return job, nil
}
