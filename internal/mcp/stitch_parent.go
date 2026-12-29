package mcp

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/toolerr"
)

// Kinoween short → long ids below are prefixes only. Do not backfill them.
// S1a → L1 17d382cb, S2a → L2 5d9c57eb, S3a/S3b → L3 e11a23c5.

const (
	shortParentDefaultLimit = 50
	shortParentMaxLimit     = 500

	// listShortsWithParentsSQL lists owned portrait projects, plus any project
	// that already has a parent. Keyset is (updated_at, id) descending.
	listShortsWithParentsSQL = `
SELECT s.id,
       s.title,
       COALESCE(s.youtube_video_id, ''),
       s.parent_project_id,
       COALESCE(p.title, ''),
       COALESCE(p.youtube_video_id, ''),
       s.updated_at
FROM stitch_projects s
LEFT JOIN stitch_projects p ON p.id = s.parent_project_id
WHERE s.created_by = $1
  AND (
    s.parent_project_id IS NOT NULL
    OR (
      COALESCE(s.document->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$'
      AND COALESCE(s.document->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$'
      AND (s.document->>'height')::float8 > (s.document->>'width')::float8
      AND (s.document->>'width')::float8 > 0
    )
  )
  AND ($2::bool = FALSE OR s.parent_project_id IS NULL)
  AND ($3::timestamptz IS NULL OR (s.updated_at, s.id) < ($3::timestamptz, $4::uuid))
ORDER BY s.updated_at DESC, s.id DESC
LIMIT $5`
)

type setProjectYouTubeIDArgs struct {
	ProjectID      string  `json:"project_id" jsonschema:"Owned stitch project UUID."`
	YouTubeVideoID *string `json:"youtube_video_id" jsonschema:"YouTube video id. Eleven characters of [A-Za-z0-9_-] is typical. Null or empty clears. Whitespace and other characters are rejected."`
}

type setProjectParentArgs struct {
	ProjectID       string  `json:"project_id" jsonschema:"Owned stitch project UUID."`
	ParentProjectID *string `json:"parent_project_id" jsonschema:"Parent stitch project UUID owned by the same user. Null or empty clears. A project cannot be its own parent."`
}

type listShortsWithParentsArgs struct {
	Limit             int    `json:"limit,omitempty" jsonschema:"Page size. Default 50. Maximum 500."`
	Cursor            string `json:"cursor,omitempty" jsonschema:"Opaque keyset cursor from next_cursor."`
	MissingParentOnly bool   `json:"missing_parent_only,omitempty" jsonschema:"When true, only shorts whose parent_project_id is null."`
}

type shortParentFields struct {
	ID              pgtype.UUID
	Title           string
	YouTubeID       *string
	ParentID        pgtype.UUID
	ParentTitle     *string
	ParentYouTubeID *string
	UpdatedAt       time.Time
}

// RegisterStitchParentTools registers parent and YouTube id tools.
// The server owns registration order; this function does not edit server.go.
func RegisterStitchParentTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "set_project_youtube_id",
		Description: "Set or clear youtube_video_id on an owned stitch project. Eleven characters of [A-Za-z0-9_-] is typical. Null or empty clears. Whitespace and other characters are rejected. Setting an id marks the calendar item published and locked. Clearing a published calendar item is admin-only. Does not render or upload. Requires mcp:write.",
	}, setProjectYouTubeID(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "set_project_parent",
		Description: "Set or clear parent_project_id on an owned stitch project. Null or empty clears. The parent must be a different project owned by the same user. Does not render or upload. Requires mcp:write.",
	}, setProjectParent(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_shorts_with_parents",
		Description: "List owned short stitch projects with parent and YouTube ids. A short is a portrait project (document height greater than width) or a project that already has a parent. missing_parent_only keeps rows whose parent_project_id is null. limit defaults to 50 and clamps to 500. cursor is the opaque keyset from next_cursor. Each row has id, title, youtube_video_id, parent_project_id, parent_title, parent_youtube_video_id, and parent_live. parent_live is true only when the parent YouTube id is non-empty. Read-only. Requires mcp:read.",
	}, listShortsWithParents(dbc))
}

