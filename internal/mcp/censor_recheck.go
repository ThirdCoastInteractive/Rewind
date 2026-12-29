package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

type censorRecheckArgs struct {
	ProjectIDs        []string `json:"project_ids,omitempty" jsonschema:"Optional Stitch project ids. Empty checks every project you can edit."`
	Since             string   `json:"since,omitempty" jsonschema:"Keep a project only when its latest finished export finished_at is on or after this YYYY-MM-DD or RFC3339 time."`
	DryRun            *bool    `json:"dry_run,omitempty" jsonschema:"Default true. The report is computed either way and nothing is written."`
	NeedsReexportOnly *bool    `json:"needs_reexport_only,omitempty" jsonschema:"Default false. When true, omit exports that do not need a re-export."`
}

type censorRecheckRow struct {
	ProjectID     string `json:"project_id"`
	ExportID      string `json:"export_id,omitempty"`
	NeedsReexport bool   `json:"needs_reexport"`
	Reason        string `json:"reason,omitempty"`
}

const censorRecheckOneSQL = `
SELECT j.id::text, j.document_snapshot, j.censor_result, j.finished_at
FROM stitch_jobs j
WHERE j.project_id = $1
  AND COALESCE(j.render_kind, 'export') = 'export'
  AND j.status = 'ready'
  AND j.finished_at IS NOT NULL
ORDER BY j.finished_at DESC
LIMIT 1`

const censorRecheckOneNoColumnSQL = `
SELECT j.id::text, j.document_snapshot, NULL::jsonb, j.finished_at
FROM stitch_jobs j
WHERE j.project_id = $1
  AND COALESCE(j.render_kind, 'export') = 'export'
  AND j.status = 'ready'
  AND j.finished_at IS NOT NULL
ORDER BY j.finished_at DESC
LIMIT 1`

const censorRecheckAllSQL = `
SELECT DISTINCT ON (j.project_id)
       j.project_id::text, j.id::text, j.document_snapshot, j.censor_result, j.finished_at
FROM stitch_jobs j
JOIN stitch_projects p ON p.id = j.project_id
WHERE COALESCE(j.render_kind, 'export') = 'export'
  AND j.status = 'ready'
  AND j.finished_at IS NOT NULL
  AND (
        p.created_by = $1
        OR EXISTS (
            SELECT 1 FROM stitch_project_grants g
            WHERE g.project_id = p.id AND g.user_id = $1 AND g.role = 'editor'
        )
        OR EXISTS (SELECT 1 FROM users u WHERE u.id = $1 AND u.role = 'admin')
  )
ORDER BY j.project_id, j.finished_at DESC`

const censorRecheckAllNoColumnSQL = `
SELECT DISTINCT ON (j.project_id)
       j.project_id::text, j.id::text, j.document_snapshot, NULL::jsonb, j.finished_at
FROM stitch_jobs j
JOIN stitch_projects p ON p.id = j.project_id
WHERE COALESCE(j.render_kind, 'export') = 'export'
  AND j.status = 'ready'
  AND j.finished_at IS NOT NULL
  AND (
        p.created_by = $1
        OR EXISTS (
            SELECT 1 FROM stitch_project_grants g
            WHERE g.project_id = p.id AND g.user_id = $1 AND g.role = 'editor'
        )
        OR EXISTS (SELECT 1 FROM users u WHERE u.id = $1 AND u.role = 'admin')
  )
ORDER BY j.project_id, j.finished_at DESC`

func censorRecheckExports(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *censorRecheckArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *censorRecheckArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil {
			in = &censorRecheckArgs{}
		}
		only := in.NeedsReexportOnly != nil && *in.NeedsReexportOnly
		rows, err := runCensorRecheck(ctx, dbc, in.ProjectIDs, in.Since)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"dry_run":             dryRunOn(in.DryRun),
			"needs_reexport_only": only,
			"exports":             filterCensorRecheck(rows, only),
		})
	}
}

func dryRunOn(v *bool) bool {
	return v == nil || *v
}

func runCensorRecheck(ctx context.Context, dbc *db.DatabaseConnection, projectIDs []string, sinceRaw string) ([]censorRecheckRow, error) {
	tok := tokenFrom(ctx)
	if tok == nil {
		return nil, fmt.Errorf("authentication required")
	}
	if dbc == nil || dbc.Pool == nil {
		return nil, errNotFound
	}
	since, err := parseCensorSince(sinceRaw)
	if err != nil {
		return nil, err
	}
	if len(projectIDs) == 0 {
		return recheckAllExports(ctx, dbc, tok.UserID, since)
	}
	rows := make([]censorRecheckRow, 0, len(projectIDs))
	for _, rawID := range projectIDs {
		id, parseErr := parseUUID(rawID)
		if parseErr != nil {
			return nil, errNotFound
		}
		if _, resolveErr := stitch.NewStore(dbc).ResolveOwner(ctx, tok.UserID, id); resolveErr != nil {
			if errors.Is(resolveErr, stitch.ErrNotFound) {
				return nil, errNotFound
			}
			return nil, resolveErr
		}
		exp, found, columnMissing, loadErr := loadLatestFinishedExport(ctx, dbc, id)
		if loadErr != nil {
			return nil, loadErr
		}
		if !found {
			rows = append(rows, censorRecheckRow{ProjectID: uuidString(id)})
			continue
		}
		if since != nil && exp.FinishedAt.Before(*since) {
			continue
		}
		rows = append(rows, recheckFinishedExport(exp, columnMissing))
	}
	return rows, nil
}

