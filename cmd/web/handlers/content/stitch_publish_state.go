package content

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/youtube"
)

var coverageRanges = regexp.MustCompile(`\[(-?\d+),(-?\d+)\)`)

func approvedProjectIDs(rows []*db.ListStitchReviewApprovedRow) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		if row != nil && row.ID.Valid {
			ids = append(ids, row.ID)
		}
	}
	return ids
}

func approvedPublishFacts(rows []*db.ListStitchReviewApprovedRow, holds []*db.ListApprovedYouTubeHoldsRow, spans []*db.ListApprovedSourceSpansRow, times []*db.ListApprovedCalendarTimesRow, now time.Time) map[string]approvedPublishFact {
	byHold := map[string][]youtube.PublishHold{}
	holdAt := map[string]time.Time{}
	for _, row := range holds {
		if row == nil || !row.ProjectID.Valid {
			continue
		}
		id := stitchReviewUUID(row.ProjectID)
		updated := galleryTime(row.UpdatedAt)
		byHold[id] = append(byHold[id], youtube.PublishHold{Status: row.Status, VideoID: row.YoutubeVideoID, UpdatedAt: updated, ReconcileOpen: row.ReconcileOpen})
		if prev, ok := holdAt[id]; !ok || (!updated.IsZero() && (prev.IsZero() || updated.Before(prev))) {
			holdAt[id] = updated
		}
	}
	bySource := map[string][]string{}
	for _, row := range spans {
		if row == nil || !row.ProjectID.Valid {
			continue
		}
		id := stitchReviewUUID(row.ProjectID)
		line := strings.TrimSpace(row.VideoTitle)
		if line == "" {
			line = stitchReviewUUID(row.VideoID)
		}
		if ranges := formatCoverageRanges(row.Coverage); ranges != "" {
			line += " " + ranges
		}
		bySource[id] = append(bySource[id], line)
	}
	byTime := map[string]time.Time{}
	for _, row := range times {
		if row == nil || !row.ProjectID.Valid || !row.PublishAt.Valid {
			continue
		}
		id := stitchReviewUUID(row.ProjectID)
		if _, ok := byTime[id]; ok {
			continue
		}
		byTime[id] = row.PublishAt.Time
	}
	facts := map[string]approvedPublishFact{}
	for _, row := range rows {
		if row == nil || !row.ID.Valid {
			continue
		}
		id := stitchReviewUUID(row.ID)
		fact := approvedPublishFact{Source: strings.Join(bySource[id], "; ")}
		state, _, video, blocked := youtube.ClassifyProjectPublish("", byHold[id], now)
		if blocked {
			fact.State = state
			fact.Hint = video
			fact.Reconcile = state == youtube.StateNeedsReconciliation
			if fact.Reconcile {
				fact.Age = formatHoldAge(holdAt[id], now)
			}
		} else if when, ok := byTime[id]; ok {
			fact.State = youtube.StateScheduledInRewind
			fact.When = when.UTC().Format("2006-01-02 15:04 UTC")
		}
		if when, ok := byTime[id]; ok && fact.When == "" {
			fact.When = when.UTC().Format("2006-01-02 15:04 UTC")
		}
		facts[id] = fact
	}
	return facts
}

func formatHoldAge(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := now.Sub(at)
	if d < time.Hour {
		return "under 1h"
	}
	if d < 48*time.Hour {
		hours := int(d.Hours())
		if hours < 1 {
			hours = 1
		}
		return fmt.Sprintf("%dh", hours)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func formatCoverageRanges(coverage string) string {
	matches := coverageRanges.FindAllStringSubmatch(coverage, 4)
	if len(matches) == 0 {
		return ""
	}
	parts := make([]string, 0, len(matches))
	for _, match := range matches {
		if len(match) != 3 {
			continue
		}
		start, end := parseRangeUS(match[1]), parseRangeUS(match[2])
		parts = append(parts, galleryDuration(start)+"–"+galleryDuration(end))
	}
	return strings.Join(parts, ", ")
}

func parseRangeUS(raw string) int64 {
	var n int64
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			if ch == '-' && n == 0 {
				continue
			}
			break
		}
		n = n*10 + int64(ch-'0')
	}
	return n
}
