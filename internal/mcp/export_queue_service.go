package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/encode"
	"thirdcoast.systems/rewind/internal/exportq"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/stitch"
)

const exportPriorityRenderHint = "Lower number renders first: 1 = top of the queue, 900 = bottom."

func addExportQueueTool[In any](srv *mcpsdk.Server, name, description string, handler func(context.Context, *mcpsdk.CallToolRequest, *In) (*mcpsdk.CallToolResult, any, error)) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: name, Description: description}, handler)
}

type exportQueueMutationArgs struct {
	IDs               []string `json:"ids,omitempty"`
	ID                string   `json:"job_id,omitempty"`
	ProjectID         string   `json:"project_id,omitempty"`
	FolderID          string   `json:"folder_id,omitempty"`
	Orientation       string   `json:"orientation,omitempty"`
	CreatedBefore     string   `json:"created_before,omitempty"`
	Before            string   `json:"before,omitempty"`
	OlderThanSeconds  int      `json:"older_than_seconds,omitempty"`
	All               bool     `json:"all,omitempty"`
	IncludeProcessing bool     `json:"include_processing,omitempty"`
	Kind              string   `json:"kind,omitempty"`
	Limit             int      `json:"limit,omitempty"`
	Priority          *int     `json:"priority,omitempty" jsonschema:"0 to 1000. Lower runs first. Lower number renders first: 1 = top of the queue, 900 = bottom."`
	Tier              string   `json:"tier,omitempty" jsonschema:"high, normal, or low. Tier high is the smallest number."`
	DryRun            bool     `json:"dry_run,omitempty"`
	ConfirmToken      string   `json:"confirm_token,omitempty"`
}

// exportQueueFilterKind is the render-kind filter for one mutation.
// Explicit job ids match every kind. An empty requested kind uses defaultKind.
// Priority passes an empty default. Cancel passes "export".
func exportQueueFilterKind(defaultKind, requested, jobID string) string {
	if strings.TrimSpace(jobID) != "" {
		return ""
	}
	if kind := strings.TrimSpace(requested); kind != "" {
		return kind
	}
	return strings.TrimSpace(defaultKind)
}

func exportQueueMutationIDs(ctx context.Context, service *exportq.Service, actor exportq.Actor, a *exportQueueMutationArgs, defaultKind string) ([]string, error) {
	if len(a.IDs) > 0 {
		return a.IDs, nil
	}
	selector := exportq.Selector{ProjectID: a.ProjectID, FolderID: a.FolderID, Orientation: a.Orientation, JobID: a.ID, All: a.All, IncludeProcessing: a.IncludeProcessing, Kind: exportQueueFilterKind(defaultKind, a.Kind, a.ID), Limit: a.Limit}
	cutoff := strings.TrimSpace(a.CreatedBefore)
	if cutoff == "" {
		cutoff = strings.TrimSpace(a.Before)
	}
	if a.OlderThanSeconds > 0 {
		cutoff = time.Now().Add(-time.Duration(a.OlderThanSeconds) * time.Second).Format(time.RFC3339)
	}
	if cutoff != "" {
		parsed, err := time.Parse(time.RFC3339, cutoff)
		if err != nil {
			return nil, fmt.Errorf("before must be RFC3339")
		}
		selector.CreatedBefore = &parsed
	}
	if !selector.All && selector.ProjectID == "" && selector.FolderID == "" && selector.Orientation == "" && selector.CreatedBefore == nil && selector.JobID == "" {
		return nil, fmt.Errorf("provide ids, job_id, all, or at least one filter")
	}
	return service.SelectIDs(ctx, actor, selector)
}

func exportQueueMutationError(err error) error {
	var forbidden *exportq.ForbiddenIDsError
	if errors.As(err, &forbidden) && len(forbidden.IDs) > 0 {
		return fmt.Errorf("%w: %s", err, strings.Join(forbidden.IDs, ", "))
	}
	return err
}

func exportQueueMutationOutput(result exportq.MutationResult, requestedID string) any {
	if requestedID == "" && len(result.IDs) == 1 {
		requestedID = result.IDs[0]
	}
	return struct {
		exportq.MutationResult
		ID string `json:"id,omitempty"`
	}{MutationResult: result, ID: requestedID}
}

func registerExportQueueServiceTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	service := exportQueueMCPService(dbc)
	addExportQueueTool(srv, "stitch_list_exports", "List accessible Stitch export, frame, and preview jobs with keyset pagination, filters, progress, ETA, poster and asset URLs. Default page size 50, maximum 200. Requires mcp:read. "+exportPriorityRenderHint, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *struct {
		Lane         string   `json:"lane,omitempty"`
		Kind         string   `json:"kind,omitempty"`
		Status       []string `json:"status,omitempty"`
		ProjectID    string   `json:"project_id,omitempty"`
		FolderID     string   `json:"folder_id,omitempty"`
		Orientation  string   `json:"orientation,omitempty"`
		CreatedAfter string   `json:"created_after,omitempty"`
		Query        string   `json:"q,omitempty"`
		PageSize     int      `json:"page_size,omitempty"`
		Limit        int      `json:"limit,omitempty"`
		Cursor       string   `json:"cursor,omitempty"`
		AllUsers     bool     `json:"all_users,omitempty"`
	}) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err := requireMCPRead(ctx); err != nil {
			return nil, nil, err
		}
		o := exportq.ListOptions{}
		if a != nil {
			o.Lane, o.Kind, o.Status, o.ProjectID, o.FolderID, o.Orientation = a.Lane, a.Kind, a.Status, a.ProjectID, a.FolderID, a.Orientation
			o.Query, o.PageSize, o.Cursor, o.AllUsers = strings.TrimSpace(a.Query), a.PageSize, a.Cursor, a.AllUsers
			if o.PageSize == 0 {
				o.PageSize = a.Limit
			}
			if strings.TrimSpace(a.CreatedAfter) != "" {
				cutoff, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(a.CreatedAfter))
				if parseErr != nil {
					return nil, nil, fmt.Errorf("created_after must be RFC3339")
				}
				o.CreatedAfter = &cutoff
			}
		}
		result, err := service.List(ctx, *actor, o)
		if err != nil {
			return nil, nil, err
		}
		out, err := stitchExportListWithCensor(ctx, dbc, result)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(out)
	})
	addExportQueueTool(srv, "get_stitch_export_queue", "Read accessible queue counts by lane, worker pause/concurrency, processing IDs, and recent actions. frame_lane adds queued, processing, and oldest_age_s for non-export renders. Requires mcp:read. "+exportPriorityRenderHint, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err := requireMCPRead(ctx); err != nil {
			return nil, nil, err
		}
		result, err := service.Queue(ctx, *actor)
		if err != nil {
			return nil, nil, err
		}
		frames, err := readStitchFrameLaneCounts(ctx, dbc, *actor)
		if err != nil {
			return nil, nil, err
		}
		status := stitchExportQueueStatus{QueueState: result, FrameLane: frames}
		status.markProcessingCensorsPending()
		return jsonResult(status)
	})
	addExportQueueTool(srv, "get_stitch_export", "Read one accessible export's progress, ETA, speed, poster, event timeline, and recent log lines. A held export includes its dependency and whether the same row can be released. Requires mcp:read.", func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *struct {
		ID       string `json:"id"`
		LogLines int    `json:"log_lines,omitempty"`
	}) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err := requireMCPRead(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("id is required")
		}
		id, err := exportQueueUUID(a.ID, "id")
		if err != nil || id == "" {
			return nil, nil, fmt.Errorf("invalid id")
		}
		result, err := service.Detail(ctx, *actor, id, a.LogLines)
		if err != nil {
			return nil, nil, err
		}
		out, err := stitchExportDetailWithCensor(ctx, dbc, result)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(out)
	})
	addExportQueueTool(srv, "set_stitch_export_priority", "Set priority for accessible queued jobs using tier high/normal/low or precise priority 0..1000. Tier high is the smallest number. Accepts ids or legacy job/project/folder/orientation/date filters; every render kind is supported. Requires mcp:write. "+exportPriorityRenderHint, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *exportQueueMutationArgs) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("priority arguments are required")
		}
		ids, err := exportQueueMutationIDs(ctx, service, *actor, a, "")
		if err != nil {
			return nil, nil, err
		}
		result, err := service.SetPriority(ctx, *actor, exportq.PriorityRequest{IDs: ids, Priority: a.Priority, Tier: a.Tier, DryRun: a.DryRun})
		if err != nil {
			return nil, nil, exportQueueMutationError(err)
		}
		return jsonResult(result)
	})
	addExportQueueTool(srv, "cancel_stitch_exports", "Cancel accessible queued exports by IDs or legacy job/project/folder/orientation/date filters; dry_run previews the count and confirm_token=delete is required to apply filtered bulk cancellation. This changes queue state and never deletes export files or archive videos. Requires mcp:write.", func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *exportQueueMutationArgs) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("cancellation arguments are required")
		}
		ids, err := exportQueueMutationIDs(ctx, service, *actor, a, "export")
		if err != nil {
			return nil, nil, err
		}
		if !a.DryRun && len(a.IDs) == 0 && a.ConfirmToken != "delete" {
			return nil, nil, fmt.Errorf("confirm_token must be delete for a filtered cancellation")
		}
		result, err := service.Cancel(ctx, *actor, exportq.IDsRequest{IDs: ids, Kind: a.Kind, DryRun: a.DryRun})
		if err != nil {
			return nil, nil, exportQueueMutationError(err)
		}
		return jsonResult(result)
	})
	addExportQueueTool(srv, "cancel_frame_jobs", "Cancel queued frame, preview, and thumbnail stitch jobs the caller can access. render_kind export stays queued. older_than is an optional duration such as 30m. project_id is an optional project UUID. Admins match every queued non-export job. Non-admins only match jobs they created. dry_run returns the count and writes nothing. This changes queue state and never deletes export files or archive videos. Requires mcp:write.", func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *cancelFrameJobsArgs) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		return runCancelFrameJobs(ctx, *actor, a, dbcFrameCancelOps(dbc))
	})
	addExportQueueTool(srv, "retry_stitch_exports", "Retry accessible failed or safely cancelled exports and preserve priority. Agents and people can reopen a needs_attention revision with a reason of 1 to 4000 characters. If that revision has an existing queued export blocked by needs_attention, retry its queued ID to release it in place. Active, cancelled-in-progress and dependency-held jobs cannot be released this way. Use dry_run to validate without writes. Requires mcp:write.", func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *exportq.IDsRequest) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("ids are required")
		}
		result, err := service.Retry(ctx, *actor, *a)

		if err != nil {
			return nil, nil, exportQueueMutationError(err)
		}
		return jsonResult(result)
	})
	addExportQueueTool(srv, "retry_stitch_export", "Compatibility alias for retry_stitch_exports. Agents and people may retry needs_attention exports with a reason of 1 to 4000 characters. Requires mcp:write.", func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *exportq.IDsRequest) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("ids are required")
		}
		result, err := service.Retry(ctx, *actor, *a)

		if err != nil {
			return nil, nil, exportQueueMutationError(err)
		}
		return jsonResult(result)
	})
	addExportQueueTool(srv, "reorder_stitch_exports", "Reorder accessible queued jobs by an ordered ID run, or move one job before/after another. Requires mcp:write. "+exportPriorityRenderHint, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *exportq.ReorderRequest) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("reorder arguments are required")
		}
		result, err := service.Reorder(ctx, *actor, *a)
		if err != nil {
			return nil, nil, exportQueueMutationError(err)
		}
		return jsonResult(exportQueueMutationOutput(result, a.ID))
	})
	addExportQueueTool(srv, "move_stitch_export", "Move one accessible queued export to top/bottom or before/after another job. Requires mcp:write. "+exportPriorityRenderHint, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *exportq.ReorderRequest) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("reorder arguments are required")
		}
		result, err := service.Reorder(ctx, *actor, *a)
		if err != nil {
			return nil, nil, exportQueueMutationError(err)
		}
		return jsonResult(exportQueueMutationOutput(result, a.ID))
	})
	addExportQueueTool(srv, "set_stitch_export_worker", "Compatibility wrapper for pause/resume and worker concurrency. Human/admin only. Requires mcp:write.", exportQueueWorkerTool(dbc, service))
	addExportQueueTool(srv, "pause_stitch_worker", "Pause the export worker. Human/admin only. Requires mcp:write.", exportQueueWorkerControl(dbc, service, true))
	addExportQueueTool(srv, "resume_stitch_worker", "Resume the export worker. Human/admin only. Requires mcp:write.", exportQueueWorkerControl(dbc, service, false))
	addExportQueueTool(srv, "set_stitch_concurrency", "Set concurrency from 1..32 or change it by step +1/-1. Human/admin only. Requires mcp:write.", func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *struct {
		Concurrency *int `json:"concurrency,omitempty"`
		Step        *int `json:"step,omitempty"`
		DryRun      bool `json:"dry_run,omitempty"`
	}) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil || (a.Concurrency == nil) == (a.Step == nil) {
			return nil, nil, fmt.Errorf("provide concurrency or step")
		}
		result, err := service.SetWorker(ctx, *actor, exportq.WorkerRequest{Concurrency: a.Concurrency, Step: a.Step, DryRun: a.DryRun})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(result)
	})
	addExportQueueTool(srv, "delete_stitch_export", "Deletes the rendered file and the export record. It does not touch YouTube or any project. Requires mcp:write.", func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *struct {
		ExportID string `json:"export_id"`
	}) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil || strings.TrimSpace(a.ExportID) == "" {
			return nil, nil, fmt.Errorf("export_id is required")
		}
		dir := os.Getenv("EXPORTS_DIR")
		result, err := service.Delete(ctx, *actor, a.ExportID, dir)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(result)
	})
}

