package diarize

import (
	"context"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

const diarizeRegionPolicy = "audio-events-independent-v1"

// LoadRegions excludes manual skip ranges from speaker detection. Audio events
// stay optional and never gate diarization. The fingerprint stays stable so a
// running job is not discarded when a range is saved.
func LoadRegions(ctx context.Context, q *db.Queries, videoID pgtype.UUID, _ string) ([]Region, string, error) {
	if q == nil || !videoID.Valid {
		return nil, diarizeRegionPolicy, nil
	}
	rows, err := q.ListProcessingDeadzones(ctx, videoID)
	if err != nil {
		return nil, "", err
	}
	var regions []Region
	for _, row := range rows {
		if row == nil || !(row.EndSeconds > row.StartSeconds) {
			continue
		}
		regions = append(regions, Region{Start: row.StartSeconds, End: row.EndSeconds})
	}
	return regions, diarizeRegionPolicy, nil
}

// CurrentAnalysisFingerprint identifies the audio-independent diarization policy.
func CurrentAnalysisFingerprint(_ context.Context, _ *db.Queries, _ pgtype.UUID, _ string) (string, error) {
	return diarizeRegionPolicy, nil
}
