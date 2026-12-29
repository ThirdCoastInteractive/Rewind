package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

const (
	stitchExportBatchMax     = 20
	stitchListExportsDefault = 20
	stitchListExportsMax     = 50
)

const stitchExportBatchDescription = "Queue immutable exports for up to 20 owned Stitch projects. Pass project_ids or folder_id, plus the revision and operation_key stitch_export requires. Omitted format, quality, and caption mode use each project's saved settings, then MP4, high, and burn defaults. A folder queues every owned project in that folder that is not archived, up to 20. Each job uses operation_key plus ':' plus the project id so retries are safe. One failure does not drop jobs that queued. Requires mcp:write; this edits no document. dry_run checks the same preconditions and does not queue. " + exportCensorDescription + " Lower number renders first: 1 = top of the queue, 900 = bottom."

const stitchListExportsDescription = "List the caller's Stitch export, preview, and frame jobs, newest first. limit defaults to 20 and is at most 50. Returns id, project_id, kind, status, progress, created_at (RFC3339), mime, and size_bytes when the file exists. Export rows for a show with export censor off include censor false. asset_url, when present, is /api/stitch/{id}/stream. A bearer token cannot fetch it."

const stitchExportAssetNote = "asset_url is /api/stitch/{id}/stream. A bearer token cannot fetch it; that path accepts a browser session."

type stitchExportBatchArgs struct {
	ProjectIDs    []string `json:"project_ids,omitempty"`
	FolderID      string   `json:"folder_id,omitempty"`
	Revision      *int64   `json:"revision"`
	OperationKey  string   `json:"operation_key"`
	DryRun        bool     `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not queue"`
	WordHighlight *bool    `json:"word_highlight,omitempty" jsonschema:"Optional project-wide word-highlight override; omit to use caption styles."`
	Priority      int      `json:"priority,omitempty" jsonschema:"Optional queue order stored with each job. Lower number renders first: 1 = top of the queue, 900 = bottom. Omit to keep the normal queue priority."`
	stitch.RenderOptions
	Censor *stitchCensorArgs `json:"censor,omitempty" jsonschema:"Optional partial override of saved project/server censor settings. Omit to inherit. Pass enabled false to explicitly disable."`
}

type stitchListExportsArgs struct {
	Limit int `json:"limit,omitempty"`
}

type stitchBatchTarget struct {
	ProjectID string
	ID        pgtype.UUID
	Invalid   bool
}

type stitchExportListRow struct {
	ID        pgtype.UUID
	ProjectID pgtype.UUID
	Kind      string
	Status    string
	Progress  int32
	FilePath  string
	Format    string
	CreatedAt time.Time
}

type stitchExportQueuer interface {
	Enable(ctx context.Context, owner, project pgtype.UUID) (stitch.Snapshot, error)
	QueueExport(ctx context.Context, owner, project pgtype.UUID, revision int64, key string, opts stitch.RenderOptions) (stitch.RenderJob, error)
}

func registerStitchBatchTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_export_batch", Description: stitchExportBatchDescription}, stitchExportBatchMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "batch_export", Description: "Queue exports for up to 20 owned Stitch projects. project_ids is required. settings carries format, quality, caption_mode, and scope; omitted output settings use each project's saved values, then MP4, high, burn, and all defaults. revision and operation_key are optional. When revision is omitted, each project uses its current revision. Requires mcp:write. dry_run checks the same preconditions and does not queue. " + exportCensorDescription + " Lower number renders first: 1 = top of the queue, 900 = bottom."}, batchExportMCP(dbc))
}

type batchExportSettings struct {
	stitch.RenderOptions
	Priority      int               `json:"priority,omitempty" jsonschema:"Optional queue order stored with each job. Lower number renders first: 1 = top of the queue, 900 = bottom. Omit to keep the normal queue priority."`
	WordHighlight *bool             `json:"word_highlight,omitempty" jsonschema:"Optional project-wide word-highlight override; omit to use caption styles."`
	Censor        *stitchCensorArgs `json:"censor,omitempty" jsonschema:"Optional partial override of saved project/server censor settings. Omit to inherit. Pass enabled false to explicitly disable."`
	Revision      *int64            `json:"revision,omitempty"`
	OperationKey  string            `json:"operation_key,omitempty"`
}

