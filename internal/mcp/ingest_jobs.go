package mcp

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/internal/videoid"
)

const (
	ingestJobDefaultLimit = 50
	ingestJobMaxLimit     = 500
	ingestJobDedupeScan   = 5000
)

type listIngestJobsArgs struct {
	VideoID string `json:"video_id,omitempty" jsonschema:"Archived video UUID. Omit to list recent jobs. An unknown id is not found."`
	Limit   int    `json:"limit,omitempty" jsonschema:"Page size. Default 50. Maximum 500."`
	Cursor  string `json:"cursor,omitempty" jsonschema:"Opaque keyset cursor from next_cursor."`
	Dedupe  bool   `json:"dedupe,omitempty" jsonschema:"Collapse rows that share a normalized source URL and job type. Keeps the newest row and sets count."`
}

// registerIngestJobTools registers list_ingest_jobs. The parent wires this into NewServer.
func registerIngestJobTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_ingest_jobs",
		Description: "List ingest and asset jobs, newest first. Omit video_id for recent jobs; an unknown video_id is not found. limit defaults to 50 and caps at 500. cursor is the previous next_cursor. dedupe=true collapses rows that share a normalized source URL and job type, keeping the newest row and setting count. Each job has id, pool (ingest or asset), scope, status, step, percent, attempts, created_at, updated_at, and last_error. A job without a step omits step and percent.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *listIngestJobsArgs) (*mcpsdk.CallToolResult, any, error) {
		if a == nil {
			a = &listIngestJobsArgs{}
		}
		out, err := listIngestJobs(ctx, dbc, *a)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(out)
	})
}

type ingestJobRow struct {
	ID        string
	CreatedAt time.Time
	URL       string
	Kind      string
	Pool      string
	Item      map[string]any
}

func listIngestJobs(ctx context.Context, dbc *db.DatabaseConnection, args listIngestJobsArgs) (map[string]any, error) {
	id, err := optionalUUID(args.VideoID)
	if err != nil {
		return nil, errors.New("not found")
	}
	cursorAt, cursorID, err := decodeIngestJobCursor(args.Cursor)
	if err != nil {
		return nil, err
	}
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("database is required")
	}
	if id.Valid {
		if _, err := dbc.Queries(ctx).GetVideoByID(ctx, id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, errors.New("not found")
			}
			return nil, err
		}
	}
	limit := normalizeIngestJobLimit(args.Limit)
	fetch := limit + 1
	if args.Dedupe {
		fetch = ingestJobDedupeScan
	}
	rows, err := queryIngestJobs(ctx, dbc, id.Valid, uuidString(id), cursorAt, cursorID, fetch)
	if err != nil {
		return nil, err
	}
	jobs, next, more := collapseIngestJobs(rows, args.Dedupe, limit, fetch)
	out := map[string]any{
		"jobs":        jobs,
		"limit":       limit,
		"next_cursor": nil,
	}
	if id.Valid {
		out["video_id"] = uuidString(id)
	}
	if more && next != nil {
		out["next_cursor"] = encodeIngestJobCursor(next.CreatedAt, next.ID)
	}
	return out, nil
}

func normalizeIngestJobLimit(limit int) int {
	if limit <= 0 {
		return ingestJobDefaultLimit
	}
	if limit > ingestJobMaxLimit {
		return ingestJobMaxLimit
	}
	return limit
}

func encodeIngestJobCursor(at time.Time, id string) string {
	payload := at.UTC().Format(time.RFC3339Nano) + "|" + id
	return base64.StdEncoding.EncodeToString([]byte(payload))
}

func decodeIngestJobCursor(raw string) (time.Time, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, "", nil
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return time.Time{}, "", errors.New("invalid cursor")
	}
	text, id, ok := strings.Cut(string(decoded), "|")
	if !ok || strings.TrimSpace(id) == "" {
		return time.Time{}, "", errors.New("invalid cursor")
	}
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}, "", errors.New("invalid cursor")
	}
	if _, err := parseUUID(id); err != nil {
		return time.Time{}, "", errors.New("invalid cursor")
	}
	return at, id, nil
}

