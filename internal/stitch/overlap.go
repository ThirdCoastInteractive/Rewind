package stitch

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// SameWorkError is a refused create or edit. The other project is the one to open.
type SameWorkError struct {
	State     string
	ProjectID pgtype.UUID
	YouTubeID string
	OverlapUS int64
	ProjectUS int64
	OtherUS   int64
	StartUS   int64
	EndUS     int64
}

func (e *SameWorkError) Error() string {
	if e == nil {
		return "existing work"
	}
	if e.State == "overlap_needs_override" {
		return "alternate cut requires confirmation in Stitch or explicit user approval relayed by an agent for a staged edit"
	}
	return "this cut is already in another project"
}

// AllowedAction is what the caller may do next.
func (e *SameWorkError) AllowedAction() string {
	if e != nil && e.State == "overlap_needs_override" {
		return "stop"
	}
	return "open_project"
}

// RefuseSameWork compares the saved coverage with working, queued, approved,
// scheduled, and published projects. A person may confirm an alternate cut.
// The same work is refused for everyone. Unchanged source ranges are not checked.
func RefuseSameWork(ctx context.Context, tx pgx.Tx, project pgtype.UUID, before, after Document, actor Actor) error {
	return checkSameWork(ctx, tx, project, before, after, actor, nil)
}

func checkSameWork(ctx context.Context, tx pgx.Tx, project pgtype.UUID, before, after Document, actor Actor, alternate *AlternateCut) error {
	if tx == nil || !sourceRangesChanged(before, after) {
		if alternate != nil {
			return ErrConflict
		}
		return nil
	}
	q := db.New(tx)
	hit, err := q.GetStitchSameWork(ctx, project)
	if errors.Is(err, pgx.ErrNoRows) {
		if alternate != nil {
			return ErrConflict
		}
		return nil
	}
	if err != nil {
		return err
	}
	if hit.State == "overlap_needs_override" && (!botKind(actor.Kind) || alternate != nil) {
		if alternate != nil && (hit.ProjectID != alternate.Other || hit.OverlapUs != alternate.OverlapUS) {
			return ErrConflict
		}
		return q.RecordStitchOverlapOverride(ctx, &db.RecordStitchOverlapOverrideParams{ProjectID: project, ActorID: actor.ID})
	}
	return &SameWorkError{
		State: hit.State, ProjectID: hit.ProjectID, YouTubeID: hit.YoutubeVideoID,
		OverlapUS: hit.OverlapUs, ProjectUS: hit.ProjectUs, OtherUS: hit.OtherUs,
		StartUS: hit.RangeStartUs, EndUS: hit.RangeEndUs,
	}
}

func sourceRangesChanged(before, after Document) bool {
	return sourceSpanKey(before) != sourceSpanKey(after)
}

func sourceSpanKey(d Document) string {
	parts := make([]string, 0, len(d.Segments))
	for _, seg := range d.Segments {
		if seg.Type != "" && seg.Type != "video" && seg.Type != "clip" {
			continue
		}
		if strings.TrimSpace(seg.VideoID) == "" || seg.DurationUS <= 0 {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s:%d:%d", seg.VideoID, seg.SourceInUS, seg.DurationUS))
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}
