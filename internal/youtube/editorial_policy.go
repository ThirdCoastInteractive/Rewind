package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/clipjudge"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

// ErrEditorialUnchecked means the exact cut has no current editorial evidence.
var ErrEditorialUnchecked = errors.New("editorial readiness unchecked")

// ValidateShortsEditorialReadiness checks judgments for the actual cut, never
// an overlapping search hit or a longer window whose payoff was trimmed away.
func ValidateShortsEditorialReadiness(ctx context.Context, dbc *db.DatabaseConnection, doc stitch.Document, options stitch.RenderOptions) error {
	cuts := stitch.ExportSourceCuts(doc, options)
	if len(cuts) == 0 {
		return fmt.Errorf("Shorts publication requires source-backed editorial evidence")
	}
	for _, cut := range cuts {
		var id pgtype.UUID
		if err := id.Scan(cut.VideoID); err != nil {
			return err
		}
		raw, err := dbc.Queries(ctx).GetPublishClipJudgment(ctx, &db.GetPublishClipJudgmentParams{VideoID: id, StartTs: cut.SourceStart, EndTs: cut.SourceStart + cut.Duration, Tolerance: 1/math.Max(1, doc.FPS) + .000001, RubricVersion: clipjudge.RubricVersion})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: Shorts cut %s %.2f–%.2f has no current editorial judgment; create or adjust its Context Window to these exact bounds and let clip judgment finish before publishing", ErrEditorialUnchecked, cut.VideoID, cut.SourceStart, cut.SourceStart+cut.Duration)
		}
		if err != nil {
			return err
		}
		if err := validateEditorialJudgment(raw); err != nil {
			return fmt.Errorf("Shorts cut %.2f–%.2f: %w", cut.SourceStart, cut.SourceStart+cut.Duration, err)
		}
	}
	return nil
}

func validateEditorialJudgment(raw []byte) error {
	var result clipjudge.Result
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("editorial evidence is unreadable")
	}
	if err := result.Validate(); err != nil {
		return fmt.Errorf("editorial evidence is incomplete: %w", err)
	}
	for _, key := range []string{"standalone", "payoff", "hook", "interesting"} {
		a := result.Answers[key]
		if a.Score <= .5 || a.Confidence < .5 {
			return fmt.Errorf("editorial check %s is weak or uncertain; improve the selection and refresh its judgment", key)
		}
	}
	return nil
}
