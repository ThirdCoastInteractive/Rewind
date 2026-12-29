package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

// ErrClipNotFound is returned when an archive id is not a clip row.
var ErrClipNotFound = errors.New("clip not found")

type clipHit struct {
	ID        string
	VideoID   string
	CreatedAt time.Time
	InProject bool
	Archived  bool
}

type archiveClipArgs struct {
	IDs              []string `json:"ids,omitempty" jsonschema:"Clip UUIDs. An unknown id is clip not found."`
	VideoID          string   `json:"video_id,omitempty" jsonschema:"Only clips from this video"`
	OlderThan        int      `json:"older_than,omitempty" jsonschema:"Only clips created more than this many days ago"`
	UnusedInProjects bool     `json:"unused_in_projects,omitempty" jsonschema:"Skip clips referenced by a stitch project"`
	DryRun           bool     `json:"dry_run,omitempty" jsonschema:"Return the count and ids and do not write"`
	Force            bool     `json:"force,omitempty" jsonschema:"Archive a clip even when a stitch project references it"`
}

type restoreClipArgs struct {
	IDs              []string `json:"ids,omitempty" jsonschema:"Clip UUIDs. An unknown id is clip not found."`
	VideoID          string   `json:"video_id,omitempty" jsonschema:"Only clips from this video"`
	OlderThan        int      `json:"older_than,omitempty" jsonschema:"Only clips created more than this many days ago"`
	UnusedInProjects bool     `json:"unused_in_projects,omitempty" jsonschema:"Skip clips referenced by a stitch project"`
	DryRun           bool     `json:"dry_run,omitempty" jsonschema:"Return the count and ids and do not write"`
}

type clipSource func(context.Context, archiveClipArgs) ([]clipHit, error)
type clipWrite func(context.Context, []string, bool) error

func registerClipArchiveTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	write := " Requires mcp:write. dry_run returns the count and ids and writes nothing. " + peoplePaneNote
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "archive_clips",
		Description: "Set archived_at on clips by id and/or by video_id, older_than days, and unused_in_projects. Does not delete clip rows or video rows. A clip referenced by a stitch project is refused unless force is true. An unknown id is clip not found." + write,
	}, archiveClips(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "restore_clips",
		Description: "Clear archived_at on clips by id and/or by the same filters as archive_clips. Does not delete clip rows or video rows. An unknown id is clip not found." + write,
	}, restoreClips(dbc))
}

func archiveClips(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *archiveClipArgs) (*mcpsdk.CallToolResult, any, error) {
	return runArchiveClips(dbc, false, nil, nil)
}

func restoreClips(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *restoreClipArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcpsdk.CallToolRequest, args *restoreClipArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &restoreClipArgs{}
		}
		return runArchiveClips(dbc, true, nil, nil)(ctx, req, &archiveClipArgs{
			IDs: args.IDs, VideoID: args.VideoID, OlderThan: args.OlderThan,
			UnusedInProjects: args.UnusedInProjects, DryRun: args.DryRun, Force: true,
		})
	}
}

func runArchiveClips(dbc *db.DatabaseConnection, restoring bool, source clipSource, write clipWrite) func(context.Context, *mcpsdk.CallToolRequest, *archiveClipArgs) (*mcpsdk.CallToolResult, any, error) {
	if source == nil {
		source = func(ctx context.Context, _ archiveClipArgs) ([]clipHit, error) {
			return loadClipHits(ctx, dbc)
		}
	}
	if write == nil {
		write = func(ctx context.Context, ids []string, restore bool) error {
			return writeClipArchive(ctx, dbc, ids, restore)
		}
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *archiveClipArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil {
			args = &archiveClipArgs{}
		}
		have, err := source(ctx, *args)
		if err != nil {
			return nil, nil, err
		}
		chosen, err := chooseClips(time.Now().UTC(), have, *args, restoring)
		if err != nil {
			return nil, nil, err
		}
		ids := make([]string, 0, len(chosen))
		for _, clip := range chosen {
			ids = append(ids, clip.ID)
		}
		body := map[string]any{
			"dry_run": args.DryRun,
			"count":   len(ids),
			"ids":     ids,
			"wrote":   false,
			"restore": restoring,
		}
		if args.DryRun {
			return jsonResult(body)
		}
		if len(ids) > 0 {
			if err := write(ctx, ids, restoring); err != nil {
				return nil, nil, err
			}
		}
		body["wrote"] = true
		return jsonResult(body)
	}
}

