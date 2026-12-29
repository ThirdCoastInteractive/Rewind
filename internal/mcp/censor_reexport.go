package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

type censorReexportArgs struct {
	ProjectIDs []string `json:"project_ids" jsonschema:"Stitch project ids to export again."`
	Priority   *int     `json:"priority,omitempty" jsonschema:"Default priority 500. Lower number renders first: 1 = top, 900 = bottom."`
	DryRun     *bool    `json:"dry_run,omitempty" jsonschema:"Default true. When true, nothing is queued."`
}

// censorExportBackend queues one fresh stitch export. Tests pass a stub.
type censorExportBackend interface {
	Prepare(ctx context.Context, viewer, project pgtype.UUID, write bool) (revision int64, base stitch.RenderOptions, err error)
	QueueExportFresh(ctx context.Context, viewer, project pgtype.UUID, revision int64, key string, opts stitch.RenderOptions, priority int) (stitch.RenderJob, error)
}

type dbCensorExport struct {
	dbc *db.DatabaseConnection
}

func censorReexport(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *censorReexportArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *censorReexportArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil {
			in = &censorReexportArgs{}
		}
		priority := 0
		if in.Priority != nil {
			priority = *in.Priority
		}
		dry := dryRunOn(in.DryRun)
		batch, err := reexportWithCensor(ctx, dbCensorExport{dbc: dbc}, in.ProjectIDs, priority, dry)
		if err != nil {
			return nil, nil, err
		}
		body, err := censorReexportResult(priority, dry, batch.IDs, in.ProjectIDs, batch.Items)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(body)
	}
}

// CensorReexportItem is one project's queue receipt. Error is set when that
// project was not queued. Other projects in the same call still queue.
type CensorReexportItem struct {
	ProjectID string `json:"project_id"`
	ExportID  string `json:"export_id,omitempty"`
	Error     string `json:"error,omitempty"`
}

type censorReexportBatch struct {
	IDs   []string
	Items []CensorReexportItem
}

func censorReexportResult(priority int, dry bool, ids, projectIDs []string, items []CensorReexportItem) (map[string]any, error) {
	shown, err := censorReexportPriority(priority)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []CensorReexportItem{}
	}
	body := map[string]any{
		"dry_run":    dry,
		"priority":   shown,
		"queued_ids": ids,
		"results":    items,
	}
	if dry {
		body["status"] = wouldEnqueue
		body["project_ids"] = projectIDs
	}
	return body, nil
}

// ReexportWithCensor queues a fresh export of each project's current revision.
// Censor is turned on. Priority 0 means 500, and that value is stored on the new stitch job.
// dryRun writes nothing and returns no ids.
func ReexportWithCensor(ctx context.Context, dbc *db.DatabaseConnection, projectIDs []string, priority int, dryRun bool) ([]string, error) {
	batch, err := reexportWithCensor(ctx, dbCensorExport{dbc: dbc}, projectIDs, priority, dryRun)
	if err != nil {
		return nil, err
	}
	return batch.IDs, nil
}

// ReexportWithCensorForUser queues as a signed-in browser user.
// The MCP tool keeps its own write check in ReexportWithCensor.
func ReexportWithCensorForUser(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, projectIDs []string, priority int, dryRun bool) ([]string, error) {
	items, err := ReexportItemsForUser(ctx, dbc, owner, projectIDs, priority, dryRun)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if item.ExportID != "" {
			ids = append(ids, item.ExportID)
		}
	}
	return ids, nil
}

// ReexportItemsForUser queues as a signed-in browser user and returns one receipt per project.
// A project that cannot be queued is a receipt with Error set. Other projects still queue.
func ReexportItemsForUser(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, projectIDs []string, priority int, dryRun bool) ([]CensorReexportItem, error) {
	if !owner.Valid {
		return nil, fmt.Errorf("authentication required")
	}
	batch, err := reexportOwned(ctx, dbCensorExport{dbc: dbc}, owner, projectIDs, priority, dryRun)
	if err != nil {
		return nil, err
	}
	return batch.Items, nil
}

func reexportWithCensor(ctx context.Context, backend censorExportBackend, projectIDs []string, priority int, dryRun bool) (censorReexportBatch, error) {
	if tokenFrom(ctx) == nil {
		return censorReexportBatch{}, fmt.Errorf("authentication required")
	}
	if !dryRun {
		if err := requireWrite(ctx); err != nil {
			return censorReexportBatch{}, err
		}
	}
	return reexportOwned(ctx, backend, tokenFrom(ctx).UserID, projectIDs, priority, dryRun)
}