type batchExportArgs struct {
	ProjectIDs []string             `json:"project_ids"`
	Settings   *batchExportSettings `json:"settings,omitempty"`
	DryRun     bool                 `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not queue"`
}

type batchExportStore interface {
	stitchExportQueuer
	ProjectRevision(ctx context.Context, caller, project pgtype.UUID) (int64, error)
}

func batchExportMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *batchExportArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *batchExportArgs) (*mcpsdk.CallToolResult, any, error) {
		return batchExportCall(ctx, dbc, a, nil)
	}
}

func batchExportCall(ctx context.Context, dbc *db.DatabaseConnection, a *batchExportArgs, store batchExportStore) (*mcpsdk.CallToolResult, any, error) {
	if err := requireWrite(ctx); err != nil {
		return nil, nil, err
	}
	if a == nil || len(a.ProjectIDs) == 0 {
		return nil, nil, fmt.Errorf("project_ids is required")
	}
	settings := batchExportSettings{}
	if a.Settings != nil {
		settings = *a.Settings
	}
	opts := settings.RenderOptions
	wrapped := stitchExportBatchArgs{
		ProjectIDs:    a.ProjectIDs,
		Revision:      settings.Revision,
		OperationKey:  strings.TrimSpace(settings.OperationKey),
		RenderOptions: opts,
		WordHighlight: settings.WordHighlight,
		Priority:      settings.Priority,
		Censor:        settings.Censor,
	}
	if wrapped.Revision == nil {
		zero := int64(0)
		wrapped.Revision = &zero
	}
	if wrapped.OperationKey == "" {
		wrapped.OperationKey = defaultBatchKey(a.ProjectIDs, applyStitchCensorArg(wrapped.options(), wrapped.Censor))
	}
	targets, _, _, operationKey, renderOpts, err := normalizeStitchExportBatchArgs(&wrapped)
	if err != nil {
		return nil, nil, err
	}
	if store == nil && !stitchDBReady(dbc) && stitchBatchNeedsQueue(targets) {
		return nil, nil, fmt.Errorf("stitch project not found")
	}
	owner := tokenFrom(ctx).UserID
	if store == nil && stitchBatchNeedsQueue(targets) {
		store = stitch.NewStore(dbc)
	}
	jobs := runBatchExport(ctx, store, owner, targets, settings.Revision, operationKey, renderOpts, a.DryRun)
	if err := annotateExportCensor(ctx, dbc, owner, jobs); err != nil {
		return nil, nil, err
	}
	if a.DryRun {
		return jsonResult(dryRunBody(wouldEnqueue, map[string]any{"jobs": jobs}))
	}
	return jsonResult(map[string]any{"jobs": jobs})
}

func runBatchExport(ctx context.Context, store batchExportStore, owner pgtype.UUID, targets []stitchBatchTarget, revision *int64, operationKey string, opts stitch.RenderOptions, dryRun bool) []map[string]any {
	jobs := make([]map[string]any, 0, len(targets))
	for _, target := range targets {
		item := map[string]any{"project_id": target.ProjectID}
		if target.Invalid || !target.ID.Valid {
			item["error"] = "invalid project_id"
			jobs = append(jobs, item)
			continue
		}
		var rev int64
		if revision == nil || dryRun {
			looked, err := store.ProjectRevision(ctx, owner, target.ID)
			if err != nil {
				item["error"] = err.Error()
				jobs = append(jobs, item)
				continue
			}
			if revision == nil {
				rev = looked
			} else {
				rev = *revision
			}
		} else {
			rev = *revision
		}
		if dryRun {
			item["revision"] = rev
			item["status"] = wouldEnqueue
			jobs = append(jobs, item)
			continue
		}
		if _, err := store.Enable(ctx, owner, target.ID); err != nil {
			item["error"] = err.Error()
			jobs = append(jobs, item)
			continue
		}
		job, err := store.QueueExport(ctx, owner, target.ID, rev, stitchBatchOperationKey(operationKey, target.ProjectID), opts)
		if err != nil {
			item["error"] = err.Error()
			jobs = append(jobs, item)
			continue
		}
		item["job_id"] = uuidString(job.ID)
		item["status"] = job.Status
		jobs = append(jobs, item)
	}
	return jobs
}