func chooseClips(now time.Time, have []clipHit, args archiveClipArgs, restoring bool) ([]clipHit, error) {
	if len(args.IDs) == 0 && strings.TrimSpace(args.VideoID) == "" && args.OlderThan <= 0 && !args.UnusedInProjects {
		return nil, errors.New("clip id or a filter is required")
	}
	if args.OlderThan < 0 {
		return nil, errors.New("older_than must be >= 0")
	}
	byID := make(map[string]clipHit, len(have))
	for _, clip := range have {
		byID[strings.ToLower(clip.ID)] = clip
	}
	var picked []clipHit
	seen := map[string]bool{}
	if len(args.IDs) > 0 {
		for _, id := range args.IDs {
			id = strings.TrimSpace(id)
			if _, err := uuid.Parse(id); err != nil {
				return nil, fmt.Errorf("invalid uuid")
			}
			clip, ok := byID[strings.ToLower(id)]
			if !ok {
				return nil, fmt.Errorf("%w", ErrClipNotFound)
			}
			key := strings.ToLower(clip.ID)
			if seen[key] {
				continue
			}
			seen[key] = true
			picked = append(picked, clip)
		}
	} else {
		picked = append(picked, have...)
	}
	var cutoff time.Time
	if args.OlderThan > 0 {
		cutoff = now.AddDate(0, 0, -args.OlderThan)
	}
	out := make([]clipHit, 0, len(picked))
	for _, clip := range picked {
		if strings.TrimSpace(args.VideoID) != "" && !strings.EqualFold(clip.VideoID, strings.TrimSpace(args.VideoID)) {
			continue
		}
		if !cutoff.IsZero() && !clip.CreatedAt.Before(cutoff) {
			continue
		}
		if args.UnusedInProjects && clip.InProject {
			continue
		}
		if len(args.IDs) == 0 {
			if restoring && !clip.Archived {
				continue
			}
			if !restoring && clip.Archived {
				continue
			}
		}
		out = append(out, clip)
	}
	if !restoring && !args.Force {
		for _, clip := range out {
			if clip.InProject {
				return nil, fmt.Errorf("clip %s is referenced by a stitch project", clip.ID)
			}
		}
	}
	return out, nil
}

func loadClipHits(ctx context.Context, dbc *db.DatabaseConnection) ([]clipHit, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	rows, err := sqlcQueries(dbc).ClipHit(ctx, nil)
	if err != nil {
		return nil, err
	}
	var out []clipHit
	for _, sqlcRow := range rows {
		var clip clipHit
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&clip.ID, sqlcRow.CID); err != nil {
				return err
			}
			if err := sqlcAssign(&clip.VideoID, sqlcRow.CVideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&clip.CreatedAt, sqlcRow.CreatedAt); err != nil {
				return err
			}
			if err := sqlcAssign(&clip.Archived, sqlcRow.Column4); err != nil {
				return err
			}
			if err := sqlcAssign(&clip.InProject, sqlcRow.Exists); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		out = append(out, clip)
	}
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []clipHit{}
	}
	return out, nil
}

func writeClipArchive(ctx context.Context, dbc *db.DatabaseConnection, ids []string, restore bool) error {
	if dbc == nil || dbc.Pool == nil {
		return fmt.Errorf("database unavailable")
	}
	parsed := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		next, err := uuid.Parse(id)
		if err != nil {
			return fmt.Errorf("invalid uuid")
		}
		parsed = append(parsed, next)
	}
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	idsPG := make([]pgtype.UUID, len(parsed))
	for i, id := range parsed {
		idsPG[i] = pgtype.UUID{Bytes: id, Valid: true}
	}
	q := db.New(tx)
	if restore {
		err = q.ClipArchiveRestore(ctx, idsPG)
	} else {
		err = q.ClipArchiveSet(ctx, idsPG)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