func setProjectYouTubeID(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setProjectYouTubeIDArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *setProjectYouTubeIDArgs) (*mcpsdk.CallToolResult, any, error) {
		if a == nil {
			a = &setProjectYouTubeIDArgs{}
		}
		user, err := stitchLibraryWriter(ctx)
		if err != nil {
			return nil, nil, err
		}
		project, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		normalized, err := stitch.NormalizeYouTubeVideoID(a.YouTubeVideoID)
		if err != nil {
			return nil, nil, err
		}
		clearing := normalized == nil || strings.TrimSpace(*normalized) == ""
		if clearing && stitchDBReady(dbc) {
			if blocked, blockErr := refusePublishedYouTubeClear(ctx, dbc, uuidString(project)); blocked != nil || blockErr != nil {
				return blocked, nil, blockErr
			}
		}
		if err := stitch.NewStore(dbc).SetYouTubeID(ctx, user, project, normalized); err != nil {
			return nil, nil, err
		}
		out := map[string]any{
			"project_id":       uuidString(project),
			"youtube_video_id": stringOrNil(normalized),
		}
		if !clearing && stitchDBReady(dbc) {
			if warn := markCalendarItemPublished(ctx, dbc, uuidString(project), *normalized); warn != "" {
				out["warning"] = warn
			}
		}
		return jsonResult(out)
	}
}

func refusePublishedYouTubeClear(ctx context.Context, dbc *db.DatabaseConnection, projectID string) (*mcpsdk.CallToolResult, error) {
	_, _, items, err := loadCalendarItems(ctx, dbc)
	if err != nil {
		return nil, err
	}
	item, ok := itemForProject(items, projectID)
	if !ok || !strings.EqualFold(firstString(item, "status", "Status"), "published") {
		return nil, nil
	}
	token := tokenFrom(ctx)
	if token != nil && runtimecfg.RequireAdmin(ctx, dbc, token.UserID) == nil {
		return nil, nil
	}
	te := toolerr.New("LOCKED", "published calendar item cannot be cleared")
	te.Current = item
	blocked, _, blockErr := codedErrorResult(te)
	return blocked, blockErr
}

func markCalendarItemPublished(ctx context.Context, dbc *db.DatabaseConnection, projectID, youtubeID string) string {
	svc, channelID, err := calendarWithChannel(ctx, dbc, "")
	if err != nil {
		return err.Error()
	}
	if err = svc.RecordPublishAttempt(ctx, channelID, projectID, strings.TrimSpace(youtubeID), "published", "", false, true); err != nil {
		return err.Error()
	}
	return ""
}

func setProjectParent(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setProjectParentArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *setProjectParentArgs) (*mcpsdk.CallToolResult, any, error) {
		if a == nil {
			a = &setProjectParentArgs{}
		}
		user, err := stitchLibraryWriter(ctx)
		if err != nil {
			return nil, nil, err
		}
		project, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		parent, err := optionalParentID(a.ParentProjectID)
		if err != nil {
			return nil, nil, err
		}
		if err := stitch.NewStore(dbc).SetParent(ctx, user, project, parent); err != nil {
			return nil, nil, err
		}
		var parentOut any
		if parent != nil && parent.Valid {
			parentOut = uuidString(*parent)
		}
		return jsonResult(map[string]any{
			"project_id":        uuidString(project),
			"parent_project_id": parentOut,
		})
	}
}

func listShortsWithParents(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listShortsWithParentsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *listShortsWithParentsArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireStitchRead(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			a = &listShortsWithParentsArgs{}
		}
		user, err := stitchLibraryUser(ctx)
		if err != nil {
			return nil, nil, err
		}
		out, err := queryShortsWithParents(ctx, dbc, user, *a)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(out)
	}
}

func optionalParentID(raw *string) (*pgtype.UUID, error) {
	if raw == nil || *raw == "" {
		return nil, nil
	}
	if strings.TrimSpace(*raw) != *raw {
		return nil, errors.New("invalid parent project id")
	}
	id, err := parseUUID(*raw)
	if err != nil {
		return nil, errors.New("invalid parent project id")
	}
	return &id, nil
}

func normalizeShortParentLimit(limit int) int {
	if limit <= 0 {
		return shortParentDefaultLimit
	}
	if limit > shortParentMaxLimit {
		return shortParentMaxLimit
	}
	return limit
}

func shortParentLive(id *string) bool {
	return id != nil && *id != ""
}

func stringOrNil(v *string) any {
	if !shortParentLive(v) {
		return nil
	}
	return *v
}

func uuidOrNil(id pgtype.UUID) any {
	if !id.Valid {
		return nil
	}
	return uuidString(id)
}

func shortParentRow(row shortParentFields) map[string]any {
	var parentTitle any
	if row.ParentID.Valid && row.ParentTitle != nil {
		parentTitle = *row.ParentTitle
	}
	return map[string]any{
		"id":                      uuidString(row.ID),
		"title":                   row.Title,
		"youtube_video_id":        stringOrNil(row.YouTubeID),
		"parent_project_id":       uuidOrNil(row.ParentID),
		"parent_title":            parentTitle,
		"parent_youtube_video_id": stringOrNil(row.ParentYouTubeID),
		"parent_live":             shortParentLive(row.ParentYouTubeID),
	}
}

