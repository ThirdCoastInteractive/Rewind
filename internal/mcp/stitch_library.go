package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

type stitchFolderIDArgs struct {
	FolderID string `json:"folder_id"`
}

type createStitchFolderArgs struct {
	Name     string `json:"name"`
	ParentID string `json:"parent_id,omitempty"`
}

type renameStitchFolderArgs struct {
	FolderID string `json:"folder_id"`
	Name     string `json:"name"`
}

type moveStitchProjectArgs struct {
	ProjectID string `json:"project_id"`
	FolderID  string `json:"folder_id,omitempty"`
}

type stitchProjectConfirmArgs struct {
	ProjectID         string `json:"project_id"`
	Confirm           bool   `json:"confirm"`
	DeleteOrphanClips bool   `json:"delete_orphan_clips,omitempty" jsonschema:"After deleting the project, also delete its owned clip rows that no remaining Stitch project references. Default false."`
}

type listStitchProjectsArgs struct {
	FolderID           string   `json:"folder_id,omitempty" jsonschema:"Omit for every folder. unfiled returns only projects with no folder. Any other value is a folder UUID."`
	Q                  string   `json:"q,omitempty" jsonschema:"Case-insensitive title substring."`
	VideoID            string   `json:"video_id,omitempty" jsonschema:"Only projects that use this source video."`
	Orientation        string   `json:"orientation,omitempty" jsonschema:"portrait when height is greater than width, landscape when width is greater than or equal to height. Omit for any."`
	Archived           any      `json:"archived,omitempty" jsonschema:"false (default) hides archived projects, true returns only archived projects, all returns both."`
	MinDurationSeconds *float64 `json:"min_duration_seconds,omitempty" jsonschema:"Inclusive minimum project duration in seconds."`
	MaxDurationSeconds *float64 `json:"max_duration_seconds,omitempty" jsonschema:"Inclusive maximum project duration in seconds."`
	Limit              int      `json:"limit,omitempty" jsonschema:"Page size. Omit or 0 keeps 50. Other values clamp to 1..500."`
	Cursor             string   `json:"cursor,omitempty" jsonschema:"Opaque keyset cursor from next_cursor. Encoding is base64 of updated_at in UTC RFC3339Nano, a pipe, and the project UUID. Order is updated_at descending, then id ascending. Empty starts at the newest match. Invalid cursors are an error."`
}

const (
	stitchProjectListDefault = 50
	stitchProjectListMax     = 500
)

func registerStitchLibraryTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_stitch_folders", Description: "List stitch folders owned by the authenticated user. Returns id, parent_id, name, folder_path, and project_count. folder_path joins ancestor names with ' / '. A missing parent does not fail the list."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		user, err := stitchLibraryUser(ctx)
		if err != nil {
			return nil, nil, err
		}
		rows, err := dbc.Queries(ctx).ListStitchFoldersForUser(ctx, user)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"folders": stitchFolderList(rows)})
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_stitch_projects", Description: "List stitch projects owned by the authenticated user. folder_id omitted lists every folder; unfiled lists only projects with no folder. q matches title text. video_id keeps projects that use that source. orientation is portrait when height>width and landscape when width>=height; omit it for any. archived defaults to false, true returns only archived projects, and all returns both. min_duration_seconds and max_duration_seconds are inclusive. limit defaults to 50 and clamps to 1..500. cursor is an opaque keyset on updated_at descending, then id ascending: base64 of the UTC RFC3339Nano timestamp, a pipe, and the project UUID from next_cursor. An empty cursor starts at the newest match. Invalid cursors are an error. next_cursor is empty when the page is finished. total is the full match count, not the page size. Rows include id, title, created_by, folder_id, folder_path, duration_seconds, revision, source_video_ids, and archived. Requires mcp:read."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *listStitchProjectsArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireStitchRead(ctx); err != nil {
			return nil, nil, err
		}
		user, err := stitchLibraryUser(ctx)
		if err != nil {
			return nil, nil, err
		}
		filter, err := parseListStitchProjectsArgs(a)
		if err != nil {
			return nil, nil, err
		}
		rows, err := dbc.Queries(ctx).ListOwnedStitchProjects(ctx, &db.ListOwnedStitchProjectsParams{
			UserID:       user,
			FolderMode:   filter.FolderMode,
			FolderID:     filter.FolderID,
			TitleLike:    filter.TitleLike,
			ArchivedMode: filter.ArchivedMode,
		})
		if err != nil {
			return nil, nil, err
		}
		folders, err := dbc.Queries(ctx).ListStitchFoldersForUser(ctx, user)
		if err != nil {
			return nil, nil, err
		}
		candidates := make([]stitchProjectCandidate, 0, len(rows))
		for _, row := range rows {
			if row == nil {
				continue
			}
			updated := time.Time{}
			if row.UpdatedAt.Valid {
				updated = row.UpdatedAt.Time
			}
			candidates = append(candidates, stitchProjectCandidate{
				CreatedByAgent: row.CreatedByAgent,
				ID:             row.ID, Title: row.Title, FolderID: row.FolderID, Revision: row.Revision,
				Width: row.Width, Height: row.Height, Segments: row.Segments, Archived: row.Archived,
				UpdatedAt: updated,
			})
		}
		projects, next, total, err := stitchProjectPage(candidates, stitchFolderPathIndex(stitchFolderRefs(folders)), filter)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(stitchProjectListResult(projects, next, total))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "create_stitch_folder", Description: "Create a stitch folder owned by the authenticated user. Name is 1-120 characters. parent_id must be an owned folder. Requires mcp:write."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *createStitchFolderArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := stitchLibraryWriter(ctx)
		if err != nil {
			return nil, nil, err
		}
		name, err := stitchFolderName(a.Name)
		if err != nil {
			return nil, nil, err
		}
		var parent pgtype.UUID
		if raw := strings.TrimSpace(a.ParentID); raw != "" {
			parent, err = parseUUID(raw)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid parent")
			}
			if _, err = requireOwnedFolder(ctx, dbc.Queries(ctx), user, parent); err != nil {
				return nil, nil, fmt.Errorf("invalid parent")
			}
		}
		folder, err := dbc.Queries(ctx).CreateStitchFolder(ctx, &db.CreateStitchFolderParams{CreatedBy: user, ParentID: parent, Name: name})
		if err != nil {
			return nil, nil, fmt.Errorf("could not create folder")
		}
		return jsonResult(stitchFolderJSON(folder.ID, folder.ParentID, folder.Name, 0))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "rename_stitch_folder", Description: "Rename a stitch folder owned by the authenticated user. Name is 1-120 characters. Requires mcp:write."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *renameStitchFolderArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := stitchLibraryWriter(ctx)
		if err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(a.FolderID)
		if err != nil {
			return nil, nil, err
		}
		name, err := stitchFolderName(a.Name)
		if err != nil {
			return nil, nil, err
		}
		folder, err := requireOwnedFolder(ctx, dbc.Queries(ctx), user, id)
		if err != nil {
			return nil, nil, err
		}
		if err = dbc.Queries(ctx).RenameStitchFolder(ctx, &db.RenameStitchFolderParams{Name: name, ID: id, CreatedBy: user}); err != nil {
			return nil, nil, fmt.Errorf("could not rename folder")
		}
		renamed := stitchFolderJSON(folder.ID, folder.ParentID, name, 0)
		delete(renamed, "project_count")
		return jsonResult(renamed)
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_stitch_folder", Description: "Delete a stitch folder owned by the authenticated user. Projects in it become unfiled and are not deleted. Requires mcp:write."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchFolderIDArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := stitchLibraryWriter(ctx)
		if err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(a.FolderID)
		if err != nil {
			return nil, nil, err
		}
		if _, err = requireOwnedFolder(ctx, dbc.Queries(ctx), user, id); err != nil {
			return nil, nil, err
		}
		if err = dbc.Queries(ctx).DeleteStitchFolder(ctx, &db.DeleteStitchFolderParams{ID: id, CreatedBy: user}); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"folder_id": uuidString(id), "deleted": true})
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "move_stitch_project", Description: "Move an owned stitch project into an owned folder. Omit folder_id or pass empty to unfile. Returns project_id, folder_id, folder_name, and folder_path. Requires mcp:write."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *moveStitchProjectArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := stitchLibraryWriter(ctx)
		if err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireOwnedStitchProject(ctx, dbc.Queries(ctx), user, id); err != nil {
			return nil, nil, err
		}
		var folder pgtype.UUID
		var dest *db.StitchFolder
		if raw := strings.TrimSpace(a.FolderID); raw != "" {
			folder, err = parseUUID(raw)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid folder")
			}
			if dest, err = requireOwnedFolder(ctx, dbc.Queries(ctx), user, folder); err != nil {
				return nil, nil, fmt.Errorf("invalid folder")
			}
		}
		if err = dbc.Queries(ctx).MoveStitchProject(ctx, &db.MoveStitchProjectParams{FolderID: folder, ID: id, CreatedBy: user}); err != nil {
			return nil, nil, err
		}
		stitch.NoteProjectChange(ctx, dbc, id, false)
		var folderID any
		name, path := "", ""
		if folder.Valid {
			folderID = uuidString(folder)
			name, path = stitchFolderLocation(ctx, dbc.Queries(ctx), dest)
		}
		return jsonResult(moveStitchProjectResult(uuidString(id), folderID, name, path))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "archive_stitch_project", Description: "Archive an owned stitch project. The project row and its media stay. Projects in review or approved require a person. Requires mcp:write."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchProjectIDArgs) (*mcpsdk.CallToolResult, any, error) {
		user, id, err := ownedStitchProjectID(ctx, dbc, a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		archived, err := dbc.Queries(ctx).ArchiveStitchProjectForAgent(ctx, &db.ArchiveStitchProjectForAgentParams{ID: id, CreatedBy: user})
		if err != nil {
			return nil, nil, err
		}
		if !archived {
			return nil, nil, fmt.Errorf("project cannot be archived; a person handles projects in review or approved")
		}
		return jsonResult(map[string]any{"project_id": uuidString(id), "archived": true})
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "unarchive_stitch_project", Description: "Return an owned archived stitch project to the library list. Requires mcp:write."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchProjectIDArgs) (*mcpsdk.CallToolResult, any, error) {
		user, id, err := ownedStitchProjectID(ctx, dbc, a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		if err = dbc.Queries(ctx).UnarchiveStitchProject(ctx, &db.UnarchiveStitchProjectParams{ID: id, CreatedBy: user}); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"project_id": uuidString(id), "archived": false})
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_stitch_project", Description: "Delete an owned Stitch project. Its clip rows stay by default; set delete_orphan_clips true to delete only its clips owned by you and not referenced by any remaining Stitch project. Video archive rows and media files are never deleted. Refuses unless confirm is true. Projects in review or approved require a person. Requires mcp:write."}, deleteStitchProjectMCP(dbc))
}