func exportQueueMCPService(dbc *db.DatabaseConnection) *exportq.Service {
	if dbc == nil || dbc.Pool == nil {
		return exportq.New(nil, nil)
	}
	store := stitch.NewStore(dbc)
	service := exportq.New(dbc.Pool, func(ctx context.Context, actor exportq.Actor, jobID string) (bool, error) {
		viewer, err := parseUUID(actor.UserID)
		if err != nil {
			return false, err
		}
		id, err := parseUUID(jobID)
		if err != nil {
			return false, err
		}
		err = store.ValidateExportJobAccess(ctx, viewer, id, actor.Admin)
		if err != nil {
			return false, nil
		}
		return true, nil
	})
	service.SetLogTailProvider(func(ctx context.Context, jobID string, limit int) ([]string, error) {
		if live := encode.ExportLogTail(jobID); len(live) > 0 {
			if len(live) > limit {
				live = live[len(live)-limit:]
			}
			return live, nil
		}
		dir := strings.TrimSpace(os.Getenv("EXPORTS_DIR"))
		if dir == "" {
			dir = "/exports"
		}
		return encode.ReadLatestExportLogTail(dir, jobID, limit)
	})
	return service
}

func exportSnapshotDocument(raw []byte) (stitch.Document, bool) {
	var saved stitch.RenderSnapshot
	if len(raw) > 0 && json.Unmarshal(raw, &saved) == nil && saved.Document.Version != 0 {
		return saved.Document, true
	}
	var document stitch.Document
	if len(raw) > 0 && json.Unmarshal(raw, &document) == nil && document.Version != 0 {
		return document, true
	}
	return stitch.Document{}, false
}