func encodeShortParentCursor(at time.Time, id pgtype.UUID) string {
	raw := strconv.FormatInt(at.UTC().UnixNano(), 10) + "|" + uuidString(id)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeShortParentCursor(raw string) (time.Time, pgtype.UUID, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, pgtype.UUID{}, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return time.Time{}, pgtype.UUID{}, errors.New("invalid cursor")
	}
	nanoText, idText, ok := strings.Cut(string(decoded), "|")
	if !ok || nanoText == "" || strings.TrimSpace(idText) == "" {
		return time.Time{}, pgtype.UUID{}, errors.New("invalid cursor")
	}
	nano, err := strconv.ParseInt(nanoText, 10, 64)
	if err != nil {
		return time.Time{}, pgtype.UUID{}, errors.New("invalid cursor")
	}
	id, err := parseUUID(idText)
	if err != nil {
		return time.Time{}, pgtype.UUID{}, errors.New("invalid cursor")
	}
	return time.Unix(0, nano).UTC(), id, nil
}

func pageShortParents(rows []shortParentFields, limit int) ([]map[string]any, any, bool) {
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, shortParentRow(row))
	}
	var next any
	if more && len(rows) > 0 {
		last := rows[len(rows)-1]
		next = encodeShortParentCursor(last.UpdatedAt, last.ID)
	}
	return out, next, more
}

func queryShortsWithParents(ctx context.Context, dbc *db.DatabaseConnection, user pgtype.UUID, args listShortsWithParentsArgs) (map[string]any, error) {
	if !user.Valid {
		return nil, errors.New("authentication required")
	}
	at, cursorID, err := decodeShortParentCursor(args.Cursor)
	if err != nil {
		return nil, err
	}
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("database is required")
	}
	limit := normalizeShortParentLimit(args.Limit)
	cursorAt := pgtype.Timestamptz{}
	cursorUUID := pgtype.UUID{}
	if !at.IsZero() {
		cursorAt = pgtype.Timestamptz{Time: at, Valid: true}
		cursorUUID = cursorID
	}
	rows, err := dbc.Query(ctx, listShortsWithParentsSQL, user, args.MissingParentOnly, cursorAt, cursorUUID, limit+1)
	if err != nil {
		if db.IsUndefinedColumnErr(err) {
			return nil, fmt.Errorf("stitch project parent columns are unavailable")
		}
		return nil, err
	}
	scanned, err := scanShortParentRows(rows)
	if err != nil {
		if db.IsUndefinedColumnErr(err) {
			return nil, fmt.Errorf("stitch project parent columns are unavailable")
		}
		return nil, err
	}
	page, next, more := pageShortParents(scanned, limit)
	return map[string]any{
		"shorts":      page,
		"limit":       limit,
		"next_cursor": next,
		"has_more":    more,
	}, nil
}

func scanShortParentRows(rows pgx.Rows) ([]shortParentFields, error) {
	defer rows.Close()
	out := make([]shortParentFields, 0)
	for rows.Next() {
		var row shortParentFields
		var youtube, parentTitle, parentYouTube string
		if err := rows.Scan(&row.ID, &row.Title, &youtube, &row.ParentID, &parentTitle, &parentYouTube, &row.UpdatedAt); err != nil {
			return nil, err
		}
		if youtube != "" {
			value := youtube
			row.YouTubeID = &value
		}
		if row.ParentID.Valid {
			title := parentTitle
			row.ParentTitle = &title
		}
		if parentYouTube != "" {
			value := parentYouTube
			row.ParentYouTubeID = &value
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// AttachProjectParent adds parent_project_id, youtube_video_id, and parent_title
// to a get_stitch_project payload when those values are known. A missing column
// or a nil payload leaves the map unchanged.
func AttachProjectParent(ctx context.Context, dbc *db.DatabaseConnection, projectID pgtype.UUID, payload map[string]any) {
	if ctx == nil || dbc == nil || dbc.Pool == nil || payload == nil || !projectID.Valid {
		return
	}
	var parent pgtype.UUID
	var youtube, parentTitle *string
	err := func() error {
		v, err := sqlcQueries(dbc).AttachProjectParentArgs(ctx, projectID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&parent, v.ParentProjectID); err != nil {
			return err
		}
		if err = sqlcAssign(&youtube, v.YoutubeVideoID); err != nil {
			return err
		}
		if err = sqlcAssign(&parentTitle, v.Title); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return
	}
	if parent.Valid {
		payload["parent_project_id"] = uuidString(parent)
	} else {
		payload["parent_project_id"] = nil
	}
	payload["youtube_video_id"] = stringOrNil(youtube)
	if parent.Valid && parentTitle != nil {
		payload["parent_title"] = *parentTitle
	}
}