func defaultBatchKey(ids []string, opts stitch.RenderOptions) string {
	raw, _ := json.Marshal(struct {
		IDs         []string                `json:"ids"`
		Opts        stitch.RenderOptions    `json:"opts"`
		CensorPatch *stitch.CensorOverrides `json:"censor_patch,omitempty"`
	}{ids, opts, opts.CensorPatch})
	sum := sha256.Sum256(raw)
	return "batch-export:" + hex.EncodeToString(sum[:8])
}

func stitchExportBatchMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchExportBatchArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchExportBatchArgs) (*mcpsdk.CallToolResult, any, error) {
		return stitchExportBatchCall(ctx, dbc, a, nil)
	}
}

func stitchExportBatchCall(ctx context.Context, dbc *db.DatabaseConnection, a *stitchExportBatchArgs, store batchExportStore) (*mcpsdk.CallToolResult, any, error) {
	if err := requireWrite(ctx); err != nil {
		return nil, nil, err
	}
	targets, folder, revision, operationKey, opts, err := normalizeStitchExportBatchArgs(a)
	if err != nil {
		return nil, nil, err
	}
	owner := tokenFrom(ctx).UserID
	if folder != "" {
		if !stitchDBReady(dbc) {
			return nil, nil, fmt.Errorf("stitch project not found")
		}
		ids, err := ownedFolderProjectIDs(ctx, dbc, owner, folder)
		if err != nil {
			return nil, nil, err
		}
		targets = stitchBatchTargets(ids)
	} else if store == nil && stitchBatchNeedsQueue(targets) && !stitchDBReady(dbc) {
		return nil, nil, fmt.Errorf("stitch project not found")
	}
	if store == nil && stitchBatchNeedsQueue(targets) {
		store = stitch.NewStore(dbc)
	}
	jobs := runStitchExportBatch(ctx, store, owner, targets, revision, operationKey, opts, a.DryRun)
	if err := annotateExportCensor(ctx, dbc, owner, jobs); err != nil {
		return nil, nil, err
	}
	if a.DryRun {
		return jsonResult(dryRunBody(wouldEnqueue, map[string]any{"jobs": jobs}))
	}
	return jsonResult(map[string]any{"jobs": jobs})
}

func stitchListExportsMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchListExportsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchListExportsArgs) (*mcpsdk.CallToolResult, any, error) {
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		limit := stitchListExportsDefault
		if a != nil {
			limit = clampStitchListExportLimit(a.Limit)
		}
		if !stitchDBReady(dbc) {
			return nil, nil, fmt.Errorf("stitch jobs unavailable")
		}
		rows, err := listCallerStitchRenderJobs(ctx, dbc, tokenFrom(ctx).UserID, limit)
		if err != nil {
			return nil, nil, err
		}
		payload := stitchListExportsPayload(rows)
		jobs, _ := payload["jobs"].([]map[string]any)
		if err := annotateExportCensor(ctx, dbc, tokenFrom(ctx).UserID, jobs); err != nil {
			return nil, nil, err
		}
		return jsonResult(payload)
	}
}

func annotateExportCensor(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, jobs []map[string]any) error {
	if !stitchDBReady(dbc) {
		return nil
	}
	store := stitch.NewStore(dbc)
	for _, job := range jobs {
		if job == nil || job["error"] != nil {
			continue
		}
		if kind, _ := job["kind"].(string); kind != "" && kind != "export" {
			continue
		}
		id, err := parseUUID(firstString(job, "project_id"))
		if err != nil {
			continue
		}
		enabled, err := store.ProjectExportCensorEnabled(ctx, owner, id)
		if errors.Is(err, stitch.ErrNotFound) {
			continue
		}
		if err != nil {
			job["censor_note"] = err.Error()
			continue
		}
		if !enabled {
			job["censor"] = false
		}
	}
	return nil
}

func stitchDBReady(dbc *db.DatabaseConnection) bool {
	return dbc != nil && dbc.Pool != nil
}