func stitchLibraryUser(ctx context.Context) (pgtype.UUID, error) {
	tok := tokenFrom(ctx)
	if tok == nil {
		return pgtype.UUID{}, fmt.Errorf("authentication required")
	}
	return tok.UserID, nil
}

func requireStitchRead(ctx context.Context) error {
	tok := tokenFrom(ctx)
	if tok == nil {
		return fmt.Errorf("mcp:read scope required")
	}
	for _, scope := range tok.Scopes {
		if scope == "mcp:read" {
			return nil
		}
	}
	return fmt.Errorf("mcp:read scope required")
}

func stitchLibraryWriter(ctx context.Context) (pgtype.UUID, error) {
	if err := requireWrite(ctx); err != nil {
		return pgtype.UUID{}, err
	}
	return stitchLibraryUser(ctx)
}

func stitchFolderName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 120 {
		return "", fmt.Errorf("folder name must be 1-120 characters")
	}
	return name, nil
}

func stitchFolderJSON(id, parent pgtype.UUID, name string, count int64) map[string]any {
	var parentID any
	if parent.Valid {
		parentID = uuidString(parent)
	}
	return map[string]any{"id": uuidString(id), "parent_id": parentID, "name": name, "project_count": count}
}

func FolderPath(names []string) string {
	return strings.Join(names, " / ")
}

