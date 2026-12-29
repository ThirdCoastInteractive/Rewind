package stitch

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Initialize only new self-hosted cuts. Keep the runtime treatment, but
// resolve whether to apply it from the actual shows heard in this edit.
func initializeShowCensor(ctx context.Context, q *db.Queries, doc *Document) error {
	if plugin.LiveIngest() != nil {
		return nil
	}
	treatment := censor.FromRuntime(ctx)
	if doc.Settings.Censor != nil {
		treatment = *doc.Settings.Censor
	}
	treatment.Enabled = true
	if ids, known := censorSourceIDs(*doc); known {
		allowed, err := q.AllSourcesAllowUncensored(ctx, ids)
		if err != nil {
			return err
		}
		treatment.Enabled = !allowed
	}
	doc.Settings.Censor = &treatment
	return treatment.Valid()
}

// ExportCensorEnabled requires censoring unless all source shows explicitly
// allow uncensored exports. Mixed and unlinked sources keep the requirement.
func ExportCensorEnabled(ctx context.Context, dbc *db.DatabaseConnection, doc Document) (bool, error) {
	ids, known := censorSourceIDs(doc)
	if !known || dbc == nil || dbc.Pool == nil {
		return true, nil
	}
	allowed, err := dbc.Queries(ctx).AllSourcesAllowUncensored(ctx, ids)
	return !allowed, err
}

func censorSourceIDs(doc Document) ([]pgtype.UUID, bool) {
	seen := map[pgtype.UUID]bool{}
	var ids []pgtype.UUID
	add := func(raw string) bool {
		var id pgtype.UUID
		if err := id.Scan(raw); err != nil || !id.Valid {
			return false
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
		return true
	}
	for _, segment := range doc.Segments {
		if segment.Type == "gap" || segment.Type == "title" {
			continue
		}
		if !add(segment.VideoID) {
			return nil, false
		}
	}
	for i, track := range doc.Tracks {
		if TrackHeard(doc.Tracks, i) {
			for _, clip := range track.Clips {
				if !add(clip.VideoID) {
					return nil, false
				}
			}
		}
	}
	return ids, len(ids) > 0
}

// ProjectExportCensorEnabled reads the project document without enabling it.
func (s *Store) ProjectExportCensorEnabled(ctx context.Context, viewer, project pgtype.UUID) (bool, error) {
	if s == nil || s.db == nil {
		return true, nil
	}
	snap, err := s.ReadSnapshot(ctx, viewer, project)
	if errors.Is(err, ErrDisabled) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	return ExportCensorEnabled(ctx, s.db, snap.Document)
}

func forceCensorOff(o RenderOptions) RenderOptions {
	base := censor.Options{}
	if o.Censor != nil {
		base = *o.Censor
	}
	base.Enabled = false
	o.Censor = &base
	return o
}
