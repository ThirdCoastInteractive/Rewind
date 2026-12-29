package mcp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

const exportCancelWhereSQL = `
j.status = 'queued'
AND j.status <> 'cancelled'
AND COALESCE(j.render_kind, 'export') = 'export'
AND ($1::uuid IS NULL OR j.project_id = $1)
AND ($2::uuid IS NULL OR p.folder_id = $2)
AND ($3::text = '' OR (
    ($3 = 'portrait' AND (
        (dims.w > 0 AND dims.h > dims.w)
        OR (dims.w = 0 AND dims.h = 0 AND dims.aspect IN ('9:16', '9/16'))
    ))
    OR ($3 = 'landscape' AND dims.w > 0 AND dims.h > 0 AND dims.w >= dims.h)
    OR ($3 = '9:16' AND (
        dims.aspect IN ('9:16', '9/16')
        OR (dims.w > 0 AND dims.h > 0 AND abs((dims.h / NULLIF(dims.w, 0)) - (16.0 / 9.0)) <= 0.05)
    ))
))
AND ($4::timestamptz IS NULL OR j.created_at < $4)
AND ($5::uuid IS NULL OR j.id = $5)`

const exportCancelFromSQL = `
FROM stitch_jobs j
LEFT JOIN stitch_projects p ON p.id = j.project_id
LEFT JOIN LATERAL (
    SELECT
        CASE
            WHEN COALESCE(j.document_snapshot->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (j.document_snapshot->>'width')::double precision
            WHEN COALESCE(p.document->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (p.document->>'width')::double precision
            ELSE 0
        END AS w,
        CASE
            WHEN COALESCE(j.document_snapshot->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (j.document_snapshot->>'height')::double precision
            WHEN COALESCE(p.document->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (p.document->>'height')::double precision
            ELSE 0
        END AS h,
        lower(COALESCE(
            NULLIF(j.document_snapshot->>'aspect_ratio', ''),
            NULLIF(p.document->>'aspect_ratio', ''),
            NULLIF(j.render_options->>'aspect_ratio', ''),
            ''
        )) AS aspect
) dims ON true
WHERE ` + exportCancelWhereSQL

const exportCancelCountSQL = `SELECT COUNT(*) ` + exportCancelFromSQL

// exportCancelUpdateSQL marks matched queued export rows cancelled.
// It does not delete the row, the file, or anything in the video archive,
// and it does not put a cancelled row back on the queue.
const exportCancelUpdateSQL = `
UPDATE stitch_jobs
SET status = 'cancelled',
    updated_at = NOW(),
    finished_at = NOW(),
    locked_at = NULL,
    locked_by = NULL,
    pid = NULL
WHERE id IN (
    SELECT j.id
    ` + exportCancelFromSQL + `
)
AND status = 'queued'
AND status <> 'cancelled'`

const exportPriorityUpdateSQL = `
UPDATE stitch_jobs
SET priority = $6,
    updated_at = NOW()
WHERE id IN (
    SELECT j.id
    ` + exportCancelFromSQL + `
)
AND status = 'queued'
AND status <> 'cancelled'`

func registerExportQueueTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	registerExportQueueServiceTools(srv, dbc)
}

type cancelStitchExportsArgs struct {
	ProjectID        string `json:"project_id,omitempty" jsonschema:"Stitch project UUID"`
	FolderID         string `json:"folder_id,omitempty" jsonschema:"Stitch folder UUID"`
	Orientation      string `json:"orientation,omitempty" jsonschema:"portrait, landscape, or 9:16"`
	OlderThanSeconds int    `json:"older_than_seconds,omitempty" jsonschema:"Cancel queued exports created more than this many seconds ago"`
	CreatedBefore    string `json:"created_before,omitempty" jsonschema:"RFC3339 cutoff. Queued exports created earlier are cancelled."`
	All              bool   `json:"all,omitempty" jsonschema:"Match every queued stitch export. Still narrowed by the other filters."`
	DryRun           bool   `json:"dry_run,omitempty" jsonschema:"Return the count and do not write"`
	ConfirmToken     string `json:"confirm_token,omitempty" jsonschema:"Must be delete when dry_run is false"`
}