type stitchFolderRef struct {
	ID       pgtype.UUID
	ParentID pgtype.UUID
	Name     string
}

func stitchFolderRefs(rows []*db.ListStitchFoldersForUserRow) []stitchFolderRef {
	refs := make([]stitchFolderRef, 0, len(rows))
	for _, row := range rows {
		if row == nil || !row.ID.Valid {
			continue
		}
		refs = append(refs, stitchFolderRef{ID: row.ID, ParentID: row.ParentID, Name: row.Name})
	}
	return refs
}

func stitchFolderPathIndex(folders []stitchFolderRef) map[[16]byte]string {
	index := make(map[[16]byte]stitchFolderRef, len(folders))
	for _, folder := range folders {
		if !folder.ID.Valid {
			continue
		}
		index[folder.ID.Bytes] = folder
	}
	var namesOf func(id [16]byte, seen map[[16]byte]struct{}) []string
	namesOf = func(id [16]byte, seen map[[16]byte]struct{}) []string {
		folder, ok := index[id]
		if !ok {
			return nil
		}
		if _, loop := seen[id]; loop {
			return nil
		}
		seen[id] = struct{}{}
		var prefix []string
		if folder.ParentID.Valid {
			if _, ok := index[folder.ParentID.Bytes]; ok {
				prefix = namesOf(folder.ParentID.Bytes, seen)
			}
		}
		out := make([]string, 0, len(prefix)+1)
		out = append(out, prefix...)
		out = append(out, folder.Name)
		return out
	}
	paths := make(map[[16]byte]string, len(index))
	for id := range index {
		paths[id] = FolderPath(namesOf(id, map[[16]byte]struct{}{}))
	}
	return paths
}

func stitchFolderList(rows []*db.ListStitchFoldersForUserRow) []map[string]any {
	paths := stitchFolderPathIndex(stitchFolderRefs(rows))
	folders := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if row == nil || !row.ID.Valid {
			continue
		}
		item := stitchFolderJSON(row.ID, row.ParentID, row.Name, row.ProjectCount)
		item["folder_path"] = paths[row.ID.Bytes]
		folders = append(folders, item)
	}
	return folders
}

type stitchProjectFilter struct {
	FolderMode   string
	FolderID     pgtype.UUID
	Title        string
	TitleLike    string
	VideoID      string
	Orientation  string
	ArchivedMode string
	MinDuration  *float64
	MaxDuration  *float64
	Limit        int
	Cursor       string
}

// NormalizeStitchProjectLimit clamps a page size. Zero is the default of 50.
// Any other value is clamped to 1..500.
func NormalizeStitchProjectLimit(limit int) int {
	return stitchProjectPageSize(limit)
}

func stitchProjectPageSize(limit int) int {
	if limit == 0 {
		return stitchProjectListDefault
	}
	if limit < 1 {
		return 1
	}
	if limit > stitchProjectListMax {
		return stitchProjectListMax
	}
	return limit
}

