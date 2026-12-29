// Package discarditem resolves stored creative items to source identities and ranges.
package discarditem

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
	"thirdcoast.systems/rewind/internal/stitch"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// Resolved describes the owner, source, and source-time range for a stored item.
type Resolved struct {
	ItemIdentity   string
	OwnerID        string
	SourceVideoID  uuid.UUID
	StartUS        int64
	EndUS          int64
	LayoutIdentity string
}

// ResolveStored resolves an item and closes its read transaction.
func ResolveStored(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, itemType, itemIdentity string) ([]Resolved, error) {
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	items, err := ResolveStoredTx(ctx, tx, dbc, owner, itemType, itemIdentity)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return items, nil
}

// ResolveStoredTx resolves a stored item in a caller-owned transaction and locks its source rows.
func ResolveStoredTx(ctx context.Context, tx pgx.Tx, dbc *db.DatabaseConnection, owner pgtype.UUID, itemType, itemIdentity string) ([]Resolved, error) {
	itemType, itemIdentity = strings.TrimSpace(itemType), strings.TrimSpace(itemIdentity)
	if itemType == "moment" {
		return nil, fmt.Errorf("moments require an explicit source range")
	}
	if itemType == "clip" {
		clipID, err := uuid.Parse(itemIdentity)
		if err != nil {
			return nil, fmt.Errorf("item_identity must be a clip UUID")
		}
		id := pgtype.UUID{Bytes: clipID, Valid: true}
		if _, err = tx.Exec(ctx, `SELECT id FROM clips WHERE id=$1 FOR UPDATE`, id); err != nil {
			return nil, err
		}
		clip, err := db.New(tx).GetClip(ctx, id)
		if err != nil {
			return nil, err
		}
		if clip.CreatedBy != owner {
			return nil, fmt.Errorf("clip access denied")
		}
		return []Resolved{{ItemIdentity: itemIdentity, OwnerID: clip.CreatedBy.String(), SourceVideoID: uuid.UUID(clip.VideoID.Bytes), StartUS: int64(clip.StartTs * 1e6), EndUS: int64(clip.EndTs * 1e6)}}, nil
	}
	projectIdentity, segmentID := itemIdentity, ""
	if itemType == "segment" || itemType == "layout" {
		parts := strings.SplitN(itemIdentity, "#", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("item_identity must be projectUUID#segmentID")
		}
		projectIdentity, segmentID = parts[0], parts[1]
	}
	if itemType != "project" && itemType != "segment" && itemType != "layout" {
		return nil, fmt.Errorf("stored item type must be clip, segment, project, or layout")
	}
	projectID, err := uuid.Parse(projectIdentity)
	if err != nil {
		return nil, fmt.Errorf("item_identity must be a project UUID")
	}
	projectPG := pgtype.UUID{Bytes: projectID, Valid: true}
	effectiveOwner, err := stitch.NewStore(dbc).ResolveOwner(ctx, owner, projectPG)
	if err != nil {
		return nil, err
	}
	var raw []byte
	err = func() error {
		v, err := sqlcQueries(tx).ResolveResolveStoredTx2Args(ctx, projectPG, effectiveOwner)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return nil, err
	}
	var doc stitch.Document
	if err = json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if itemType == "project" {
		return projectRanges(ctx, tx, doc, projectIdentity, effectiveOwner.String())
	}
	for _, seg := range doc.Segments {
		if seg.ID != segmentID {
			continue
		}
		if seg.ExportJobID != "" {
			return nil, fmt.Errorf("segment %q uses nested export source that cannot be resolved for discard", seg.ID)
		}
		if seg.VideoID == "" && seg.ClipID != "" {
			clipID, e := uuid.Parse(seg.ClipID)
			if e != nil {
				return nil, fmt.Errorf("segment has invalid clip id")
			}
			clipPG := pgtype.UUID{Bytes: clipID, Valid: true}
			if _, e = tx.Exec(ctx, `SELECT id FROM clips WHERE id=$1 FOR UPDATE`, clipPG); e != nil {
				return nil, e
			}
			clip, e := db.New(tx).GetClip(ctx, clipPG)
			if e != nil {
				return nil, e
			}
			seg.VideoID = clip.VideoID.String()
			if seg.SourceInUS == 0 {
				seg.SourceInUS = int64(clip.StartTs * 1e6)
			}
			if seg.DurationUS <= 0 {
				seg.DurationUS = int64(clip.Duration * 1e6)
			}
		}
		if seg.VideoID == "" || seg.DurationUS <= 0 {
			return nil, fmt.Errorf("segment %q has unresolvable source provenance", seg.ID)
		}
		source, e := uuid.Parse(seg.VideoID)
		if e != nil {
			return nil, fmt.Errorf("segment %q has an invalid source video id", seg.ID)
		}
		resolved := Resolved{ItemIdentity: itemIdentity, OwnerID: effectiveOwner.String(), SourceVideoID: source, StartUS: seg.SourceInUS, EndUS: seg.SourceInUS + seg.DurationUS}
		if itemType == "layout" {
			if seg.Layout == nil {
				return nil, fmt.Errorf("segment has no layout to discard")
			}
			b, e := json.Marshal(seg.Layout)
			if e != nil {
				return nil, e
			}
			resolved.LayoutIdentity = discard.CanonicalLayoutIdentity(b)
		}
		return []Resolved{resolved}, nil
	}
	return nil, fmt.Errorf("segment %q not found in project", segmentID)
}