type setStitchExportWorkerArgs struct {
	Paused           *bool  `json:"paused,omitempty" jsonschema:"True pauses claiming. False resumes it."`
	Concurrency      *int   `json:"concurrency,omitempty" jsonschema:"Max stitch jobs in processing. 0 clears the extra cap. 1 to 32 sets it."`
	MemoryLimitBytes *int64 `json:"memory_limit_bytes,omitempty" jsonschema:"Do not start a job when free memory is below this many bytes. 0 clears the floor."`
	DryRun           bool   `json:"dry_run,omitempty" jsonschema:"Return the next settings and do not write"`
}

type setStitchExportPriorityArgs struct {
	JobID            string `json:"job_id,omitempty" jsonschema:"One queued stitch export UUID"`
	ProjectID        string `json:"project_id,omitempty" jsonschema:"Stitch project UUID"`
	FolderID         string `json:"folder_id,omitempty" jsonschema:"Stitch folder UUID"`
	Orientation      string `json:"orientation,omitempty" jsonschema:"portrait, landscape, or 9:16"`
	OlderThanSeconds int    `json:"older_than_seconds,omitempty"`
	CreatedBefore    string `json:"created_before,omitempty" jsonschema:"RFC3339 cutoff"`
	All              bool   `json:"all,omitempty" jsonschema:"Every queued stitch export, narrowed by the other filters"`
	Priority         *int   `json:"priority,omitempty" jsonschema:"0 to 1000. Lower runs first. Default for new jobs is 100. Lower number renders first: 1 = top of the queue, 900 = bottom."`
	DryRun           bool   `json:"dry_run,omitempty" jsonschema:"Return the count and do not write"`
}

type exportCancelFilter struct {
	ProjectID   string
	FolderID    string
	Orientation string
	Before      time.Time
	All         bool
	JobID       string
}

func (f exportCancelFilter) allows() bool {
	return f.All || f.ProjectID != "" || f.FolderID != "" || f.Orientation != "" || !f.Before.IsZero() || f.JobID != ""
}

type exportCancelJob struct {
	ID        string
	Status    string
	Kind      string
	ProjectID string
	FolderID  string
	Width     float64
	Height    float64
	Aspect    string
	Created   time.Time
}

type exportCancelOps struct {
	Count  func(context.Context, exportCancelFilter) (int, error)
	Cancel func(context.Context, exportCancelFilter) (int, error)
}

func runCancelStitchExports(ctx context.Context, a *cancelStitchExportsArgs, ops exportCancelOps) (*mcpsdk.CallToolResult, any, error) {
	if a == nil {
		a = &cancelStitchExportsArgs{}
	}
	if err := requireDeleteConfirm(ctx, a.DryRun, a.ConfirmToken); err != nil {
		return nil, nil, err
	}
	filter, err := parseExportSelector(a.ProjectID, a.FolderID, a.Orientation, a.CreatedBefore, a.OlderThanSeconds, a.All, "", time.Now())
	if err != nil {
		return nil, nil, err
	}
	if ops.Count == nil {
		return nil, nil, fmt.Errorf("a database is required")
	}
	matched, err := ops.Count(ctx, filter)
	if err != nil {
		return nil, nil, err
	}
	body, err := finishExportCancel(a.DryRun, matched, func() (int, error) {
		if ops.Cancel == nil {
			return 0, fmt.Errorf("a database is required")
		}
		return ops.Cancel(ctx, filter)
	})
	if err != nil {
		return nil, nil, err
	}
	return jsonResult(body)
}