func parseListStitchProjectsArgs(a *listStitchProjectsArgs) (stitchProjectFilter, error) {
	filter := stitchProjectFilter{FolderMode: "all", ArchivedMode: "active", Limit: stitchProjectListDefault}
	if a == nil {
		return filter, nil
	}
	switch folder := strings.TrimSpace(a.FolderID); {
	case folder == "":
		filter.FolderMode = "all"
	case strings.EqualFold(folder, "unfiled"):
		filter.FolderMode = "unfiled"
	default:
		id, err := parseUUID(folder)
		if err != nil {
			return stitchProjectFilter{}, fmt.Errorf("invalid folder")
		}
		filter.FolderMode = "folder"
		filter.FolderID = id
	}
	filter.Title = strings.TrimSpace(a.Q)
	filter.TitleLike = stitchTitleLike(filter.Title)
	if video := strings.TrimSpace(a.VideoID); video != "" {
		id, err := parseUUID(video)
		if err != nil {
			return stitchProjectFilter{}, fmt.Errorf("invalid video")
		}
		filter.VideoID = uuidString(id)
	}
	switch orientation := strings.ToLower(strings.TrimSpace(a.Orientation)); orientation {
	case "":
	case "portrait", "landscape":
		filter.Orientation = orientation
	default:
		return stitchProjectFilter{}, fmt.Errorf("invalid orientation")
	}
	mode, err := parseStitchArchived(a.Archived)
	if err != nil {
		return stitchProjectFilter{}, err
	}
	filter.ArchivedMode = mode
	if err := validStitchDuration(a.MinDurationSeconds); err != nil {
		return stitchProjectFilter{}, err
	}
	if err := validStitchDuration(a.MaxDurationSeconds); err != nil {
		return stitchProjectFilter{}, err
	}
	if a.MinDurationSeconds != nil && a.MaxDurationSeconds != nil && *a.MinDurationSeconds > *a.MaxDurationSeconds {
		return stitchProjectFilter{}, fmt.Errorf("invalid duration")
	}
	filter.MinDuration = a.MinDurationSeconds
	filter.MaxDuration = a.MaxDurationSeconds
	if _, _, _, err := decodeStitchProjectCursor(a.Cursor); err != nil {
		return stitchProjectFilter{}, err
	}
	filter.Cursor = strings.TrimSpace(a.Cursor)
	filter.Limit = stitchProjectPageSize(a.Limit)
	return filter, nil
}

func parseStitchArchived(value any) (string, error) {
	switch v := value.(type) {
	case nil:
		return "active", nil
	case bool:
		if v {
			return "archived", nil
		}
		return "active", nil
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "", "false", "0":
			return "active", nil
		case "true", "1":
			return "archived", nil
		case "all":
			return "all", nil
		default:
			return "", fmt.Errorf("invalid archived")
		}
	case float64:
		if v == 0 {
			return "active", nil
		}
		if v == 1 {
			return "archived", nil
		}
		return "", fmt.Errorf("invalid archived")
	default:
		return "", fmt.Errorf("invalid archived")
	}
}

func validStitchDuration(v *float64) error {
	if v == nil {
		return nil
	}
	if math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 {
		return fmt.Errorf("invalid duration")
	}
	return nil
}

func stitchTitleLike(q string) string {
	if q == "" {
		return ""
	}
	var b strings.Builder
	b.WriteByte('%')
	for _, r := range q {
		if r == '%' || r == '_' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('%')
	return b.String()
}

type stitchProjectCandidate struct {
	CreatedByAgent string
	ID             pgtype.UUID
	Title          string
	FolderID       pgtype.UUID
	Revision       int64
	Width          *string
	Height         *string
	Segments       []byte
	Archived       bool
	UpdatedAt      time.Time
}

// StitchProjectOrder is one row in the library keyset.
// Order matches ListOwnedStitchProjects: updated_at DESC, id ASC.
type StitchProjectOrder struct {
	UpdatedAt time.Time
	ID        pgtype.UUID
}

// stitch project cursors are opaque keyset positions.
// Encoding is base64.StdEncoding of updated_at.UTC() in RFC3339Nano,
// a '|', and the project UUID. An empty cursor is the first page.
// next_cursor is empty when no matches remain.
func encodeStitchProjectCursor(at time.Time, id pgtype.UUID) string {
	payload := at.UTC().Format(time.RFC3339Nano) + "|" + uuidString(id)
	return base64.StdEncoding.EncodeToString([]byte(payload))
}

func decodeStitchProjectCursor(raw string) (time.Time, pgtype.UUID, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, pgtype.UUID{}, false, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return time.Time{}, pgtype.UUID{}, false, fmt.Errorf("invalid cursor")
	}
	text, idRaw, ok := strings.Cut(string(decoded), "|")
	if !ok || strings.TrimSpace(idRaw) == "" {
		return time.Time{}, pgtype.UUID{}, false, fmt.Errorf("invalid cursor")
	}
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}, pgtype.UUID{}, false, fmt.Errorf("invalid cursor")
	}
	id, err := parseUUID(idRaw)
	if err != nil {
		return time.Time{}, pgtype.UUID{}, false, fmt.Errorf("invalid cursor")
	}
	return at, id, true, nil
}