type finishedCensorExport struct {
	ProjectID    string
	ExportID     string
	Document     []byte
	CensorResult []byte
	FinishedAt   time.Time
}

func recheckAllExports(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, since *time.Time) ([]censorRecheckRow, error) {
	list, columnMissing, err := loadFinishedExports(ctx, dbc, owner)
	if err != nil {
		return nil, err
	}
	rows := make([]censorRecheckRow, 0, len(list))
	for _, exp := range list {
		if since != nil && exp.FinishedAt.Before(*since) {
			continue
		}
		rows = append(rows, recheckFinishedExport(exp, columnMissing))
	}
	return rows, nil
}

func recheckFinishedExport(exp finishedCensorExport, columnMissing bool) censorRecheckRow {
	raw := exp.CensorResult
	if columnMissing {
		raw = nil
	}
	return censorRecheckRowFrom(exp.ProjectID, exp.ExportID, raw)
}

func loadLatestFinishedExport(ctx context.Context, dbc *db.DatabaseConnection, project pgtype.UUID) (finishedCensorExport, bool, bool, error) {
	exp, err := scanOneFinishedExport(ctx, dbc, censorRecheckOneSQL, project)
	if err != nil && missingCensorColumn(err) {
		exp, err = scanOneFinishedExport(ctx, dbc, censorRecheckOneNoColumnSQL, project)
		if errors.Is(err, pgx.ErrNoRows) {
			return finishedCensorExport{ProjectID: uuidString(project)}, false, true, nil
		}
		if err != nil {
			return finishedCensorExport{}, false, true, err
		}
		exp.ProjectID = uuidString(project)
		return exp, exp.ExportID != "", true, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return finishedCensorExport{ProjectID: uuidString(project)}, false, false, nil
	}
	if err != nil {
		return finishedCensorExport{}, false, false, err
	}
	exp.ProjectID = uuidString(project)
	return exp, exp.ExportID != "", false, nil
}

func scanOneFinishedExport(ctx context.Context, dbc *db.DatabaseConnection, query string, project pgtype.UUID) (finishedCensorExport, error) {
	var exp finishedCensorExport
	err := dbc.QueryRow(ctx, query, project).Scan(&exp.ExportID, &exp.Document, &exp.CensorResult, &exp.FinishedAt)
	return exp, err
}

func loadFinishedExports(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID) ([]finishedCensorExport, bool, error) {
	list, err := scanFinishedExports(ctx, dbc, censorRecheckAllSQL, owner)
	if err != nil && missingCensorColumn(err) {
		list, err = scanFinishedExports(ctx, dbc, censorRecheckAllNoColumnSQL, owner)
		return list, true, err
	}
	return list, false, err
}

func scanFinishedExports(ctx context.Context, dbc *db.DatabaseConnection, query string, owner pgtype.UUID) ([]finishedCensorExport, error) {
	rows, err := dbc.Query(ctx, query, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []finishedCensorExport
	for rows.Next() {
		var exp finishedCensorExport
		if err := rows.Scan(&exp.ProjectID, &exp.ExportID, &exp.Document, &exp.CensorResult, &exp.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, exp)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []finishedCensorExport{}
	}
	return out, nil
}

func parseCensorSince(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return &t, nil
	}
	t, err := time.ParseInLocation("2006-01-02", raw, time.UTC)
	if err != nil {
		return nil, fmt.Errorf("since must be a date (YYYY-MM-DD) or RFC3339")
	}
	return &t, nil
}

func documentFromExportSnapshot(raw []byte) (stitch.Document, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return stitch.Document{}, nil
	}
	var snap struct {
		Document stitch.Document `json:"document"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return stitch.Document{}, err
	}
	if len(snap.Document.Segments) > 0 || snap.Document.Title != "" || snap.Document.Version != 0 {
		return snap.Document, nil
	}
	var doc stitch.Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return stitch.Document{}, err
	}
	return doc, nil
}

// censorRecheckRowFrom reads needs_reexport and reason from the stored censor_result.
func censorRecheckRowFrom(projectID, exportID string, raw []byte) censorRecheckRow {
	needs, reason := censor.NeedsReexport(raw)
	return censorRecheckRow{
		ProjectID:     projectID,
		ExportID:      exportID,
		NeedsReexport: needs,
		Reason:        reason,
	}
}

func filterCensorRecheck(rows []censorRecheckRow, only bool) []censorRecheckRow {
	if rows == nil {
		rows = []censorRecheckRow{}
	}
	if !only {
		return rows
	}
	out := make([]censorRecheckRow, 0, len(rows))
	for _, row := range rows {
		if row.NeedsReexport {
			out = append(out, row)
		}
	}
	return out
}
