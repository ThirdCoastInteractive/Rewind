package content

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wordalign"
)

// WarmReviewTimings resumes the waiting queue after a service restart. Once a
// revision is warm, opening it simply reads the measured source words.
func WarmReviewTimings(ctx context.Context, dbc *db.DatabaseConnection) {
	ctx = wordalign.BackgroundMeasurements(ctx)
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	complete := map[pgtype.UUID]int64{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if !wordalign.MeasurementQueueBusy() {
			projects, err := dbc.Queries(ctx).ListWaitingTimingProjects(ctx)
			if err != nil {
				if ctx.Err() == nil {
					slog.Warn("list review timing projects", "error", err)
				}
			} else {
				next := make(map[pgtype.UUID]int64, len(projects))
				for _, p := range projects {
					if ctx.Err() != nil {
						return
					}
					if rev, ok := complete[p.ID]; ok && rev == p.Revision {
						next[p.ID] = rev
						continue
					}
					if wordalign.MeasurementQueueBusy() {
						continue
					}
					live := stitchReviewLive(ctx, dbc, p.ID, p.Revision)
					if live.Error == "" && !live.Timeline.TimingPending {
						next[p.ID] = p.Revision
					}
				}
				complete = next
			}
		}
		timer.Reset(2 * time.Minute)
	}
}
