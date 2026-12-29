package content

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
	"thirdcoast.systems/rewind/internal/discarditem"
	"thirdcoast.systems/rewind/internal/mcp"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

const stitchLibraryPageSize = 24

func stitchLibraryPage(raw string) int {
	page, err := strconv.Atoi(raw)
	if err != nil || page < 1 {
		return 1
	}
	if page > 1000000 {
		return 1000000
	}
	return page
}

func stitchLibraryListLimit(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return stitchLibraryPageSize
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return stitchLibraryPageSize
	}
	return mcp.NormalizeStitchProjectLimit(n)
}

func stitchLibraryMatchingProjects(ctx context.Context, dbc *db.DatabaseConnection, view *templates.StitchLibraryView, includeGrants bool, cursor string, limit int) ([]*db.ListStitchProjectsRow, error) {
	args := stitchLibraryListParams(view, 1)
	cursorAt, cursorID, err := decodeStitchLibraryCursor(cursor)
	if err != nil {
		return nil, err
	}
	fetchLimit := limit + 1
	owned, err := queryStitchLibraryRows(ctx, dbc, stitchLibraryOwnedSQL, args.UserID, args.FolderMode, args.FolderID, args.Query, args.IncludeArchived, cursorAt, cursorID, fetchLimit)
	if err != nil {
		return nil, err
	}
	if !includeGrants {
		return owned, nil
	}
	shared, err := queryStitchLibraryRows(ctx, dbc, stitchLibrarySharedSQL, args.UserID, args.FolderMode, args.FolderID, args.Query, args.IncludeArchived, cursorAt, cursorID, fetchLimit)
	if err != nil {
		return nil, err
	}
	merged, _ := mergeStitchLibraryPage(owned, shared, 0, len(owned)+len(shared))
	return merged, nil
}

const stitchLibraryOwnedSQL = `
SELECT p.id, p.title, p.format, p.quality,
       (CASE WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments' ELSE p.segments END)::jsonb AS segments,
       p.created_at, p.updated_at, p.created_by, p.folder_id, u.user_name AS created_by_name,
       COALESCE(f.name, '') AS folder_name, p.description, p.tags
FROM stitch_projects p
JOIN users u ON u.id = p.created_by
LEFT JOIN stitch_folders f ON f.id = p.folder_id
WHERE ($1::uuid IS NULL OR p.created_by = $1)
  AND ($2::text = 'all' OR ($2 = 'unfiled' AND p.folder_id IS NULL) OR ($2 = 'folder' AND p.folder_id = $3))
  AND ($4::text IS NULL OR $4 = '' OR p.title ILIKE '%' || $4 || '%' OR p.description ILIKE '%' || $4 || '%')
  AND ($5::bool OR p.archived_at IS NULL)
  AND ($6::timestamptz IS NULL OR p.updated_at < $6 OR (p.updated_at = $6 AND p.id > $7))
ORDER BY p.updated_at DESC, p.id
LIMIT $8`

const stitchLibrarySharedSQL = `
SELECT p.id, p.title, p.format, p.quality,
       (CASE WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments' ELSE p.segments END)::jsonb AS segments,
       p.created_at, p.updated_at, p.created_by, pl.folder_id, u.user_name AS created_by_name,
       COALESCE(f.name, '')::text AS folder_name, p.description, p.tags
FROM stitch_project_grants g
JOIN stitch_projects p ON p.id = g.project_id
JOIN users u ON u.id = p.created_by
LEFT JOIN stitch_project_placements pl ON pl.user_id = g.user_id AND pl.project_id = g.project_id
LEFT JOIN stitch_folders f ON f.id = pl.folder_id AND f.created_by = g.user_id
WHERE g.user_id = $1 AND g.role = 'editor' AND p.created_by <> $1
  AND ($2::text = 'all' OR ($2 = 'unfiled' AND (pl.user_id IS NULL OR pl.folder_id IS NULL)) OR ($2 = 'folder' AND pl.folder_id = $3 AND f.created_by = $1))
  AND ($4::text IS NULL OR $4 = '' OR p.title ILIKE '%' || $4 || '%' OR p.description ILIKE '%' || $4 || '%')
  AND ($5::bool OR p.archived_at IS NULL)
  AND ($6::timestamptz IS NULL OR p.updated_at < $6 OR (p.updated_at = $6 AND p.id > $7))
ORDER BY p.updated_at DESC, p.id
LIMIT $8`