func stitchOrderBefore(a, b StitchProjectOrder, aIndex, bIndex int) bool {
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		return a.UpdatedAt.After(b.UpdatedAt)
	}
	cmp := bytes.Compare(a.ID.Bytes[:], b.ID.Bytes[:])
	if cmp != 0 {
		return cmp < 0
	}
	return aIndex < bIndex
}

// stitchOrderAfter is the keyset predicate for ORDER BY updated_at DESC, id ASC.
// The cursor row itself is not after the cursor.
func stitchOrderAfter(row StitchProjectOrder, at time.Time, id pgtype.UUID) bool {
	if row.UpdatedAt.Equal(at) {
		return bytes.Compare(row.ID.Bytes[:], id.Bytes[:]) > 0
	}
	return row.UpdatedAt.Before(at)
}

// PageStitchProjects sorts by updated_at DESC, id ASC, keeps the first row for
// each id, and returns original indexes for one page. total is the deduped
// match count. next is empty when the page is finished.
func PageStitchProjects(rows []StitchProjectOrder, limit int, cursor string) ([]int, string, int, error) {
	at, id, hasCursor, err := decodeStitchProjectCursor(cursor)
	if err != nil {
		return nil, "", 0, err
	}
	limit = stitchProjectPageSize(limit)
	type keyed struct {
		StitchProjectOrder
		Index int
	}
	items := make([]keyed, 0, len(rows))
	for i, row := range rows {
		if !row.ID.Valid {
			continue
		}
		items = append(items, keyed{StitchProjectOrder: row, Index: i})
	}
	sort.SliceStable(items, func(i, j int) bool {
		return stitchOrderBefore(items[i].StitchProjectOrder, items[j].StitchProjectOrder, items[i].Index, items[j].Index)
	})
	deduped := make([]keyed, 0, len(items))
	seen := make(map[[16]byte]struct{}, len(items))
	for _, item := range items {
		if _, ok := seen[item.ID.Bytes]; ok {
			continue
		}
		seen[item.ID.Bytes] = struct{}{}
		deduped = append(deduped, item)
	}
	indexes := make([]int, 0, limit)
	more := false
	for _, item := range deduped {
		if hasCursor && !stitchOrderAfter(item.StitchProjectOrder, at, id) {
			continue
		}
		if len(indexes) == limit {
			more = true
			break
		}
		indexes = append(indexes, item.Index)
	}
	next := ""
	if more && len(indexes) > 0 {
		last := rows[indexes[len(indexes)-1]]
		next = encodeStitchProjectCursor(last.UpdatedAt, last.ID)
	}
	return indexes, next, len(deduped), nil
}

func stitchProjectResults(rows []stitchProjectCandidate, paths map[[16]byte]string, filter stitchProjectFilter) []map[string]any {
	page, _, _, _ := stitchProjectPage(rows, paths, filter)
	return page
}

func stitchProjectListResult(projects []map[string]any, next string, total int) map[string]any {
	return map[string]any{
		"projects":    projects,
		"next_cursor": next,
		"total":       total,
	}
}