func finishExportCancel(dryRun bool, matched int, write func() (int, error)) (map[string]any, error) {
	if matched < 0 {
		return nil, fmt.Errorf("invalid cancel count")
	}
	if dryRun {
		return map[string]any{
			"dry_run": true,
			"count":   matched,
			"status":  "would_cancel",
		}, nil
	}
	if write == nil {
		return nil, fmt.Errorf("cancel write is missing")
	}
	remaining, err := write()
	if err != nil {
		return nil, err
	}
	if remaining != 0 {
		return nil, fmt.Errorf("cancel left %d queued jobs", remaining)
	}
	return map[string]any{
		"dry_run":          false,
		"count":            matched,
		"status":           "cancelled",
		"queued_remaining": remaining,
	}, nil
}

func parseExportSelector(projectID, folderID, orientation, createdBefore string, olderThan int, all bool, jobID string, now time.Time) (exportCancelFilter, error) {
	var f exportCancelFilter
	f.All = all
	var err error
	if f.ProjectID, err = exportQueueUUID(projectID, "project_id"); err != nil {
		return f, err
	}
	if f.FolderID, err = exportQueueUUID(folderID, "folder_id"); err != nil {
		return f, err
	}
	if f.JobID, err = exportQueueUUID(jobID, "job_id"); err != nil {
		return f, err
	}
	if orientation != "" {
		switch strings.ToLower(strings.TrimSpace(orientation)) {
		case "portrait", "landscape":
			f.Orientation = strings.ToLower(strings.TrimSpace(orientation))
		case "9:16", "9/16":
			f.Orientation = "9:16"
		default:
			return f, fmt.Errorf("invalid orientation")
		}
	}
	if createdBefore != "" && olderThan != 0 {
		return f, fmt.Errorf("set only one of older_than_seconds or created_before")
	}
	if olderThan < 0 || olderThan > 10*366*24*3600 {
		return f, fmt.Errorf("invalid older_than_seconds")
	}
	if olderThan > 0 {
		f.Before = now.Add(-time.Duration(olderThan) * time.Second)
	}
	if createdBefore != "" {
		cut, err := time.Parse(time.RFC3339, strings.TrimSpace(createdBefore))
		if err != nil {
			return f, fmt.Errorf("invalid created_before")
		}
		f.Before = cut
	}
	if !f.allows() {
		return f, fmt.Errorf("set project_id, folder_id, orientation, older_than_seconds, created_before, job_id, or all")
	}
	return f, nil
}

func exportQueueUUID(raw, name string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	id, err := parseUUID(raw)
	if err != nil {
		return "", fmt.Errorf("invalid %s", name)
	}
	return uuidString(id), nil
}

func exportFilterArgs(f exportCancelFilter) []any {
	var project, folder, cutoff, job any
	if f.ProjectID != "" {
		project = f.ProjectID
	}
	if f.FolderID != "" {
		folder = f.FolderID
	}
	if !f.Before.IsZero() {
		cutoff = f.Before.UTC()
	}
	if f.JobID != "" {
		job = f.JobID
	}
	return []any{project, folder, f.Orientation, cutoff, job}
}

func dbcExportCancelOps(dbc *db.DatabaseConnection) exportCancelOps {
	return exportCancelOps{
		Count: func(ctx context.Context, f exportCancelFilter) (int, error) {
			return exportCancelCount(ctx, dbc, f)
		},
		Cancel: func(ctx context.Context, f exportCancelFilter) (int, error) {
			n, err := exportCancelExec(ctx, dbc, f)
			if err != nil {
				return n, err
			}
			notifyStitchQueue(ctx, dbc)
			return n, nil
		},
	}
}

func exportCancelCount(ctx context.Context, dbc *db.DatabaseConnection, f exportCancelFilter) (int, error) {
	if err := requireDatabase(dbc); err != nil {
		return 0, err
	}
	var n int64
	if err := dbc.QueryRow(ctx, exportCancelCountSQL, exportFilterArgs(f)...).Scan(&n); err != nil {
		return 0, err
	}
	return int(n), nil
}

