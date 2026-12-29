package mcp

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/wiki"
)

const deleteConfirmToken = "delete"

const deleteStitchRenderJobDescription = "Cancel a queued or running stitch render. Sets status to cancelled so a queued job is not claimed. A running encode stops and only that job's partial output is removed. Ready and error jobs are not cancellable. Requires mcp:write. confirm_token must be delete unless dry_run is true."

const wikiDeleteToolDescription = "Archive one vault page. Sets status to archived and writes a revision with the reason. The page row, revisions, links, and topic moments stay, and the page can be restored. A missing page is an error. Requires mcp:write. confirm_token must be delete unless dry_run is true."

const wikiRestoreToolDescription = "Restore one archived vault page. Uses the previous non-archived status when the last revision records it, otherwise stub for an empty body and thin otherwise. A tombstoned topic stays archived. dry_run writes nothing and returns would_restore and the current status. A missing page is an error. A page that is not archived is an error. Requires mcp:write. confirm_token must be delete unless dry_run is true."

type wikiDeleteArgs struct {
	Tree         string `json:"tree" jsonschema:"Wiki tree: creator, channel, clipping, or topic"`
	Slug         string `json:"slug" jsonschema:"Page slug"`
	Reason       string `json:"reason,omitempty" jsonschema:"Archive reason, stored on the revision. The page row and history stay."`
	DryRun       bool   `json:"dry_run,omitempty" jsonschema:"Report the result and do not write"`
	ConfirmToken string `json:"confirm_token,omitempty" jsonschema:"Must be delete when dry_run is false"`
}

type wikiRestoreArgs struct {
	Tree         string `json:"tree" jsonschema:"Wiki tree: creator, channel, clipping, or topic"`
	Slug         string `json:"slug" jsonschema:"Page slug"`
	DryRun       bool   `json:"dry_run,omitempty" jsonschema:"Report the result and do not write"`
	ConfirmToken string `json:"confirm_token,omitempty" jsonschema:"Must be delete when dry_run is false"`
}

type archiveProjectsArgs struct {
	ProjectIDs   []string `json:"project_ids" jsonschema:"Owned stitch project UUIDs, at most 50"`
	DryRun       bool     `json:"dry_run,omitempty" jsonschema:"Report the projects and do not archive them"`
	ConfirmToken string   `json:"confirm_token,omitempty" jsonschema:"Must be delete when dry_run is false"`
}

type deleteJobArgs struct {
	JobID        string `json:"job_id" jsonschema:"Job UUID"`
	DryRun       bool   `json:"dry_run,omitempty" jsonschema:"Report the result and do not write"`
	ConfirmToken string `json:"confirm_token,omitempty" jsonschema:"Must be delete when dry_run is false"`
}

type deleteClipsArgs struct {
	IDs          []string `json:"ids" jsonschema:"Explicit owned clip UUIDs, at most 100. A clip used by any remaining Stitch project is refused."`
	DryRun       bool     `json:"dry_run,omitempty" jsonschema:"List exactly what would be deleted without writing."`
	ConfirmToken string   `json:"confirm_token,omitempty" jsonschema:"Must be delete when dry_run is false."`
}

func registerDeleteTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "wiki_delete", Description: wikiDeleteToolDescription}, wikiDeleteMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "wiki_restore", Description: wikiRestoreToolDescription}, wikiRestoreMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "archive_stitch_projects", Description: "Archive up to 50 owned stitch projects. Soft archive only. Projects in review or approved require a person. Requires mcp:write. confirm_token must be delete unless dry_run is true."}, archiveStitchProjectsMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_stitch_render_job", Description: deleteStitchRenderJobDescription}, deleteStitchRenderJobMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_ml_job", Description: "Delete one queued or failed ml_jobs row. Administrator only. Does not delete the video or its files. Requires mcp:write. confirm_token must be delete unless dry_run is true."}, deleteMLJobMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_clips", Description: "Delete explicit clip rows owned by the authenticated user. A batch is all-or-nothing and refuses if any clip is used by a remaining Stitch project. Video archive rows and media files are never deleted. dry_run lists the exact clips that would be deleted. Requires mcp:write; confirm_token must be delete unless dry_run is true."}, deleteClipsMCP(dbc))
}

func wikiDeleteMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *wikiDeleteArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *wikiDeleteArgs) (*mcpsdk.CallToolResult, any, error) {
		if a == nil {
			a = &wikiDeleteArgs{}
		}
		if err := requireDeleteConfirm(ctx, a.DryRun, a.ConfirmToken); err != nil {
			return nil, nil, err
		}
		if a.Tree == "" || a.Slug == "" {
			return nil, nil, fmt.Errorf("tree and slug are required")
		}
		if !wiki.ValidTree(a.Tree) {
			return nil, nil, fmt.Errorf("unknown tree %q", a.Tree)
		}
		if err := requireDatabase(dbc); err != nil {
			return nil, nil, err
		}
		store := wiki.New(dbc)
		if a.DryRun {
			page, err := store.Get(ctx, a.Tree, a.Slug)
			if err != nil {
				if errors.Is(err, wiki.ErrNotFound) {
					return nil, nil, fmt.Errorf("wiki page not found")
				}
				return nil, nil, err
			}
			return jsonResult(wikiDeleteView(page, a.Reason, true))
		}
		res, err := store.SoftDelete(ctx, a.Tree, a.Slug, a.Reason, wikiActorFrom(ctx).toWiki())
		if err != nil {
			if errors.Is(err, wiki.ErrNotFound) {
				return nil, nil, fmt.Errorf("wiki page not found")
			}
			return nil, nil, err
		}
		status, note, keepSummary := wikiArchiveOutcome(res.AlreadyDeleted, false)
		var summary string
		if keepSummary {
			summary = wiki.DeleteSummary(a.Reason)
		}
		out := map[string]any{
			"status":          status,
			"dry_run":         false,
			"tree":            res.Tree,
			"slug":            res.Slug,
			"title":           res.Title,
			"previous_status": res.PreviousStatus,
			"revision":        res.Revision,
			"note":            note,
		}
		if summary != "" {
			out["summary"] = summary
		}
		return jsonResult(out)
	}
}

// wikiArchiveOutcome is the status word for an archive. The page row is kept.
func wikiArchiveOutcome(already, dryRun bool) (status, note string, keepSummary bool) {
	switch {
	case already && dryRun:
		return "already_archived", "already archived; no new revision would be written", false
	case already:
		return "already_archived", "already archived; no new revision was written", false
	case dryRun:
		return "would_archive", "would set status to archived; the page row, revisions, links, and topic moments stay", true
	default:
		return "archived", "status is archived; the page row, revisions, links, and topic moments were kept", true
	}
}

func wikiDeleteView(page wiki.Page, reason string, dryRun bool) map[string]any {
	status, note, keepSummary := wikiArchiveOutcome(page.Status == wiki.StatusArchived, dryRun)
	var summary string
	if keepSummary {
		summary = wiki.DeleteSummary(reason)
	}
	out := map[string]any{
		"status":      status,
		"dry_run":     dryRun,
		"tree":        page.Tree,
		"slug":        page.Slug,
		"title":       page.Title,
		"page_status": page.Status,
		"revision":    page.Revision,
		"note":        note,
	}
	if summary != "" {
		out["summary"] = summary
	}
	return out
}

func wikiRestoreMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *wikiRestoreArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *wikiRestoreArgs) (*mcpsdk.CallToolResult, any, error) {
		if a == nil {
			a = &wikiRestoreArgs{}
		}
		if err := requireDeleteConfirm(ctx, a.DryRun, a.ConfirmToken); err != nil {
			return nil, nil, err
		}
		if a.Tree == "" || a.Slug == "" {
			return nil, nil, fmt.Errorf("tree and slug are required")
		}
		if !wiki.ValidTree(a.Tree) {
			return nil, nil, fmt.Errorf("unknown tree %q", a.Tree)
		}
		if err := requireDatabase(dbc); err != nil {
			return nil, nil, err
		}
		res, err := wiki.New(dbc).Restore(ctx, a.Tree, a.Slug, a.DryRun, wikiActorFrom(ctx).toWiki())
		if err != nil {
			if errors.Is(err, wiki.ErrNotFound) {
				return nil, nil, fmt.Errorf("wiki page not found")
			}
			return nil, nil, err
		}
		return jsonResult(wikiRestoreView(res, a.DryRun))
	}
}

func wikiRestoreView(res wiki.RestoreResult, dryRun bool) map[string]any {
	if dryRun {
		return map[string]any{
			"status":          "would_restore",
			"dry_run":         true,
			"tree":            res.Tree,
			"slug":            res.Slug,
			"title":           res.Title,
			"current_status":  res.CurrentStatus,
			"page_status":     res.CurrentStatus,
			"restored_status": res.Status,
			"revision":        res.Revision,
			"note":            "would set status back from archived; the page row, revisions, links, and topic moments stay",
		}
	}
	return map[string]any{
		"status":          "restored",
		"dry_run":         false,
		"tree":            res.Tree,
		"slug":            res.Slug,
		"title":           res.Title,
		"previous_status": res.CurrentStatus,
		"page_status":     res.Status,
		"revision":        res.Revision,
		"note":            "status is no longer archived; the page row, revisions, links, and topic moments were kept",
	}
}

func archiveStitchProjectsMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *archiveProjectsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *archiveProjectsArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireDeleteConfirm(ctx, a.DryRun, a.ConfirmToken); err != nil {
			return nil, nil, err
		}
		if len(a.ProjectIDs) == 0 || len(a.ProjectIDs) > 50 {
			return nil, nil, fmt.Errorf("project_ids must contain 1 to 50 ids")
		}
		ids := make([]pgtype.UUID, 0, len(a.ProjectIDs))
		for _, raw := range a.ProjectIDs {
			id, err := parseUUID(raw)
			if err != nil {
				return nil, nil, err
			}
			ids = append(ids, id)
		}
		if err := requireDatabase(dbc); err != nil {
			return nil, nil, err
		}
		user := tokenFrom(ctx).UserID
		items := make([]map[string]any, 0, len(ids))
		for i, id := range ids {
			item := map[string]any{"id": a.ProjectIDs[i], "dry_run": a.DryRun}
			eligible, err := dbc.Queries(ctx).ArchiveStitchProjectForAgent(ctx, &db.ArchiveStitchProjectForAgentParams{ID: id, CreatedBy: user, DryRun: a.DryRun})
			switch {
			case err != nil:
				item["status"] = "error"
				item["error"] = err.Error()
			case !eligible:
				item["status"] = "refused"
				item["error"] = "Project unavailable or protected by human review."
			case a.DryRun:
				item["status"] = "would_archive"
			default:
				item["status"] = "archived"
			}
			items = append(items, item)
		}
		return jsonResult(map[string]any{"projects": items})
	}
}

func deleteStitchRenderJobMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *deleteJobArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *deleteJobArgs) (*mcpsdk.CallToolResult, any, error) {
		return runDeleteStitchRenderJob(ctx, a,
			func(ctx context.Context, id pgtype.UUID) (string, error) {
				if err := requireDatabase(dbc); err != nil {
					return "", err
				}
				row, err := dbc.Queries(ctx).GetStitchJob(ctx, id)
				if err != nil {
					return "", err
				}
				if row == nil {
					return "", fmt.Errorf("not found")
				}
				return string(row.Status), nil
			},
			func(ctx context.Context, id pgtype.UUID) error {
				tag, err := sqlcQueries(dbc.Pool).CancelStitchRenderJobArgs(ctx, id)
				if err != nil {
					return err
				}
				if tag == 0 {
					return fmt.Errorf("job is not cancellable")
				}
				return nil
			},
		)
	}
}

func runDeleteStitchRenderJob(ctx context.Context, a *deleteJobArgs, load func(context.Context, pgtype.UUID) (string, error), cancel func(context.Context, pgtype.UUID) error) (*mcpsdk.CallToolResult, any, error) {
	if a == nil {
		a = &deleteJobArgs{}
	}
	if err := requireDeleteConfirm(ctx, a.DryRun, a.ConfirmToken); err != nil {
		return nil, nil, err
	}
	id, err := parseUUID(a.JobID)
	if err != nil {
		return nil, nil, err
	}
	if load == nil {
		return nil, nil, fmt.Errorf("a database is required")
	}
	status, err := load(ctx, id)
	if err != nil {
		return nil, nil, stitchJobLookupError(err)
	}
	if status == "" {
		return nil, nil, fmt.Errorf("not found")
	}
	view, write, err := stitchRenderCancelView(a.JobID, status, a.DryRun)
	if err != nil {
		return nil, nil, err
	}
	if write {
		if cancel == nil {
			return nil, nil, fmt.Errorf("a database is required")
		}
		if err = cancel(ctx, id); err != nil {
			return nil, nil, err
		}
	}
	return jsonResult(view)
}

func stitchRenderCancelable(status string) bool {
	return status == "queued" || status == "processing"
}

func stitchRenderCancelView(jobID, status string, dryRun bool) (map[string]any, bool, error) {
	if !stitchRenderCancelable(status) {
		return nil, false, fmt.Errorf("job is not cancellable")
	}
	if dryRun {
		return map[string]any{
			"status":  "would_cancel",
			"dry_run": true,
			"job_id":  jobID,
			"state":   status,
		}, false, nil
	}
	return map[string]any{
		"status":         "cancelled",
		"job_id":         jobID,
		"previous_state": status,
	}, true, nil
}

func stitchJobLookupError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("not found")
	}
	return err
}

func deleteMLJobMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *deleteJobArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *deleteJobArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireDeleteConfirm(ctx, a.DryRun, a.ConfirmToken); err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(a.JobID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireDatabase(dbc); err != nil {
			return nil, nil, err
		}
		if err = runtimecfg.RequireAdmin(ctx, dbc, tokenFrom(ctx).UserID); err != nil {
			return nil, nil, err
		}
		job, err := dbc.Queries(ctx).GetMLJob(ctx, id)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, nil, fmt.Errorf("ml job not found")
			}
			return nil, nil, err
		}
		if job == nil || (job.Status != "queued" && job.Status != "failed") {
			return nil, nil, fmt.Errorf("only queued or failed jobs can be deleted")
		}
		if a.DryRun {
			return jsonResult(map[string]any{"status": "would_delete", "job_id": a.JobID, "dry_run": true})
		}
		tag, err := sqlcQueries(dbc.Pool).DeleteMLJobArgs(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"status": "deleted", "job_id": a.JobID, "rows": tag})
	}
}

func requireDeleteConfirm(ctx context.Context, dryRun bool, token string) error {
	if err := requireWrite(ctx); err != nil {
		return err
	}
	if !dryRun && token != deleteConfirmToken {
		return fmt.Errorf("confirm_token must be delete")
	}
	return nil
}

func requireDatabase(dbc *db.DatabaseConnection) error {
	if dbc == nil || dbc.Pool == nil {
		return fmt.Errorf("a database is required")
	}
	return nil
}
