package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

const clipReferencesInStitchSQL = `
SELECT EXISTS (
  SELECT 1
  FROM stitch_projects p
  WHERE EXISTS (
    SELECT 1 FROM jsonb_array_elements(
      CASE WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments' ELSE '[]'::jsonb END
    ) seg WHERE seg->>'clip_id' = $1
  ) OR EXISTS (
    SELECT 1 FROM jsonb_array_elements(
      CASE WHEN jsonb_typeof(p.segments) = 'array' THEN p.segments ELSE '[]'::jsonb END
    ) seg WHERE seg->>'clip_id' = $1
  ) OR EXISTS (
    SELECT 1 FROM jsonb_array_elements(
      CASE WHEN jsonb_typeof(p.legacy_snapshot) = 'array' THEN p.legacy_snapshot
           WHEN jsonb_typeof(p.legacy_snapshot->'segments') = 'array' THEN p.legacy_snapshot->'segments'
           ELSE '[]'::jsonb END
    ) seg WHERE seg->>'clip_id' = $1
  )
)`

func deleteClipsMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *deleteClipsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *deleteClipsArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &deleteClipsArgs{}
		}
		if err := requireDeleteConfirm(ctx, args.DryRun, args.ConfirmToken); err != nil {
			return nil, nil, err
		}
		if len(args.IDs) == 0 || len(args.IDs) > 100 {
			return nil, nil, fmt.Errorf("supply 1–100 explicit clip ids")
		}
		if err := requireDatabase(dbc); err != nil {
			return nil, nil, err
		}
		owner := tokenFrom(ctx).UserID
		ids, err := parseUniqueClipIDs(args.IDs)
		if err != nil {
			return nil, nil, err
		}
		tx, err := dbc.Begin(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer tx.Rollback(ctx)
		if err = lockStitchProjectReferences(ctx, tx); err != nil {
			return nil, nil, err
		}
		owned, err := ownedClipIDs(ctx, tx, ids, owner)
		if err != nil {
			return nil, nil, err
		}
		if len(owned) != len(ids) {
			return nil, nil, fmt.Errorf("clip not found or not owned")
		}
		used, err := clipsReferencedByProjects(ctx, tx, ids)
		if err != nil {
			return nil, nil, err
		}
		if args.DryRun {
			if len(used) > 0 {
				return jsonResult(map[string]any{"status": "refused", "dry_run": true, "count": 0, "ids": []string{}, "refused_ids": used, "wrote": false})
			}
			return jsonResult(map[string]any{"status": "would_delete", "dry_run": true, "count": len(owned), "ids": owned, "wrote": false})
		}
		if len(used) > 0 {
			return nil, nil, fmt.Errorf("clip %s is referenced by a remaining stitch project", used[0])
		}
		if err = sqlcQueries(tx).StitchDeleteDeleteClipsMCPArgs(ctx, ids, owner); err != nil {
			return nil, nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"status": "deleted", "dry_run": false, "count": len(owned), "ids": owned, "wrote": true})
	}
}

func deleteStitchProjectMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchProjectConfirmArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *stitchProjectConfirmArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil || !args.Confirm {
			return nil, nil, fmt.Errorf("confirm must be true to delete a stitch project")
		}
		user, project, err := ownedStitchProjectID(ctx, dbc, args.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		deletedClips, err := deleteStitchProjectAndOrphans(ctx, dbc, user, project, args.DeleteOrphanClips)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"project_id": uuidString(project), "deleted": true, "delete_orphan_clips": args.DeleteOrphanClips, "deleted_clip_ids": deletedClips})
	}
}