func decodeStitchLibraryCursor(raw string) (pgtype.Timestamptz, pgtype.UUID, error) {
	var at pgtype.Timestamptz
	var id pgtype.UUID
	if strings.TrimSpace(raw) == "" {
		return at, id, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return at, id, echo.NewHTTPError(400, "invalid cursor")
	}
	stamp, rawID, ok := strings.Cut(string(decoded), "|")
	if !ok || strings.TrimSpace(rawID) == "" {
		return at, id, echo.NewHTTPError(400, "invalid cursor")
	}
	parsed, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil || id.Scan(rawID) != nil || !id.Valid {
		return at, pgtype.UUID{}, echo.NewHTTPError(400, "invalid cursor")
	}
	at = pgtype.Timestamptz{Time: parsed, Valid: true}
	return at, id, nil
}

func queryStitchLibraryRows(ctx context.Context, dbc *db.DatabaseConnection, query string, userID pgtype.UUID, folderMode string, folderID pgtype.UUID, search *string, includeArchived bool, cursorAt pgtype.Timestamptz, cursorID pgtype.UUID, limit int) ([]*db.ListStitchProjectsRow, error) {
	rows, err := dbc.Query(ctx, query, userID, folderMode, folderID, search, includeArchived, cursorAt, cursorID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*db.ListStitchProjectsRow
	for rows.Next() {
		var row db.ListStitchProjectsRow
		if err := rows.Scan(&row.ID, &row.Title, &row.Format, &row.Quality, &row.Segments, &row.CreatedAt, &row.UpdatedAt, &row.CreatedBy, &row.FolderID, &row.CreatedByName, &row.FolderName, &row.Description, &row.Tags); err != nil {
			return nil, err
		}
		out = append(out, &row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func countStitchLibraryProjects(ctx context.Context, dbc *db.DatabaseConnection, view *templates.StitchLibraryView, includeGrants bool) (int, error) {
	args := stitchLibraryListParams(view, 1)
	var owned int64
	queryText := ""
	if args.Query != nil {
		queryText = *args.Query
	}
	if err := func() error {
		v, err := sqlcQueries(dbc.Pool).StitchLibraryOwnedCountArgs(ctx, args.UserID, args.FolderMode, args.FolderID, queryText, args.IncludeArchived)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&owned, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return 0, err
	}
	if !includeGrants {
		return int(owned), nil
	}
	var shared int64
	if err := func() error {
		v, err := sqlcQueries(dbc.Pool).StitchLibrarySharedCountArgs(ctx, args.UserID, args.FolderMode, args.FolderID, queryText, args.IncludeArchived)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&shared, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return 0, err
	}
	return int(owned + shared), nil
}

func normalizeStitchLibrary(c echo.Context) error {
	// Results requests must not follow an HTTP redirect into a full HTML page.
	// The unfiltered library is always a valid normalization target.
	return datastar.NewSSE(c.Response().Writer, c.Request()).ExecuteScript("window.RewindStitchLibrary?.load('/stitch', 'replace')")
}

// HandleStitchLibrary renders the stitch project library page.
func HandleStitchLibrary(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userUUID, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		if common.DenyUnscopedLibrary(c) {
			return c.String(403, "Workspace required")
		}
		page := stitchLibraryPage(c.QueryParam("page"))
		if c.QueryParam("results") != "1" {
			shellView := templates.StitchLibraryView{
				ViewerID: userUUID, ViewerName: username, FilterUser: userUUID,
				FilterUserName: username, FolderMode: "all", Query: strings.TrimSpace(c.QueryParam("q")),
				Page: page, CanManage: true, IncludeArchived: stitchLibraryIncludeArchived(c),
			}
			switch strings.TrimSpace(c.QueryParam("user")) {
			case "all":
				shellView.AllUsers = true
				shellView.FilterUser = pgtype.UUID{}
				shellView.FilterUserName = "Everyone"
				shellView.CanManage = false
			case "", "me":
			default:
				if owner, parseErr := common.ParseUUID(c.QueryParam("user")); parseErr == nil && owner.Valid {
					shellView.FilterUser = owner
					shellView.CanManage = owner == userUUID
					shellView.FilterUserName = "User"
				}
			}
			params := c.QueryParams()
			params.Set("results", "1")
			return templates.StitchLibraryShell("/stitch?"+params.Encode(), username, shellView).Render(ctx, c.Response())
		}
		view := templates.StitchLibraryView{
			ViewerID:        userUUID,
			ViewerName:      username,
			FolderMode:      "all",
			Query:           strings.TrimSpace(c.QueryParam("q")),
			CanManage:       true,
			Page:            page,
			IncludeArchived: stitchLibraryIncludeArchived(c),
		}

		userParam := strings.TrimSpace(c.QueryParam("user"))
		if !builtin.OSSGuards() && userParam != "" && userParam != "me" {
			return normalizeStitchLibrary(c)
		}
		if builtin.OSSGuards() {
			remembered := common.RememberedLibraryScope(ctx, common.PrefStitchScope)
			mineEmpty := false
			if _, named := stitchScopeChoice(userParam); !named && remembered == "" {
				mineEmpty = stitchProjectsEmpty(ctx, dbc, userUUID)
			}
			next, persist := resolveStitchListUser(userParam, remembered, mineEmpty)
			userParam = next
			if persist != "" {
				persistLibraryScope(c, dbc, userUUID, common.PrefStitchScope, persist)
			}
		}
		switch userParam {
		case "", "me":
			view.FilterUser = userUUID
			view.FilterUserName = username
		case "all":
			view.AllUsers = true
			view.FilterUserName = "Everyone"
			view.CanManage = false
		default:
			owner, err := common.ParseUUID(userParam)
			if err != nil {
				return normalizeStitchLibrary(c)
			}
			view.FilterUser = owner
			view.CanManage = owner == userUUID
			if u, lookupErr := q.SelectUserByID(ctx, owner); lookupErr == nil && u != nil {
				view.FilterUserName = u.UserName
			} else {
				view.FilterUserName = "User"
			}
		}

		folderParam := strings.TrimSpace(c.QueryParam("folder"))
		if view.Query != "" {
			view.FolderMode = "all"
		} else if folderParam == "unfiled" {
			view.FolderMode = "unfiled"
		} else if folderParam != "" {
			folderID, err := common.ParseUUID(folderParam)
			if err != nil {
				return normalizeStitchLibrary(c)
			}
			folder, err := q.GetStitchFolder(ctx, folderID)
			if err != nil {
				return normalizeStitchLibrary(c)
			}
			if !view.AllUsers && folder.CreatedBy != view.FilterUser {
				return normalizeStitchLibrary(c)
			}
			view.Folder = folder
			view.FolderMode = "folder"
			view.FilterUser = folder.CreatedBy
			view.AllUsers = false
			if u, lookupErr := q.SelectUserByID(ctx, folder.CreatedBy); lookupErr == nil && u != nil {
				view.FilterUserName = u.UserName
			}
			view.CanManage = folder.CreatedBy == userUUID
		}

		owners, err := q.ListStitchProjectOwners(ctx)
		if err != nil {
			return c.String(500, "failed to load projects")
		}
		view.Owners = owners

		// The owner filter changes which projects are listed. It does not hide
		// the folder sidebar. Everyone still shows every owner's folders.
		folders, err := q.ListStitchLibraryFolders(ctx, &db.ListStitchLibraryFoldersParams{
			OwnerIds: stitchLibraryFolderUsers(view.AllUsers, userUUID, view.FilterUser, owners),
			ViewerID: userUUID, IncludeArchived: view.IncludeArchived,
		})
		if err != nil {
			return c.String(500, "failed to load folders")
		}
		for _, row := range folders {
			folder := db.ListStitchFoldersForUserRow(*row)
			view.Folders = append(view.Folders, &folder)
		}

		limit := stitchLibraryListLimit(c.QueryParam("limit"))
		cursor := strings.TrimSpace(c.QueryParam("cursor"))
		if _, _, _, err := mcp.PageStitchProjects(nil, limit, cursor); err != nil {
			return c.String(400, "invalid cursor")
		}
		includeGrants := !view.AllUsers && view.FilterUser.Valid && view.FilterUser == userUUID
		total, err := countStitchLibraryProjects(ctx, dbc, &view, includeGrants)
		if err != nil {
			return c.String(500, "failed to count projects")
		}
		matched, err := stitchLibraryMatchingProjects(ctx, dbc, &view, includeGrants, cursor, limit)
		if err != nil {
			return c.String(500, "failed to load projects")
		}
		order := make([]mcp.StitchProjectOrder, len(matched))
		for i, row := range matched {
			if row == nil || !row.ID.Valid {
				continue
			}
			at := time.Time{}
			if row.UpdatedAt.Valid {
				at = row.UpdatedAt.Time
			}
			order[i] = mcp.StitchProjectOrder{UpdatedAt: at, ID: row.ID}
		}
		indexes, nextCursor, _, err := mcp.PageStitchProjects(order, limit, cursor)
		if err != nil {
			return c.String(400, "invalid cursor")
		}
		projects := make([]*db.ListStitchProjectsRow, 0, len(indexes))
		for _, index := range indexes {
			projects = append(projects, matched[index])
		}
		view.Limit = limit
		view.Cursor = cursor
		view.NextCursor = nextCursor
		view.Total = total
		view.HasNext = nextCursor != ""
		// Source checks also hide foreign-tenant and unavailable projects before
		// their titles, counts or preview/export links are rendered.
		view.Projects = stitch_api.FilterLibraryProjects(c, dbc, userUUID, projects)
		view.Total = total
		if !builtin.OSSGuards() {
			view.Owners = nil
			view.Folders = nil
		}
		if ids := stitchProjectIDs(view.Projects); len(ids) > 0 {
			archived, err := q.StitchArchivedProjectIDs(ctx, ids)
			if err != nil {
				return c.String(500, "failed to load projects")
			}
			view.Archived = archived
		}

		view.Exports = map[string]*db.LatestStitchJobPerProjectRow{}
		if len(view.Projects) > 0 {
			ids := make([]pgtype.UUID, len(view.Projects))
			for i, p := range view.Projects {
				ids[i] = p.ID
			}
			latestJobs, err := q.LatestStitchJobPerProject(ctx, ids)
			if err == nil {
				for _, j := range latestJobs {
					if j.ProjectID.Valid {
						markMissingStitchExport(j)
						view.Exports[j.ProjectID.String()] = j
					}
				}
			}
		}

		view.PageQuery = stitchLibraryPageQuery(c, view.IncludeArchived)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := sse.PatchElementTempl(templates.StitchLibraryResults(view), datastar.WithSelectorID("stitch-library-results")); err != nil {
			return err
		}
		if err := sse.PatchSignals([]byte(`{"stitchLibraryLoading":false,"stitchLibraryFailed":false,"stitchLibraryPage":` + strconv.Itoa(page) + `}`)); err != nil {
			return err
		}
		applied := c.Request().URL.Query()
		applied.Del("results")
		applied.Del("datastar")
		href := "/stitch"
		if len(applied) > 0 {
			href += "?" + applied.Encode()
		}
		encoded, _ := json.Marshal(href)
		return sse.ExecuteScript("window.RewindStitchLibrary?.applied(" + string(encoded) + ")")
	}
}

func markMissingStitchExport(job *db.LatestStitchJobPerProjectRow) {
	if job == nil || job.Status != db.ExportStatusReady {
		return
	}
	if strings.TrimSpace(job.FilePath) == "" {
		job.Status = db.ExportStatus("missing")
		return
	}
	info, err := os.Stat(job.FilePath)
	if err != nil || !info.Mode().IsRegular() {
		job.Status = db.ExportStatus("missing")
	}
}

func stitchReadCause(err error) error {
	var httpErr *echo.HTTPError
	if errors.As(err, &httpErr) {
		if msg, ok := httpErr.Message.(string); ok && strings.TrimSpace(msg) != "" {
			return errors.New(msg)
		}
		return errors.New("the stitch project could not be loaded")
	}
	return err
}

func stitchOpenStatus(state stitch.OpenState, err error) int {
	switch state {
	case stitch.OpenMissing, stitch.OpenNoAccess:
		return http.StatusNotFound
	default:
		var httpErr *echo.HTTPError
		if errors.As(err, &httpErr) && httpErr.Code >= 400 {
			return httpErr.Code
		}
		return http.StatusInternalServerError
	}
}

func stitchOpenResponse(c echo.Context, rowExists bool, err error) error {
	if !rowExists && (err == nil || errors.Is(err, pgx.ErrNoRows)) {
		_, msg := stitch.ClassifyOpen(false, nil)
		return c.String(http.StatusNotFound, msg)
	}
	state, msg := stitch.ClassifyOpen(true, stitchReadCause(err))
	return c.String(stitchOpenStatus(state, err), msg)
}

// HandleStitchEditor renders the stitch editor loaded with a specific project.
func HandleStitchEditor(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userUUID, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		projectUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/stitch")
		}
		ctx := c.Request().Context()
		project, err := dbc.Queries(ctx).GetStitchProject(ctx, projectUUID)
		if err != nil || project == nil {
			return stitchOpenResponse(c, false, err)
		}
		admin := sm.GetAccessLevel(c.Request()) == auth.AccessAdmin
		granted := false
		if project.CreatedBy != userUUID && !admin {
			var grantErr error
			granted, grantErr = dbc.Queries(ctx).HasStitchEditorGrant(ctx, &db.HasStitchEditorGrantParams{
				ProjectID: projectUUID,
				UserID:    userUUID,
			})
			if grantErr != nil {
				granted = false
			}
		}
		readOnly := stitch.EditorReadOnly(userUUID, project.CreatedBy, granted, admin)
		review, reviewErr := dbc.Queries(ctx).GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{ID: projectUUID, UserID: userUUID})
		if reviewErr != nil || review.ReviewStatus == stitch.ReviewReady {
			readOnly = true
		}
		snapshot, err := stitch_api.ReadProject(c, dbc, userUUID, projectUUID)
		if err != nil {
			return stitchOpenResponse(c, true, err)
		}
		if !readOnly && !snapshot.Enabled {
			if _, err := stitch.NewStore(dbc).Enable(ctx, userUUID, projectUUID); err != nil {
				return c.String(500, "failed to open editor")
			}
		}
		presets := make([]templates.StitchCaptionPresetOption, 0)
		if rows, queryErr := dbc.Query(ctx, `SELECT id::text,name,coalesce(show_creator_id::text,'') FROM caption_presets WHERE created_by=$1 ORDER BY show_creator_id NULLS FIRST,lower(name)`, userUUID); queryErr == nil {
			for rows.Next() {
				var preset templates.StitchCaptionPresetOption
				if rows.Scan(&preset.ID, &preset.Name, &preset.ShowCreatorID) == nil {
					presets = append(presets, preset)
				}
			}
			rows.Close()
		}
		fonts := make([]string, 0)
		for _, face := range typefaces.Installed() {
			fonts = append(fonts, face.Family)
		}
		initialStyle := stitch.CaptionStyle{}
		initialCaptionID := ""
		if len(snapshot.Document.Captions) > 0 {
			initialStyle = snapshot.Document.Captions[0].Style
			initialCaptionID = snapshot.Document.Captions[0].ID
		}
		// The workspace event stream builds and patches the live timeline.
		// Render the editor shell while source and transcript resolution runs.
		timeline := stitch.Timeline{}
		previewMessage := templates.StitchWorkspacePreviewPending
		runtimeCensor := censor.FromRuntime(ctx)
		censorOptions, censorErr := stitch.ResolveProjectCensorSettings(snapshot.Document.Settings.Censor, nil, &runtimeCensor)
		censorConfig := "{}"
		if censorErr == nil {
			if encoded, encodeErr := json.Marshal(censorOptions); encodeErr == nil {
				censorConfig = string(encoded)
			}
		}
		history, _ := stitch.NewStore(dbc).History(ctx, userUUID, projectUUID, 0, 100)
		projectMeta, metaErr := loadStitchProjectMeta(c, dbc, userUUID, projectUUID)
		if metaErr != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not load project metadata")
		}
		uploadRows, uploadErr := dbc.Queries(ctx).ListYouTubeUploadsByProject(ctx, projectUUID)
		if uploadErr != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not load project YouTube uploads")
		}
		uploads := make([]templates.YouTubeUploadView, 0, len(uploadRows))
		for _, row := range uploadRows {
			uploads = append(uploads, youtubeUploadView(row))
		}
		sources, _ := discarditem.SourceIDs(ctx, dbc, snapshot.Document)
		ownerScope, _ := stitch.NewStore(dbc).ResolveOwner(ctx, userUUID, projectUUID)
		if records, listErr := discard.New(dbc.Pool).ListMany(ctx, ownerScope.String(), sources); listErr == nil {
			ctx = templates.WithDiscardRecords(ctx, records)
		}
		if !readOnly && reviewErr == nil {
			ctx = stitch_api.WithPendingEdit(ctx, dbc, userUUID, review, snapshot)
		}
		return templates.StitchWorkspacePage(projectUUID.String(), username, readOnly, snapshot.Revision, snapshot.Document.Width, snapshot.Document.Height, initialStyle, initialCaptionID, fonts, presets, timeline, previewMessage, censorConfig, snapshot, history, projectMeta.ParentProjectID, projectMeta.ParentTitle, projectMeta.YouTubeVideoID, uploads, uuid.NewString()).Render(ctx, c.Response())
	}
}