func stitchProjectPage(rows []stitchProjectCandidate, paths map[[16]byte]string, filter stitchProjectFilter) ([]map[string]any, string, int, error) {
	type prepared struct {
		row     stitchProjectCandidate
		seconds float64
		videos  []string
	}
	matched := make([]prepared, 0, len(rows))
	for _, row := range rows {
		if !row.ID.Valid {
			continue
		}
		seconds, videos := stitchSegmentMetrics(row.Segments)
		if videos == nil {
			videos = []string{}
		}
		if filter.VideoID != "" && !stitchVideoUsed(videos, filter.VideoID) {
			continue
		}
		if filter.Orientation != "" && stitchOrientation(row.Width, row.Height) != filter.Orientation {
			continue
		}
		if !stitchDurationAllows(seconds, filter.MinDuration, filter.MaxDuration) {
			continue
		}
		matched = append(matched, prepared{row: row, seconds: seconds, videos: videos})
	}
	order := make([]StitchProjectOrder, len(matched))
	for i, item := range matched {
		order[i] = StitchProjectOrder{UpdatedAt: item.row.UpdatedAt, ID: item.row.ID}
	}
	indexes, next, total, err := PageStitchProjects(order, filter.Limit, filter.Cursor)
	if err != nil {
		return nil, "", 0, err
	}
	out := make([]map[string]any, 0, len(indexes))
	for _, index := range indexes {
		item := matched[index]
		row := item.row
		var folderID any
		folderPath := ""
		if row.FolderID.Valid {
			folderID = uuidString(row.FolderID)
			if paths != nil {
				folderPath = paths[row.FolderID.Bytes]
			}
		}
		out = append(out, map[string]any{
			"id":               uuidString(row.ID),
			"title":            row.Title,
			"folder_id":        folderID,
			"folder_path":      folderPath,
			"duration_seconds": item.seconds,
			"revision":         row.Revision,
			"created_by":       row.CreatedByAgent,
			"source_video_ids": item.videos,
			"archived":         row.Archived,
		})
	}
	return out, next, total, nil
}

func stitchVideoUsed(videos []string, want string) bool {
	want = stitchVideoKey(want)
	for _, video := range videos {
		if stitchVideoKey(video) == want {
			return true
		}
	}
	return false
}

func stitchVideoKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	id, err := parseUUID(raw)
	if err != nil {
		return strings.ToLower(raw)
	}
	return uuidString(id)
}

func stitchOrientation(width, height *string) string {
	if width == nil || height == nil {
		return ""
	}
	w, errW := strconv.ParseFloat(strings.TrimSpace(*width), 64)
	h, errH := strconv.ParseFloat(strings.TrimSpace(*height), 64)
	if errW != nil || errH != nil || w <= 0 || h <= 0 || math.IsNaN(w) || math.IsNaN(h) || math.IsInf(w, 0) || math.IsInf(h, 0) {
		return ""
	}
	if h > w {
		return "portrait"
	}
	return "landscape"
}

func stitchDurationAllows(seconds float64, min, max *float64) bool {
	const eps = 1e-6
	if min != nil && seconds+eps < *min {
		return false
	}
	if max != nil && seconds-eps > *max {
		return false
	}
	return true
}

func stitchSegmentMetrics(raw []byte) (float64, []string) {
	if len(raw) == 0 {
		return 0, []string{}
	}
	var segs []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &segs); err != nil {
		return 0, []string{}
	}
	videos := make([]string, 0)
	seen := map[string]struct{}{}
	for _, seg := range segs {
		key := stitchVideoKey(rawJSONString(seg["video_id"]))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		videos = append(videos, key)
	}
	if stitchDocumentSegments(segs) {
		return stitchSegmentTimelineSeconds(segs), videos
	}
	return legacyDurationSeconds(segs), videos
}

func stitchDocumentSegments(segs []map[string]json.RawMessage) bool {
	for _, seg := range segs {
		if _, ok := seg["duration_us"]; ok {
			return true
		}
		if _, ok := seg["start_us"]; ok {
			return true
		}
	}
	return false
}

func stitchSegmentTimelineSeconds(segs []map[string]json.RawMessage) float64 {
	var maxEnd float64
	for _, seg := range segs {
		start, _ := rawJSONNumber(seg["start_us"])
		dur, _ := rawJSONNumber(seg["duration_us"])
		if start < 0 {
			start = 0
		}
		if dur < 0 {
			dur = 0
		}
		if end := start + dur; end > maxEnd {
			maxEnd = end
		}
	}
	return maxEnd / 1e6
}