func deleteStitchProjectAndOrphans(ctx context.Context, dbc *db.DatabaseConnection, owner, project pgtype.UUID, deleteOrphans bool) ([]string, error) {
	if err := requireDatabase(dbc); err != nil {
		return nil, err
	}
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err = lockStitchProjectReferences(ctx, tx); err != nil {
		return nil, err
	}
	var document, segments, legacySnapshot []byte
	err = func() error {
		v, err := sqlcQueries(tx).StitchDeleteDeleteStitchProjectAndOrphansArgs(ctx, project, owner)
		if err != nil {
			return err
		}
		if v == nil {
			return stitch.ErrNotFound
		}
		if v.ReviewStatus == stitch.ReviewReady || v.ReviewStatus == stitch.ReviewUpload {
			return fmt.Errorf("a person handles projects in review or approved")
		}
		if err = sqlcAssign(&document, v.Document); err != nil {
			return err
		}
		if err = sqlcAssign(&segments, v.Segments); err != nil {
			return err
		}
		if err = sqlcAssign(&legacySnapshot, v.LegacySnapshot); err != nil {
			return err
		}
		return nil
	}()
	if errorsIsNoRows(err) {
		return nil, stitch.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	candidateIDs := projectClipIDs(document, segments, legacySnapshot)
	ct, err := sqlcQueries(tx).StitchDeleteDeleteStitchProjectAndOrphans2Args(ctx, project, owner)
	if err != nil {
		return nil, err
	}
	if ct != 1 {
		return nil, stitch.ErrNotFound
	}
	var deleted []string
	if deleteOrphans && len(candidateIDs) > 0 {
		owned, err := ownedClipIDs(ctx, tx, candidateIDs, owner)
		if err != nil {
			return nil, err
		}
		used, err := clipsReferencedByProjects(ctx, tx, candidateIDs)
		if err != nil {
			return nil, err
		}
		usedSet := map[string]bool{}
		for _, id := range used {
			usedSet[id] = true
		}
		var orphanUUIDs []uuid.UUID
		for _, id := range owned {
			if usedSet[id] {
				continue
			}
			parsed, parseErr := uuid.Parse(id)
			if parseErr != nil {
				return nil, parseErr
			}
			orphanUUIDs = append(orphanUUIDs, parsed)
			deleted = append(deleted, id)
		}
		if len(orphanUUIDs) > 0 {
			if err = sqlcQueries(tx).StitchDeleteDeleteStitchProjectAndOrphans3Args(ctx, orphanUUIDs, owner); err != nil {
				return nil, err
			}
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	sort.Strings(deleted)
	return deleted, nil
}

func lockStitchProjectReferences(ctx context.Context, tx pgx.Tx) error {
	// EXCLUSIVE conflicts with row-locking reads as well as writes, preventing
	// a concurrent editor from holding a project row lock while waiting to write.
	_, err := tx.Exec(ctx, `LOCK TABLE stitch_projects IN EXCLUSIVE MODE`)
	return err
}

func parseUniqueClipIDs(raw []string) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, 0, len(raw))
	seen := map[uuid.UUID]bool{}
	for _, value := range raw {
		id, err := uuid.Parse(strings.TrimSpace(value))
		if err != nil {
			return nil, fmt.Errorf("invalid clip uuid")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func ownedClipIDs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, owner pgtype.UUID) ([]string, error) {
	rows, err := sqlcQueries(tx).StitchDeleteOwnedClipIDsArgs(ctx, ids, owner)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, sqlcRow := range rows {
		var id string
		if err = sqlcAssign(&id, sqlcRow); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, err
}

func clipsReferencedByProjects(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]string, error) {
	var used []string
	for _, id := range ids {
		var referenced bool
		if err := tx.QueryRow(ctx, clipReferencesInStitchSQL, id.String()).Scan(&referenced); err != nil {
			return nil, err
		}
		if referenced {
			used = append(used, id.String())
		}
	}
	sort.Strings(used)
	return used, nil
}

func projectClipIDs(document, segments, legacySnapshot []byte) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	add := func(raw []byte) {
		var value any
		if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
			return
		}
		var list []any
		switch typed := value.(type) {
		case []any:
			list = typed
		case map[string]any:
			if nested, ok := typed["segments"].([]any); ok {
				list = nested
			}
		}
		for _, entry := range list {
			segment, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			value, ok := segment["clip_id"].(string)
			if !ok || strings.TrimSpace(value) == "" {
				continue
			}
			id, err := uuid.Parse(strings.TrimSpace(value))
			if err == nil {
				seen[id] = true
			}
		}
	}
	add(document)
	add(segments)
	add(legacySnapshot)
	out := make([]uuid.UUID, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	return out
}

func errorsIsNoRows(err error) bool { return err == pgx.ErrNoRows }