func exportQueueMCPActor(ctx context.Context, dbc *db.DatabaseConnection) (*exportq.Actor, error) {
	tok := tokenFrom(ctx)
	if tok == nil || !tok.UserID.Valid {
		return nil, fmt.Errorf("authentication required")
	}
	admin := dbc != nil && runtimecfg.RequireAdmin(ctx, dbc, tok.UserID) == nil
	return &exportq.Actor{Kind: "bot", ID: tok.ID.String(), UserID: tok.UserID.String(), Name: tok.Name, Admin: admin}, nil
}

func requireMCPRead(ctx context.Context) error {
	tok := tokenFrom(ctx)
	if tok == nil {
		return fmt.Errorf("authentication required")
	}
	for _, scope := range tok.Scopes {
		if scope == "mcp:read" || scope == "mcp:write" {
			return nil
		}
	}
	return fmt.Errorf("mcp:read scope required")
}

// stitchExportQueueStatus is the get_stitch_export_queue payload.
// FrameLane is a count beside that read. It does not rebuild an export snapshot.
type stitchExportQueueStatus struct {
	exportq.QueueState
	FrameLane    stitchFrameLaneCounts       `json:"frame_lane"`
	CensorResult map[string]censorResultView `json:"censor_result,omitempty"`
}

type stitchFrameLaneCounts struct {
	Queued     int64 `json:"queued"`
	Processing int64 `json:"processing"`
	OldestAgeS int64 `json:"oldest_age_s"`
}