func normalizeStitchExportBatchArgs(a *stitchExportBatchArgs) ([]stitchBatchTarget, string, int64, string, stitch.RenderOptions, error) {
	if a == nil || a.Revision == nil || *a.Revision < 0 || strings.TrimSpace(a.OperationKey) == "" || len(a.OperationKey) > 200 {
		return nil, "", 0, "", stitch.RenderOptions{}, fmt.Errorf("revision and bounded operation_key are required")
	}
	folder := strings.TrimSpace(a.FolderID)
	rawIDs := make([]string, 0, len(a.ProjectIDs))
	for _, id := range a.ProjectIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			rawIDs = append(rawIDs, id)
		}
	}
	if folder != "" && len(rawIDs) > 0 {
		return nil, "", 0, "", stitch.RenderOptions{}, fmt.Errorf("provide project_ids or folder_id, not both")
	}
	if folder == "" && len(rawIDs) == 0 {
		return nil, "", 0, "", stitch.RenderOptions{}, fmt.Errorf("project_ids or folder_id is required")
	}
	if len(rawIDs) > stitchExportBatchMax {
		return nil, "", 0, "", stitch.RenderOptions{}, fmt.Errorf("project_ids accepts at most 20")
	}
	if folder != "" {
		if _, err := parseUUID(folder); err != nil {
			return nil, "", 0, "", stitch.RenderOptions{}, fmt.Errorf("invalid folder_id")
		}
		return nil, folder, *a.Revision, a.OperationKey, applyStitchCensorArg(a.options(), a.Censor), nil
	}
	seen := make(map[string]struct{}, len(rawIDs))
	targets := make([]stitchBatchTarget, 0, len(rawIDs))
	for _, raw := range rawIDs {
		id, err := parseUUID(raw)
		if err != nil {
			targets = append(targets, stitchBatchTarget{ProjectID: raw, Invalid: true})
			continue
		}
		canon := uuidString(id)
		if _, ok := seen[canon]; ok {
			continue
		}
		seen[canon] = struct{}{}
		targets = append(targets, stitchBatchTarget{ProjectID: canon, ID: id})
	}
	return targets, "", *a.Revision, a.OperationKey, applyStitchCensorArg(a.options(), a.Censor), nil
}

func (a stitchExportBatchArgs) options() stitch.RenderOptions {
	opts := a.RenderOptions
	opts.Priority = a.Priority
	if a.WordHighlight != nil {
		opts.WordHighlight, opts.WordHighlightSet = *a.WordHighlight, true
	}
	return opts
}

func stitchBatchTargets(ids []pgtype.UUID) []stitchBatchTarget {
	targets := make([]stitchBatchTarget, 0, len(ids))
	for _, id := range ids {
		if !id.Valid {
			continue
		}
		targets = append(targets, stitchBatchTarget{ProjectID: uuidString(id), ID: id})
	}
	return targets
}

func stitchBatchNeedsQueue(targets []stitchBatchTarget) bool {
	for _, target := range targets {
		if !target.Invalid && target.ID.Valid {
			return true
		}
	}
	return false
}

func stitchBatchOperationKey(operationKey, projectID string) string {
	return operationKey + ":" + projectID
}

func runStitchExportBatch(ctx context.Context, store batchExportStore, owner pgtype.UUID, targets []stitchBatchTarget, revision int64, operationKey string, opts stitch.RenderOptions, dryRun bool) []map[string]any {
	jobs := make([]map[string]any, 0, len(targets))
	for _, target := range targets {
		item := map[string]any{"project_id": target.ProjectID}
		if target.Invalid || !target.ID.Valid {
			item["error"] = "invalid project_id"
			jobs = append(jobs, item)
			continue
		}
		if dryRun {
			if _, err := store.ProjectRevision(ctx, owner, target.ID); err != nil {
				item["error"] = err.Error()
				jobs = append(jobs, item)
				continue
			}
			item["revision"] = revision
			item["status"] = wouldEnqueue
			jobs = append(jobs, item)
			continue
		}
		key := stitchBatchOperationKey(operationKey, target.ProjectID)
		if _, err := store.Enable(ctx, owner, target.ID); err != nil {
			item["error"] = err.Error()
			jobs = append(jobs, item)
			continue
		}
		job, err := store.QueueExport(ctx, owner, target.ID, revision, key, opts)
		if err != nil {
			item["error"] = err.Error()
			jobs = append(jobs, item)
			continue
		}
		item["job_id"] = uuidString(job.ID)
		item["status"] = job.Status
		jobs = append(jobs, item)
	}
	return jobs
}