func projectRanges(ctx context.Context, tx pgx.Tx, doc stitch.Document, projectIdentity, ownerID string) ([]Resolved, error) {
	// Resolve every legacy clip reference under locks acquired in one stable
	// order, matching Stitch edit guards that may touch the same clips.
	clipIDs := make(map[uuid.UUID]struct{})
	for _, seg := range doc.Segments {
		if seg.Type == "title" || seg.Type == "gap" || seg.VideoID != "" || seg.ClipID == "" {
			continue
		}
		id, err := uuid.Parse(seg.ClipID)
		if err != nil {
			return nil, fmt.Errorf("project segment %q has invalid clip id", seg.ID)
		}
		clipIDs[id] = struct{}{}
	}
	orderedClipIDs := make([]uuid.UUID, 0, len(clipIDs))
	for id := range clipIDs {
		orderedClipIDs = append(orderedClipIDs, id)
	}
	sort.Slice(orderedClipIDs, func(i, j int) bool { return orderedClipIDs[i].String() < orderedClipIDs[j].String() })
	for _, id := range orderedClipIDs {
		key := pgtype.UUID{Bytes: id, Valid: true}
		var locked pgtype.UUID
		if err := func() error {
			v, err := sqlcQueries(tx).ResolveProjectRangesArgs(ctx, key)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&locked, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
	}
	out := make([]Resolved, 0, len(doc.Segments))
	for _, seg := range doc.Segments {
		if seg.Type == "title" || seg.Type == "gap" {
			continue
		}
		if seg.ExportJobID != "" {
			return nil, fmt.Errorf("project segment %q uses nested export source that cannot be resolved for discard", seg.ID)
		}
		if seg.VideoID == "" && seg.ClipID != "" {
			clipID, err := uuid.Parse(seg.ClipID)
			if err != nil {
				return nil, fmt.Errorf("project segment %q has invalid clip id", seg.ID)
			}
			clipPG := pgtype.UUID{Bytes: clipID, Valid: true}
			clip, err := db.New(tx).GetClip(ctx, clipPG)
			if err != nil {
				return nil, err
			}
			seg.VideoID = clip.VideoID.String()
			if seg.SourceInUS == 0 {
				seg.SourceInUS = int64(clip.StartTs * 1e6)
			}
			if seg.DurationUS <= 0 {
				seg.DurationUS = int64(clip.Duration * 1e6)
			}
		}
		if seg.VideoID == "" {
			return nil, fmt.Errorf("project segment %q has unresolvable source provenance", seg.ID)
		}
		if seg.DurationUS <= 0 {
			return nil, fmt.Errorf("project segment %q has no source duration", seg.ID)
		}
		source, err := uuid.Parse(seg.VideoID)
		if err != nil {
			return nil, fmt.Errorf("segment %q has an invalid source video id", seg.ID)
		}
		out = append(out, Resolved{ItemIdentity: projectIdentity + "#" + seg.ID, OwnerID: ownerID, SourceVideoID: source, StartUS: seg.SourceInUS, EndUS: seg.SourceInUS + seg.DurationUS})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("project has no resolvable source ranges")
	}
	return out, nil
}

// SourceIDs returns the distinct source videos referenced directly or through clips in a Stitch document.
func SourceIDs(ctx context.Context, dbc *db.DatabaseConnection, doc stitch.Document) ([]uuid.UUID, error) {
	ids := make(map[uuid.UUID]struct{})
	clipIDs := make([]pgtype.UUID, 0)
	seenClips := make(map[string]bool)
	for _, seg := range doc.Segments {
		if strings.TrimSpace(seg.VideoID) != "" {
			id, err := uuid.Parse(seg.VideoID)
			if err != nil {
				return nil, fmt.Errorf("segment %q has an invalid source video id", seg.ID)
			}
			ids[id] = struct{}{}
		}
		if strings.TrimSpace(seg.ClipID) != "" && !seenClips[seg.ClipID] {
			id, err := uuid.Parse(seg.ClipID)
			if err != nil {
				return nil, fmt.Errorf("segment %q has an invalid clip id", seg.ID)
			}
			seenClips[seg.ClipID] = true
			clipIDs = append(clipIDs, pgtype.UUID{Bytes: id, Valid: true})
		}
	}
	if len(clipIDs) > 0 {
		rows, err := sqlcQueries(dbc).ResolveSourceIDsArgs(ctx, clipIDs)
		if err != nil {
			return nil, err
		}
		for _, sqlcRow := range rows {
			var id pgtype.UUID
			if err = sqlcAssign(&id, sqlcRow); err != nil {
				return nil, err
			}
			if id.Valid {
				ids[uuid.UUID(id.Bytes)] = struct{}{}
			}
		}
		if err != nil {
			return nil, err
		}
	}
	out := make([]uuid.UUID, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out, nil
}