func exportCancelExec(ctx context.Context, dbc *db.DatabaseConnection, f exportCancelFilter) (int, error) {
	if err := requireDatabase(dbc); err != nil {
		return 0, err
	}
	if _, err := dbc.Exec(ctx, exportCancelUpdateSQL, exportFilterArgs(f)...); err != nil {
		return 0, err
	}
	return exportCancelCount(ctx, dbc, f)
}

func notifyStitchQueue(ctx context.Context, dbc *db.DatabaseConnection) {
	if dbc == nil || dbc.Pool == nil {
		return
	}
	_, _ = dbc.Exec(ctx, "SELECT pg_notify('stitch_jobs', 'export_queue')")
}

func exportCanvas(width, height float64, aspect string) (string, bool) {
	aspect = strings.ToLower(strings.TrimSpace(aspect))
	nine := aspect == "9:16" || aspect == "9/16"
	if width > 0 && height > 0 && math.Abs((height/width)-(16.0/9.0)) <= 0.05 {
		nine = true
	}
	switch {
	case width > 0 && height > width:
		return "portrait", nine
	case width > 0 && height > 0 && width >= height:
		return "landscape", nine
	case nine:
		return "portrait", nine
	default:
		return "", nine
	}
}

func exportCancelMatches(job exportCancelJob, f exportCancelFilter) bool {
	if job.Status != "queued" || (job.Kind != "" && job.Kind != "export") || !f.allows() {
		return false
	}
	if f.ProjectID != "" && job.ProjectID != f.ProjectID {
		return false
	}
	if f.FolderID != "" && job.FolderID != f.FolderID {
		return false
	}
	if f.JobID != "" && job.ID != f.JobID {
		return false
	}
	if f.Orientation != "" {
		orient, nine := exportCanvas(job.Width, job.Height, job.Aspect)
		switch f.Orientation {
		case "portrait", "landscape":
			if orient != f.Orientation {
				return false
			}
		case "9:16":
			if !nine {
				return false
			}
		default:
			return false
		}
	}
	if !f.Before.IsZero() && (job.Created.IsZero() || !job.Created.Before(f.Before)) {
		return false
	}
	return true
}

func applyExportCancel(jobs []exportCancelJob, f exportCancelFilter, dryRun bool) (count int, writes int, next []exportCancelJob) {
	next = append([]exportCancelJob(nil), jobs...)
	for i := range next {
		if !exportCancelMatches(next[i], f) {
			continue
		}
		count++
		if dryRun {
			continue
		}
		next[i].Status = "cancelled"
		writes++
	}
	return count, writes, next
}

func queuedExportMatches(jobs []exportCancelJob, f exportCancelFilter) int {
	n := 0
	for _, job := range jobs {
		if exportCancelMatches(job, f) {
			n++
		}
	}
	return n
}

type exportWorkerSettings struct {
	Paused           bool
	Concurrency      int
	MemoryLimitBytes int64
}

func mergeExportWorker(cur exportWorkerSettings, paused *bool, concurrency *int, memory *int64) (exportWorkerSettings, error) {
	if paused == nil && concurrency == nil && memory == nil {
		return cur, fmt.Errorf("nothing to set")
	}
	next := cur
	if paused != nil {
		next.Paused = *paused
	}
	if concurrency != nil {
		if *concurrency < 0 || *concurrency > 32 {
			return cur, fmt.Errorf("concurrency must be from 0 to 32")
		}
		next.Concurrency = *concurrency
	}
	if memory != nil {
		if *memory < 0 {
			return cur, fmt.Errorf("memory_limit_bytes must be zero or positive")
		}
		next.MemoryLimitBytes = *memory
	}
	return next, nil
}