// ownedFolderProjectIDs lists owned, not-archived projects in the folder, up to 20.
func ownedFolderProjectIDs(ctx context.Context, dbc *db.DatabaseConnection, user pgtype.UUID, folderID string) ([]pgtype.UUID, error) {
	folder, err := parseUUID(folderID)
	if err != nil {
		return nil, fmt.Errorf("invalid folder_id")
	}
	if _, err = requireOwnedFolder(ctx, dbc.Queries(ctx), user, folder); err != nil {
		return nil, err
	}
	rows, err := dbc.Queries(ctx).ListStitchProjects(ctx, &db.ListStitchProjectsParams{
		UserID:          user,
		FolderMode:      "folder",
		FolderID:        folder,
		IncludeArchived: false,
		PageOffset:      0,
		PageLimit:       stitchExportBatchMax,
	})
	if err != nil {
		return nil, err
	}
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		if row == nil || !row.ID.Valid {
			continue
		}
		ids = append(ids, row.ID)
	}
	return ids, nil
}

func clampStitchListExportLimit(n int) int {
	if n <= 0 {
		return stitchListExportsDefault
	}
	if n > stitchListExportsMax {
		return stitchListExportsMax
	}
	return n
}

func listCallerStitchRenderJobs(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, limit int) ([]stitchExportListRow, error) {
	if !stitchDBReady(dbc) {
		return nil, fmt.Errorf("stitch jobs unavailable")
	}
	rows, err := sqlcQueries(dbc).ListCallerStitchRenderJobsArgs(ctx, owner, int32(limit))
	if err != nil {
		return nil, err
	}
	out := make([]stitchExportListRow, 0)
	for _, sqlcRow := range rows {
		var row stitchExportListRow
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&row.ID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&row.ProjectID, sqlcRow.ProjectID); err != nil {
				return err
			}
			if err := sqlcAssign(&row.Kind, sqlcRow.RenderKind); err != nil {
				return err
			}
			if err := sqlcAssign(&row.Status, sqlcRow.Status); err != nil {
				return err
			}
			if err := sqlcAssign(&row.Progress, sqlcRow.ProgressPct); err != nil {
				return err
			}
			if err := sqlcAssign(&row.FilePath, sqlcRow.FilePath); err != nil {
				return err
			}
			if err := sqlcAssign(&row.Format, sqlcRow.Format); err != nil {
				return err
			}
			if err := sqlcAssign(&row.CreatedAt, sqlcRow.CreatedAt); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func stitchListExportsPayload(rows []stitchExportListRow) map[string]any {
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, stitchExportListItem(row))
	}
	return map[string]any{"jobs": items, "note": stitchExportAssetNote}
}

func stitchExportListItem(row stitchExportListRow) map[string]any {
	createdAt := ""
	if !row.CreatedAt.IsZero() {
		createdAt = row.CreatedAt.UTC().Format(time.RFC3339)
	}
	item := map[string]any{
		"id":         uuidString(row.ID),
		"project_id": uuidString(row.ProjectID),
		"kind":       row.Kind,
		"status":     row.Status,
		"progress":   row.Progress,
		"created_at": createdAt,
		"mime":       stitchRenderMIME(row.Kind, row.Format),
	}
	if size, ok := stitchExportFileSize(row.FilePath); ok {
		item["size_bytes"] = size
	}
	if row.Status == "ready" && strings.TrimSpace(row.FilePath) != "" && row.ID.Valid {
		item["asset_url"] = "/api/stitch/" + uuidString(row.ID) + "/stream"
	}
	return item
}

func stitchRenderMIME(kind, format string) string {
	if kind == "frame" {
		return "image/png"
	}
	if format == "webm" {
		return "video/webm"
	}
	return "video/mp4"
}

func stitchExportFileSize(path string) (int64, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return 0, false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return 0, false
	}
	return info.Size(), true
}