func readStitchFrameLaneCounts(ctx context.Context, dbc *db.DatabaseConnection, actor exportq.Actor) (stitchFrameLaneCounts, error) {
	var out stitchFrameLaneCounts
	if err := requireDatabase(dbc); err != nil {
		return out, err
	}
	var owner any
	if !actor.Admin {
		owner = actor.UserID
	}
	err := func() error {
		v, err := sqlcQueries(dbc).FrameLaneCountArgs(ctx, owner)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&out.Queued, v.Column1); err != nil {
			return err
		}
		if err = sqlcAssign(&out.Processing, v.Column2); err != nil {
			return err
		}
		if err = sqlcAssign(&out.OldestAgeS, v.Coalesce); err != nil {
			return err
		}
		return nil
	}()
	return out, err
}

// stitchCensorResultSQL reads stitch_jobs.censor_result by id.
// $2 keeps spans for one job's detail. The queue list drops them.
const stitchCensorResultSQL = `
SELECT id::text,
       CASE
         WHEN status IN ('queued', 'processing') THEN jsonb_build_object('status', 'pending')
         WHEN $2::bool THEN censor_result::jsonb
         WHEN jsonb_typeof(censor_result::jsonb) = 'object' THEN censor_result::jsonb - 'spans'
         ELSE censor_result::jsonb
       END
FROM stitch_jobs
WHERE id = ANY($1::uuid[])
  AND (censor_result IS NOT NULL OR (status IN ('queued', 'processing') AND COALESCE(render_kind, 'export') = 'export'))`

type stitchExportListJob struct {
	exportq.Job
	CensorResult *censorResultView `json:"censor_result,omitempty"`
}

type stitchExportListResult struct {
	Jobs       []stitchExportListJob `json:"jobs"`
	NextCursor string                `json:"next_cursor,omitempty"`
	Totals     exportq.Totals        `json:"totals"`
}

type stitchExportDetail struct {
	exportq.DetailResult
	CensorResult *censorResultView `json:"censor_result,omitempty"`
}

// censorResultView is the queue summary. Spans stay off unless this is one job's detail.
// Stored censor_result fields are passed through.
type censorResultView struct {
	Enabled      *bool           `json:"enabled,omitempty"`
	Mode         string          `json:"mode,omitempty"`
	PadMS        *float64        `json:"pad_ms,omitempty"`
	WordsFlagged *int            `json:"words_flagged,omitempty"`
	WordsAligned *int            `json:"words_aligned,omitempty"`
	FailedWords  json.RawMessage `json:"failed_words,omitempty"`
	Status       string          `json:"status,omitempty"`
	Spans        json.RawMessage `json:"spans,omitempty"`
}

func stitchExportListWithCensor(ctx context.Context, dbc *db.DatabaseConnection, result exportq.ListResult) (any, error) {
	ids := make([]string, len(result.Jobs))
	for i, job := range result.Jobs {
		ids[i] = job.ID
	}
	found, err := loadStitchCensorResults(ctx, dbc, ids, false)
	if err != nil || len(found) == 0 {
		return result, err
	}
	jobs := make([]stitchExportListJob, len(result.Jobs))
	for i, job := range result.Jobs {
		item := stitchExportListJob{Job: job}
		if view, ok := found[job.ID]; ok {
			copied := view
			item.CensorResult = &copied
		}
		jobs[i] = item
	}
	return stitchExportListResult{Jobs: jobs, NextCursor: result.NextCursor, Totals: result.Totals}, nil
}

func (s *stitchExportQueueStatus) markProcessingCensorsPending() {
	if len(s.ProcessingExportIDs) == 0 {
		return
	}
	s.CensorResult = make(map[string]censorResultView, len(s.ProcessingExportIDs))
	for _, id := range s.ProcessingExportIDs {
		s.CensorResult[id] = censorResultView{Status: "pending"}
	}
}