func legacyDurationSeconds(segs []map[string]json.RawMessage) float64 {
	var cursor, prev float64
	for i, seg := range segs {
		dur := legacySegmentSeconds(seg)
		var overlap float64
		if i > 0 {
			if traw := seg["transition"]; len(traw) > 0 && string(traw) != "null" {
				var transition map[string]json.RawMessage
				if json.Unmarshal(traw, &transition) == nil {
					overlap, _ = rawJSONNumber(transition["duration"])
				}
			}
		}
		if overlap < 0 {
			overlap = 0
		}
		if overlap > prev {
			overlap = prev
		}
		cursor -= overlap
		if cursor < 0 {
			cursor = 0
		}
		cursor += dur
		prev = dur
	}
	if cursor < 0 {
		return 0
	}
	return cursor
}

func legacySegmentSeconds(seg map[string]json.RawMessage) float64 {
	start, startOK := rawJSONNumber(seg["start_ts"])
	end, endOK := rawJSONNumber(seg["end_ts"])
	if startOK && endOK && end >= start {
		return end - start
	}
	dur, ok := rawJSONNumber(seg["duration"])
	if !ok || dur < 0 {
		return 0
	}
	return dur
}

func rawJSONString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return strings.Trim(string(raw), `"`)
}

func rawJSONNumber(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var n float64
	if json.Unmarshal(raw, &n) == nil {
		return n, true
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return n, err == nil
}

func moveStitchProjectResult(projectID string, folderID any, folderName, folderPath string) map[string]any {
	return map[string]any{
		"project_id":  projectID,
		"folder_id":   folderID,
		"folder_name": folderName,
		"folder_path": folderPath,
	}
}

type stitchFolderGetter interface {
	GetStitchFolder(ctx context.Context, id pgtype.UUID) (*db.StitchFolder, error)
}

// stitchFolderLocation walks parents to the root. A missing parent or a cycle
// stops the walk; the move has already succeeded.
func stitchFolderLocation(ctx context.Context, q stitchFolderGetter, dest *db.StitchFolder) (string, string) {
	if dest == nil {
		return "", ""
	}
	names := make([]string, 0, 4)
	seen := make(map[[16]byte]struct{})
	cur := dest
	for cur != nil && len(names) < 32 {
		if cur.ID.Valid {
			if _, ok := seen[cur.ID.Bytes]; ok {
				break
			}
			seen[cur.ID.Bytes] = struct{}{}
		}
		names = append(names, cur.Name)
		if !cur.ParentID.Valid || q == nil {
			break
		}
		next, err := q.GetStitchFolder(ctx, cur.ParentID)
		if err != nil || next == nil {
			break
		}
		cur = next
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	return dest.Name, FolderPath(names)
}

func requireOwnedFolder(ctx context.Context, q *db.Queries, user, id pgtype.UUID) (*db.StitchFolder, error) {
	folder, err := q.GetStitchFolder(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("folder not found")
		}
		return nil, err
	}
	if folder == nil || folder.CreatedBy != user {
		return nil, fmt.Errorf("folder not found")
	}
	return folder, nil
}

func requireOwnedStitchProject(ctx context.Context, q *db.Queries, user, id pgtype.UUID) error {
	row, err := q.GetStitchProject(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return stitch.ErrNotFound
		}
		return err
	}
	if row == nil || row.CreatedBy != user {
		return stitch.ErrNotFound
	}
	return nil
}

func ownedStitchProjectID(ctx context.Context, dbc *db.DatabaseConnection, projectID string) (pgtype.UUID, pgtype.UUID, error) {
	user, err := stitchLibraryWriter(ctx)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, err
	}
	id, err := parseUUID(projectID)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, err
	}
	if err = requireOwnedStitchProject(ctx, dbc.Queries(ctx), user, id); err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, err
	}
	return user, id, nil
}