func readExportWorker(ctx context.Context, dbc *db.DatabaseConnection) (exportWorkerSettings, error) {
	var cur exportWorkerSettings
	if err := requireDatabase(dbc); err != nil {
		return cur, err
	}
	err := func() error {
		v, err := sqlcQueries(dbc).ExportWorkerSelect(ctx)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&cur.Paused, v.Paused); err != nil {
			return err
		}
		if err = sqlcAssign(&cur.Concurrency, v.Concurrency); err != nil {
			return err
		}
		if err = sqlcAssign(&cur.MemoryLimitBytes, v.MemoryLimitBytes); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return exportWorkerSettings{}, nil
		}
		return cur, err
	}
	return cur, nil
}

func setStitchExportWorker(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setStitchExportWorkerArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *setStitchExportWorkerArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			a = &setStitchExportWorkerArgs{}
		}
		cur, err := readExportWorker(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		next, err := mergeExportWorker(cur, a.Paused, a.Concurrency, a.MemoryLimitBytes)
		if err != nil {
			return nil, nil, err
		}
		status := "saved"
		if a.DryRun {
			status = "would_save"
		} else if err = requireDatabase(dbc); err != nil {
			return nil, nil, err
		} else if err = sqlcQueries(dbc).ExportWorkerUpsertArgs(ctx, next.Paused, next.Concurrency, next.MemoryLimitBytes); err != nil {
			return nil, nil, err
		} else {
			notifyStitchQueue(ctx, dbc)
		}
		return jsonResult(map[string]any{
			"dry_run":            a.DryRun,
			"status":             status,
			"paused":             next.Paused,
			"concurrency":        next.Concurrency,
			"memory_limit_bytes": next.MemoryLimitBytes,
		})
	}
}

func setStitchExportPriority(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setStitchExportPriorityArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *setStitchExportPriorityArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil || a.Priority == nil {
			return nil, nil, fmt.Errorf("priority is required")
		}
		if *a.Priority < 0 || *a.Priority > 1000 {
			return nil, nil, fmt.Errorf("priority must be from 0 to 1000")
		}
		filter, err := parseExportSelector(a.ProjectID, a.FolderID, a.Orientation, a.CreatedBefore, a.OlderThanSeconds, a.All, a.JobID, time.Now())
		if err != nil {
			return nil, nil, err
		}
		matched, err := exportCancelCount(ctx, dbc, filter)
		if err != nil {
			return nil, nil, err
		}
		body := map[string]any{
			"dry_run":  a.DryRun,
			"count":    matched,
			"priority": *a.Priority,
		}
		if a.DryRun {
			body["status"] = "would_set"
			return jsonResult(body)
		}
		args := append(exportFilterArgs(filter), *a.Priority)
		tag, err := dbc.Exec(ctx, exportPriorityUpdateSQL, args...)
		if err != nil {
			return nil, nil, err
		}
		notifyStitchQueue(ctx, dbc)
		body["status"] = "set"
		body["updated"] = tag.RowsAffected()
		return jsonResult(body)
	}
}

func getStitchExportQueue(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *struct{}) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		if err := requireDatabase(dbc); err != nil {
			return nil, nil, err
		}
		var paused bool
		var concurrency int
		var memory int64
		var queued, processing int64
		if err := func() error {
			v, err := sqlcQueries(dbc).ExportQueueStatus(ctx)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&paused, v.Coalesce); err != nil {
				return err
			}
			if err = sqlcAssign(&concurrency, v.Coalesce_2); err != nil {
				return err
			}
			if err = sqlcAssign(&memory, v.Coalesce_3); err != nil {
				return err
			}
			if err = sqlcAssign(&queued, v.Count); err != nil {
				return err
			}
			if err = sqlcAssign(&processing, v.Count_2); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"paused":             paused,
			"concurrency":        concurrency,
			"memory_limit_bytes": memory,
			"queued":             queued,
			"processing":         processing,
		})
	}
}
