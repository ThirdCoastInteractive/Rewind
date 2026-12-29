package contextwindow

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
)

// PrefixPromptVersion is the open-download context identity.
// It must not use PromptVersion as a prefix. A succeeded prefix set would
// otherwise satisfy the close pass, and that full run would never queue.
const PrefixPromptVersion = "context-open-prefix-v1"

func prefixPrompt(version string) bool {
	return version == PrefixPromptVersion || strings.HasPrefix(version, PrefixPromptVersion+":")
}

func fullFilePrompt(version string) bool {
	if prefixPrompt(version) {
		return false
	}
	return strings.HasPrefix(version, PromptVersion)
}

// FreshPrefixPromptVersion is a new open-download context identity.
// The worker keeps it, so it does not attach to the full-file prompt.
func FreshPrefixPromptVersion() string {
	return PrefixPromptVersion + ":retry:" + uuid.NewString()
}

// PrefixEligible reports whether cues have landed inside playable_through
// while a download is still open. It does not call the full-file ready gate
// and does not treat that prefix as a finished file.
func PrefixEligible(ingestOpen bool, playableThrough *float64, cues []byte) bool {
	if !ingestOpen {
		return false
	}
	_, ok := landedCues(playableThrough, cues)
	return ok
}

func landedCues(playable *float64, cuesJSON []byte) ([]captions.Cue, bool) {
	if playable == nil || math.IsNaN(*playable) || math.IsInf(*playable, 0) || *playable <= 0 {
		return nil, false
	}
	var cues []captions.Cue
	if json.Unmarshal(cuesJSON, &cues) != nil || len(cues) == 0 {
		return nil, false
	}
	landed := make([]captions.Cue, 0, len(cues))
	for _, cue := range cues {
		if !cueLanded(cue, *playable) {
			continue
		}
		landed = append(landed, cue)
	}
	if len(landed) == 0 || captions.SilenceOnly(landed) {
		return nil, false
	}
	return landed, true
}

func cueLanded(cue captions.Cue, limit float64) bool {
	if math.IsNaN(cue.Start) || math.IsNaN(cue.End) || math.IsInf(cue.Start, 0) || math.IsInf(cue.End, 0) {
		return false
	}
	if cue.End <= cue.Start || cue.End > limit || captions.IsSilencePlaceholder(cue.Text) {
		return false
	}
	return true
}

func landedCuesJSON(playable *float64, cuesJSON []byte) []byte {
	cues, ok := landedCues(playable, cuesJSON)
	if !ok {
		return nil
	}
	raw, err := json.Marshal(cues)
	if err != nil {
		return nil
	}
	return raw
}

// EnqueuePrefix queues context for cues that have landed inside playable_through.
// A closed download queues nothing here. The full-file pass stays on Enqueue.
func EnqueuePrefix(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) error {
	if dbc == nil {
		return nil
	}
	return EnqueuePrefixQueries(ctx, dbc.Queries(ctx), videoID)
}

// EnqueuePrefixQueries is EnqueuePrefix for a caller that already holds Queries.
func EnqueuePrefixQueries(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	if q == nil || !videoID.Valid {
		return nil
	}
	transcript, err := q.GetVideoTranscript(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && transcript == nil) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(transcript.Cues) == 0 {
		return nil
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && video == nil) {
		return nil
	}
	if err != nil {
		return err
	}
	if !video.IngestOpen {
		return nil
	}
	return enqueueOpenPrefix(ctx, q, videoID, video, transcript)
}