func reexportOwned(ctx context.Context, backend censorExportBackend, owner pgtype.UUID, projectIDs []string, priority int, dryRun bool) (censorReexportBatch, error) {
	priority, err := censorReexportPriority(priority)
	if err != nil {
		return censorReexportBatch{}, err
	}
	if len(projectIDs) == 0 {
		return censorReexportBatch{}, fmt.Errorf("project_ids is required")
	}
	opt := censor.FromRuntime(ctx)
	opt.Enabled = true
	opt.Normalize()
	batch := censorReexportBatch{IDs: []string{}, Items: []CensorReexportItem{}}
	for _, raw := range projectIDs {
		item := CensorReexportItem{ProjectID: strings.TrimSpace(raw)}
		id, parseErr := parseUUID(raw)
		if parseErr != nil {
			item.Error = "not found"
			batch.Items = append(batch.Items, item)
			continue
		}
		item.ProjectID = uuidString(id)
		rev, base, prepErr := backend.Prepare(ctx, owner, id, !dryRun)
		if prepErr != nil {
			item.Error = prepErr.Error()
			batch.Items = append(batch.Items, item)
			continue
		}
		base = applyCensorReexportOptions(base, opt)
		if dryRun {
			batch.Items = append(batch.Items, item)
			continue
		}
		job, queueErr := backend.QueueExportFresh(ctx, owner, id, rev, "censor-reexport:"+uuid.NewString(), base, priority)
		if job.ID.Valid {
			item.ExportID = uuidString(job.ID)
			batch.IDs = append(batch.IDs, item.ExportID)
		}
		if queueErr != nil {
			item.Error = queueErr.Error()
		}
		batch.Items = append(batch.Items, item)
	}
	return batch, nil
}

// censorReexportPriority maps 0 to 500. Any other caller value is kept,
// including numbers under 200. The queue accepts 1 through 1000.
func censorReexportPriority(priority int) (int, error) {
	if priority == 0 {
		priority = 500
	}
	if priority < 1 || priority > 1000 {
		return 0, fmt.Errorf("priority must be from 1 to 1000")
	}
	return priority, nil
}

func applyCensorReexportOptions(base stitch.RenderOptions, opt censor.Options) stitch.RenderOptions {
	if strings.TrimSpace(base.Format) == "" {
		base.Format = "mp4"
	}
	if strings.TrimSpace(base.Quality) == "" {
		base.Quality = "high"
	}
	if strings.TrimSpace(base.CaptionMode) == "" {
		base.CaptionMode = "none"
	}
	if base.CaptionMode != "burn" {
		base.WordHighlight = false
	}
	base.Scope = "all"
	base.StartUS = 0
	base.EndUS = 0
	base.FrameTimeUS = 0
	saved := opt
	saved.Enabled = true
	saved.Normalize()
	base.Censor = &saved
	return base
}

func (b dbCensorExport) Prepare(ctx context.Context, viewer, project pgtype.UUID, write bool) (int64, stitch.RenderOptions, error) {
	if b.dbc == nil || b.dbc.Pool == nil {
		return 0, stitch.RenderOptions{}, errNotFound
	}
	store := stitch.NewStore(b.dbc)
	if write {
		if _, err := store.Enable(ctx, viewer, project); err != nil {
			return 0, stitch.RenderOptions{}, mapStitchErr(err)
		}
	}
	owner, err := store.ResolveOwner(ctx, viewer, project)
	if err != nil {
		return 0, stitch.RenderOptions{}, mapStitchErr(err)
	}
	var rev int64
	var format, quality string
	err = func() error {
		v, err := sqlcQueries(b.dbc).CensorReexportPrepareArgs(ctx, project, owner)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&rev, v.Revision); err != nil {
			return err
		}
		if err = sqlcAssign(&format, v.Coalesce); err != nil {
			return err
		}
		if err = sqlcAssign(&quality, v.Coalesce_2); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, stitch.RenderOptions{}, errNotFound
	}
	if err != nil {
		return 0, stitch.RenderOptions{}, err
	}
	opts := stitch.RenderOptions{Format: format, Quality: quality, CaptionMode: "none", Scope: "all"}
	var raw []byte
	err = func() error {
		v, err := sqlcQueries(b.dbc).CensorReexportPrepare2Args(ctx, project)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, stitch.RenderOptions{}, err
	}
	if len(raw) > 0 {
		var prev stitch.RenderOptions
		if json.Unmarshal(raw, &prev) == nil {
			if prev.Format != "" {
				opts.Format = prev.Format
			}
			if prev.Quality != "" {
				opts.Quality = prev.Quality
			}
			if prev.CaptionMode != "" {
				opts.CaptionMode = prev.CaptionMode
			}
			opts.WordHighlight = prev.WordHighlight
		}
	}
	return rev, opts, nil
}

func (b dbCensorExport) QueueExportFresh(ctx context.Context, viewer, project pgtype.UUID, revision int64, key string, opts stitch.RenderOptions, priority int) (stitch.RenderJob, error) {
	if b.dbc == nil || b.dbc.Pool == nil {
		return stitch.RenderJob{}, errNotFound
	}
	opts.Priority = priority
	job, err := stitch.NewStore(b.dbc).QueueExportFresh(ctx, viewer, project, revision, key, opts)
	if err != nil {
		return stitch.RenderJob{}, mapStitchErr(err)
	}
	// The insert stores priority before commit. This second write covers a
	// replay of a row that was already queued. A claimed row is left alone.
	if err := b.writePriority(ctx, job.ID, priority); err != nil {
		return job, err
	}
	return job, nil
}

func (b dbCensorExport) writePriority(ctx context.Context, job pgtype.UUID, priority int) error {
	if b.dbc == nil || b.dbc.Pool == nil || !job.Valid {
		return errNotFound
	}
	tag, err := sqlcQueries(b.dbc).CensorReexportWritePriorityArgs(ctx, job, priority)
	if err != nil {
		return err
	}
	if tag == 0 && job.Valid {
		return nil
	}
	if tag == 0 {
		return fmt.Errorf("export priority was not stored")
	}
	return nil
}

func mapStitchErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, stitch.ErrNotFound) {
		return errNotFound
	}
	return err
}