func queryIngestJobs(ctx context.Context, dbc *db.DatabaseConnection, filterVideo bool, videoID string, cursorAt time.Time, cursorID string, fetch int) ([]ingestJobRow, error) {
	args := []any{}
	where := []string{}
	if filterVideo {
		args = append(args, videoID)
		where = append(where, fmt.Sprintf("dj.video_id = $%d::uuid", len(args)))
	}
	if cursorID != "" {
		args = append(args, cursorAt.UTC(), cursorID)
		where = append(where, fmt.Sprintf("(ij.created_at, ij.id) < ($%d::timestamptz, $%d::uuid)", len(args)-1, len(args)))
	}
	args = append(args, fetch)
	filter := ""
	if len(where) > 0 {
		filter = "WHERE " + strings.Join(where, " AND ")
	}
	query := fmt.Sprintf(`
SELECT ij.id::text,
       COALESCE(ij.asset_scope, ''),
       ij.status::text,
       ij.attempts,
       ij.last_error,
       ij.created_at,
       ij.updated_at,
       ij.progress,
       dj.url,
       COALESCE(dj.kind, ''),
       COALESCE(dj.video_id::text, ''),
       CASE
         WHEN (ij.asset_scope IS NOT NULL AND btrim(ij.asset_scope) <> '')
           OR (
             (dj.spool_dir IS NULL OR btrim(dj.spool_dir) = '')
             AND (dj.info_json_path IS NULL OR btrim(dj.info_json_path) = '')
           )
         THEN 'asset'
         ELSE 'ingest'
       END
FROM ingest_jobs ij
JOIN download_jobs dj ON dj.id = ij.download_job_id
%s
ORDER BY ij.created_at DESC, ij.id DESC
LIMIT $%d::int`, filter, len(args))
	pgxRows, err := dbc.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer pgxRows.Close()
	out := []ingestJobRow{}
	for pgxRows.Next() {
		var (
			id, scope, status, url, kind, videoID, pool string
			attempts                                    int32
			lastError                                   *string
			created, updated                            time.Time
			progress                                    []byte
		)
		if err := pgxRows.Scan(&id, &scope, &status, &attempts, &lastError, &created, &updated, &progress, &url, &kind, &videoID, &pool); err != nil {
			return nil, err
		}
		item := map[string]any{
			"id":         id,
			"pool":       pool,
			"scope":      strings.TrimSpace(scope),
			"status":     status,
			"attempts":   attempts,
			"created_at": formatJobTime(created),
			"updated_at": formatJobTime(updated),
			"last_error": nil,
			"step":       nil,
			"percent":    nil,
			"url":        url,
			"kind":       strings.TrimSpace(kind),
		}
		if videoID != "" {
			item["video_id"] = videoID
		}
		if lastError != nil && strings.TrimSpace(*lastError) != "" {
			item["last_error"] = *lastError
		}
		if step, pct, ok := ingest.ParseIngestProgress(progress); ok {
			item["step"] = step
			item["percent"] = pct
		}
		out = append(out, ingestJobRow{
			ID:        id,
			CreatedAt: created,
			URL:       url,
			Kind:      kind,
			Pool:      pool,
			Item:      item,
		})
	}
	return out, pgxRows.Err()
}

func formatJobTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func ingestJobType(kind, pool string) string {
	kind = strings.TrimSpace(kind)
	if kind != "" {
		return kind
	}
	if pool = strings.TrimSpace(pool); pool != "" {
		return pool
	}
	return "ingest"
}

func ingestJobURLKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if normalized, _, err := videoid.NormalizeSourceURL(raw); err == nil && normalized != "" {
		return normalized
	}
	return strings.ToLower(raw)
}

func ingestJobDedupeKey(row ingestJobRow) string {
	return ingestJobURLKey(row.URL) + "\n" + ingestJobType(row.Kind, row.Pool)
}

// collapseIngestJobs keeps newest-first rows. dedupe collapses by normalized
// URL and job type inside this scan. scanCap is the number of rows fetched;
// a full scan cap means a later page may exist.
func collapseIngestJobs(rows []ingestJobRow, dedupe bool, limit, scanCap int) ([]map[string]any, *ingestJobRow, bool) {
	if limit <= 0 {
		limit = ingestJobDefaultLimit
	}
	if !dedupe {
		more := len(rows) > limit
		kept := rows
		if more {
			kept = rows[:limit]
		}
		return ingestJobItems(kept, nil, false), cursorRow(kept, more), more
	}
	order := []string{}
	counts := map[string]int{}
	first := map[string]ingestJobRow{}
	var last *ingestJobRow
	more := false
	for i := range rows {
		row := rows[i]
		key := ingestJobDedupeKey(row)
		if _, seen := first[key]; seen {
			counts[key]++
			last = &rows[i]
			continue
		}
		if len(order) == limit {
			more = true
			break
		}
		order = append(order, key)
		counts[key] = 1
		first[key] = row
		last = &rows[i]
	}
	if !more && scanCap > 0 && len(rows) >= scanCap {
		more = true
	}
	kept := make([]ingestJobRow, 0, len(order))
	for _, key := range order {
		kept = append(kept, first[key])
	}
	var cursor *ingestJobRow
	if more {
		cursor = last
	}
	return ingestJobItems(kept, counts, true), cursor, more
}

func cursorRow(kept []ingestJobRow, more bool) *ingestJobRow {
	if !more || len(kept) == 0 {
		return nil
	}
	row := kept[len(kept)-1]
	return &row
}

func ingestJobItems(rows []ingestJobRow, counts map[string]int, dedupe bool) []map[string]any {
	jobs := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		item := map[string]any{}
		for key, value := range row.Item {
			item[key] = value
		}
		if item["id"] == nil {
			item["id"] = row.ID
		}
		if dedupe {
			item["url"] = row.URL
			item["kind"] = ingestJobType(row.Kind, row.Pool)
			item["count"] = counts[ingestJobDedupeKey(row)]
		}
		jobs = append(jobs, item)
	}
	return jobs
}
