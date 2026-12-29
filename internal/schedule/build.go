package schedule

import (
	"context"
	"time"

	"thirdcoast.systems/rewind/internal/calendar"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/timeline"
)

// EnsureTimelineBuilds creates review stitches for timeline series inside their lead time.
// The occurrence stays open until a person fills it with an approved project.
func EnsureTimelineBuilds(ctx context.Context, dbc *db.DatabaseConnection, now time.Time) error {
	cal := calendar.New(dbc)
	tl := timeline.New(dbc)
	if cal == nil || tl == nil {
		return nil
	}
	due, err := cal.TimelineBuildsDue(ctx, now)
	if err != nil {
		return err
	}
	for _, row := range due {
		topicID, _ := row.Filter["topic_id"].(string)
		if topicID == "" {
			slug, _ := row.Filter["topic_slug"].(string)
			if slug != "" {
				topicID, _ = tl.TopicIDBySlug(ctx, slug)
			}
		}
		if topicID == "" {
			continue
		}
		title := row.SeriesName
		if title == "" {
			title = "Timeline"
		}
		out, err := tl.StitchFromTimeline(ctx, nil, topicID, 8, title, 8, true, row.Format)
		if err != nil {
			continue
		}
		if err = cal.AttachOccurrenceBuild(ctx, row.OccurrenceID, out.ProjectID); err != nil {
			return err
		}
	}
	return nil
}