func stitchExportDetailWithCensor(ctx context.Context, dbc *db.DatabaseConnection, result exportq.DetailResult) (any, error) {
	found, err := loadStitchCensorResults(ctx, dbc, []string{result.Job.ID}, true)
	if err != nil || len(found) == 0 {
		return result, err
	}
	view, ok := found[result.Job.ID]
	if !ok {
		return result, nil
	}
	return stitchExportDetail{DetailResult: result, CensorResult: &view}, nil
}

func loadStitchCensorResults(ctx context.Context, dbc *db.DatabaseConnection, ids []string, withSpans bool) (map[string]censorResultView, error) {
	parsed := stitchJobUUIDs(ids)
	if len(parsed) == 0 || dbc == nil || dbc.Pool == nil {
		return nil, nil
	}
	return scanStitchCensorResults(ctx, dbc, stitchCensorResultSQL, withSpans, parsed, withSpans)
}

func scanStitchCensorResults(ctx context.Context, dbc *db.DatabaseConnection, query string, withSpans bool, args ...any) (map[string]censorResultView, error) {
	rows, err := dbc.Query(ctx, query, args...)
	if err != nil {
		if missingCensorColumn(err) {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	out := map[string]censorResultView{}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		view, ok := censorResultFromJSON(raw, withSpans)
		if !ok {
			continue
		}
		out[id] = view
	}
	if err := rows.Err(); err != nil {
		if missingCensorColumn(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func stitchJobUUIDs(ids []string) []pgtype.UUID {
	out := make([]pgtype.UUID, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		var parsed pgtype.UUID
		if parsed.Scan(id) != nil || !parsed.Valid {
			continue
		}
		seen[id] = true
		out = append(out, parsed)
	}
	return out
}

// missingCensorColumn is Postgres undefined_column (42703). The queue still returns.
func missingCensorColumn(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42703"
}

func censorResultFromJSON(raw []byte, withSpans bool) (censorResultView, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return censorResultView{}, false
	}
	top, ok := censorObject(json.RawMessage(raw))
	if !ok {
		return censorResultView{}, false
	}
	view := fillCensorResultView(top)
	if summary, ok := censorObject(top["summary"]); ok {
		view = mergeCensorResult(view, fillCensorResultView(summary))
	}
	if words, ok := censorObject(top["words"]); ok {
		view = mergeCensorResult(view, censorWordCounts(words))
	}
	if !withSpans {
		view.Spans = nil
	}
	if !view.anySummary() && len(view.Spans) == 0 {
		return censorResultView{}, false
	}
	return view, true
}

func fillCensorResultView(obj map[string]json.RawMessage) censorResultView {
	var view censorResultView
	if raw, ok := obj["enabled"]; ok && censorRawPresent(raw) {
		var enabled bool
		if json.Unmarshal(raw, &enabled) == nil {
			view.Enabled = &enabled
		}
	}
	if raw, ok := obj["mode"]; ok && censorRawPresent(raw) {
		var mode string
		if json.Unmarshal(raw, &mode) == nil {
			view.Mode = mode
		}
	}
	view.PadMS = censorFloatField(obj, "pad_ms")
	view.WordsFlagged = censorIntField(obj, "words_flagged")
	view.WordsAligned = censorIntField(obj, "words_aligned")
	view.FailedWords = censorRawField(obj, "failed_words")
	if raw, ok := obj["status"]; ok && censorRawPresent(raw) {
		var status string
		if json.Unmarshal(raw, &status) == nil {
			view.Status = status
		}
	}
	if raw, ok := obj["spans"]; ok && censorRawPresent(raw) {
		view.Spans = append(json.RawMessage(nil), raw...)
	}
	return view
}

func censorWordCounts(obj map[string]json.RawMessage) censorResultView {
	return censorResultView{
		WordsFlagged: censorIntField(obj, "words_flagged", "flagged"),
		WordsAligned: censorIntField(obj, "words_aligned", "aligned"),
		FailedWords:  censorRawField(obj, "failed_words"),
	}
}

func mergeCensorResult(dst, src censorResultView) censorResultView {
	if dst.Enabled == nil {
		dst.Enabled = src.Enabled
	}
	if dst.Mode == "" {
		dst.Mode = src.Mode
	}
	if dst.PadMS == nil {
		dst.PadMS = src.PadMS
	}
	if dst.WordsFlagged == nil {
		dst.WordsFlagged = src.WordsFlagged
	}
	if dst.WordsAligned == nil {
		dst.WordsAligned = src.WordsAligned
	}
	if len(dst.FailedWords) == 0 {
		dst.FailedWords = src.FailedWords
	}
	if dst.Status == "" {
		dst.Status = src.Status
	}
	if len(dst.Spans) == 0 {
		dst.Spans = src.Spans
	}
	return dst
}

func (v censorResultView) anySummary() bool {
	return v.Enabled != nil || v.Mode != "" || v.PadMS != nil || v.WordsFlagged != nil || v.WordsAligned != nil || len(v.FailedWords) > 0 || v.Status != ""
}

func censorObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	if !censorRawPresent(raw) {
		return nil, false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

func censorFloatField(obj map[string]json.RawMessage, keys ...string) *float64 {
	for _, key := range keys {
		raw, ok := obj[key]
		if !ok || !censorRawPresent(raw) {
			continue
		}
		var n float64
		if json.Unmarshal(raw, &n) == nil {
			return &n
		}
	}
	return nil
}

func censorRawField(obj map[string]json.RawMessage, keys ...string) json.RawMessage {
	for _, key := range keys {
		raw, ok := obj[key]
		if !ok || !censorRawPresent(raw) {
			continue
		}
		return append(json.RawMessage(nil), raw...)
	}
	return nil
}

func censorRawPresent(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && !bytes.Equal(raw, []byte("null"))
}

func censorIntField(obj map[string]json.RawMessage, keys ...string) *int {
	for _, key := range keys {
		raw, ok := obj[key]
		if !ok || !censorRawPresent(raw) {
			continue
		}
		if n, ok := censorParseInt(raw); ok {
			return &n
		}
	}
	return nil
}

func censorParseInt(raw json.RawMessage) (int, bool) {
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n, true
	}
	var f float64
	if json.Unmarshal(raw, &f) != nil || f != float64(int(f)) {
		return 0, false
	}
	return int(f), true
}

type cancelFrameJobsArgs struct {
	OlderThan string `json:"older_than,omitempty" jsonschema:"Optional duration such as 30m or 2h. Queued non-export jobs created earlier than now minus this duration match."`
	ProjectID string `json:"project_id,omitempty" jsonschema:"Optional stitch project UUID"`
	DryRun    bool   `json:"dry_run,omitempty" jsonschema:"Return the count and do not write"`
}

type frameCancelFilter struct {
	ProjectID string
	Before    time.Time
	// Owner is nil for an admin. A non-admin sets it to their user id.
	Owner *string
}

type frameCancelOps struct {
	Count  func(context.Context, frameCancelFilter) (int, error)
	Cancel func(context.Context, frameCancelFilter) (int, error)
}

const frameCancelWhereSQL = `
status = 'queued'
AND status <> 'cancelled'
AND COALESCE(render_kind, 'export') <> 'export'
AND ($1::uuid IS NULL OR project_id = $1)
AND ($2::timestamptz IS NULL OR created_at < $2)
AND ($3::uuid IS NULL OR created_by = $3)`

const frameCancelCountSQL = `SELECT COUNT(*)::bigint FROM stitch_jobs WHERE ` + frameCancelWhereSQL

// frameCancelUpdateSQL marks matched queued non-export rows cancelled.
// It does not delete the row, the file, or anything in the video archive.
const frameCancelUpdateSQL = `
UPDATE stitch_jobs
SET status = 'cancelled',
    updated_at = NOW(),
    finished_at = NOW(),
    locked_at = NULL,
    locked_by = NULL,
    pid = NULL
WHERE ` + frameCancelWhereSQL

func runCancelFrameJobs(ctx context.Context, actor exportq.Actor, a *cancelFrameJobsArgs, ops frameCancelOps) (*mcpsdk.CallToolResult, any, error) {
	if err := requireWrite(ctx); err != nil {
		return nil, nil, err
	}
	if a == nil {
		a = &cancelFrameJobsArgs{}
	}
	filter, err := parseFrameCancelFilter(a.OlderThan, a.ProjectID, time.Now())
	if err != nil {
		return nil, nil, err
	}
	filter = scopeFrameCancel(filter, actor)
	if a.DryRun {
		if ops.Count == nil {
			return nil, nil, fmt.Errorf("a database is required")
		}
		n, err := ops.Count(ctx, filter)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"dry_run": true,
			"count":   n,
			"status":  "would_cancel",
		})
	}
	if ops.Cancel == nil {
		return nil, nil, fmt.Errorf("a database is required")
	}
	n, err := ops.Cancel(ctx, filter)
	if err != nil {
		return nil, nil, err
	}
	return jsonResult(map[string]any{
		"dry_run": false,
		"count":   n,
		"status":  "cancelled",
	})
}

func parseFrameCancelFilter(olderThan, projectID string, now time.Time) (frameCancelFilter, error) {
	var f frameCancelFilter
	var err error
	if f.ProjectID, err = exportQueueUUID(projectID, "project_id"); err != nil {
		return f, err
	}
	olderThan = strings.TrimSpace(olderThan)
	if olderThan == "" {
		return f, nil
	}
	d, err := time.ParseDuration(olderThan)
	if err != nil || d < 0 {
		return f, fmt.Errorf("invalid older_than")
	}
	f.Before = now.Add(-d)
	return f, nil
}

// scopeFrameCancel limits a non-admin to rows they created. An admin passes a NULL owner.
func scopeFrameCancel(f frameCancelFilter, actor exportq.Actor) frameCancelFilter {
	if actor.Admin {
		f.Owner = nil
		return f
	}
	owner := actor.UserID
	f.Owner = &owner
	return f
}

func frameCancelArgs(f frameCancelFilter) []any {
	var project, before, owner any
	if f.ProjectID != "" {
		project = f.ProjectID
	}
	if !f.Before.IsZero() {
		before = f.Before.UTC()
	}
	if f.Owner != nil {
		owner = *f.Owner
	}
	return []any{project, before, owner}
}

func dbcFrameCancelOps(dbc *db.DatabaseConnection) frameCancelOps {
	return frameCancelOps{
		Count: func(ctx context.Context, f frameCancelFilter) (int, error) {
			return frameCancelCount(ctx, dbc, f)
		},
		Cancel: func(ctx context.Context, f frameCancelFilter) (int, error) {
			n, err := frameCancelExec(ctx, dbc, f)
			if err != nil {
				return 0, err
			}
			notifyStitchQueue(ctx, dbc)
			return n, nil
		},
	}
}

func frameCancelCount(ctx context.Context, dbc *db.DatabaseConnection, f frameCancelFilter) (int, error) {
	if err := requireDatabase(dbc); err != nil {
		return 0, err
	}
	var n int64
	if err := dbc.QueryRow(ctx, frameCancelCountSQL, frameCancelArgs(f)...).Scan(&n); err != nil {
		return 0, err
	}
	return int(n), nil
}

func frameCancelExec(ctx context.Context, dbc *db.DatabaseConnection, f frameCancelFilter) (int, error) {
	if err := requireDatabase(dbc); err != nil {
		return 0, err
	}
	tag, err := dbc.Exec(ctx, frameCancelUpdateSQL, frameCancelArgs(f)...)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func exportQueueWorkerTool(dbc *db.DatabaseConnection, service *exportq.Service) func(context.Context, *mcpsdk.CallToolRequest, *exportq.WorkerRequest) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *exportq.WorkerRequest) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err = requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("worker settings are required")
		}
		r, err := service.SetWorker(ctx, *actor, *a)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(r)
	}
}

func exportQueueWorkerControl(dbc *db.DatabaseConnection, service *exportq.Service, paused bool) func(context.Context, *mcpsdk.CallToolRequest, *struct {
	Reason string `json:"reason,omitempty"`
	DryRun bool   `json:"dry_run,omitempty"`
}) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *struct {
		Reason string `json:"reason,omitempty"`
		DryRun bool   `json:"dry_run,omitempty"`
	}) (*mcpsdk.CallToolResult, any, error) {
		actor, err := exportQueueMCPActor(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		if err = requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		r, err := service.SetWorker(ctx, *actor, exportq.WorkerRequest{Paused: &paused, DryRun: a != nil && a.DryRun, Reason: func() string {
			if a != nil {
				return a.Reason
			}
			return ""
		}()})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(r)
	}
}
