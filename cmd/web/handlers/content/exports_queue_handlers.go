package content

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/encode"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/exportq"
	"thirdcoast.systems/rewind/internal/stitch"
)

// HandleExportsQueue serves the live Stitch export queue and its session-authenticated actions.
func HandleExportsQueue(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, username, err := exportsSession(c, sm)
		if err != nil {
			if c.Request().Method == http.MethodGet && c.Request().URL.Path == "/exports" {
				return c.Redirect(http.StatusSeeOther, "/login?next="+neturl.QueryEscape(c.Request().URL.RequestURI()))
			}
			return err
		}
		actor := exportsActor(c, owner, username, sm)
		service := exportq.New(dbc.Pool, func(ctx context.Context, a exportq.Actor, id string) (bool, error) {
			var jobID pgtype.UUID
			if err := jobID.Scan(id); err != nil {
				return false, nil
			}
			var viewer pgtype.UUID
			if err := viewer.Scan(a.UserID); err != nil || stitch.NewStore(dbc).ValidateExportJobAccess(ctx, viewer, jobID, a.Admin) != nil {
				return false, nil
			}
			return stitch_api.CanListExport(c, dbc, jobID), nil
		})
		service.SetLogTailProvider(exportsLogTailProvider())
		if c.Request().URL.Path == "/exports" {
			if exportsBoardParam(c) == "history" {
				return exportsRenderDocument(c, dbc, service, actor)
			}
			view := exportsShellView(c, actor)
			view.Board = "queue"
			return templates.ExportsQueue(view).Render(c.Request().Context(), c.Response())
		}
		switch c.Request().URL.Path {
		case "/exports/list":
			return exportsList(c, dbc, service, actor)
		case "/exports/view":
			return exportsRenderFragment(c, dbc, service, actor)
		case "/exports/stream":
			return exportsStream(c, dbc, service, actor)
		case "/exports/reorder":
			return exportsMutate(c, dbc, service, actor, "reorder")
		case "/exports/priority":
			return exportsMutate(c, dbc, service, actor, "priority")
		case "/exports/cancel":
			return exportsMutate(c, dbc, service, actor, "cancel")
		case "/exports/retry":
			return exportsMutate(c, dbc, service, actor, "retry")
		case "/exports/worker":
			return exportsMutate(c, dbc, service, actor, "worker")
		case "/exports/undo":
			return exportsMutate(c, dbc, service, actor, "undo")
		case "/exports/delete":
			return exportsMutate(c, dbc, service, actor, "delete")
		}
		if strings.HasPrefix(c.Request().URL.Path, "/exports/job/") {
			path := strings.TrimPrefix(c.Request().URL.Path, "/exports/job/")
			if strings.HasSuffix(path, "/log") {
				return exportsLog(c, service, actor, strings.TrimSuffix(path, "/log"))
			}
			return exportsDetail(c, service, actor, path)
		}
		return echo.ErrNotFound
	}
}

// HandleExportsPoster serves the authenticated poster image for one Stitch job.
func HandleExportsPoster(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, username, err := exportsSession(c, sm)
		if err != nil {
			return err
		}
		actor := exportsActor(c, owner, username, sm)
		id := c.Param("id")
		if id == "" {
			id = strings.TrimSuffix(strings.TrimPrefix(c.Request().URL.Path, "/api/stitch/"), "/poster")
		}
		var jobID pgtype.UUID
		if e := jobID.Scan(id); e != nil {
			return echo.ErrNotFound
		}
		var viewer pgtype.UUID
		if e := viewer.Scan(actor.UserID); e != nil || stitch.NewStore(dbc).ValidateExportJobAccess(c.Request().Context(), viewer, jobID, actor.Admin) != nil || !stitch_api.CanListExport(c, dbc, jobID) {
			return exportsError(c, exportq.ErrForbidden)
		}
		var stored string
		var snapshot []byte
		if err = dbc.Pool.QueryRow(c.Request().Context(), `SELECT COALESCE(poster_path,''), document_snapshot FROM stitch_jobs WHERE id=$1`, id).Scan(&stored, &snapshot); err != nil {
			return echo.ErrNotFound
		}
		c.Response().Header().Set(echo.HeaderCacheControl, "private, max-age=3600")
		exportsDir := os.Getenv("EXPORTS_DIR")
		if exportsDir == "" {
			exportsDir = "/exports"
		}
		downloadsDir := os.Getenv("DOWNLOADS_DIR")
		if downloadsDir == "" {
			downloadsDir = "/downloads"
		}
		poster, err := encode.ExportPosterPath(exportsDir, id)
		if err != nil {
			return echo.ErrNotFound
		}
		if stored != "" {
			storedPath := stored
			if !filepath.IsAbs(storedPath) {
				storedPath = filepath.Join(exportsDir, storedPath)
			}
			if safePosterPath(exportsDir, storedPath) {
				poster = storedPath
			}
		}
		if safePosterPath(exportsDir, poster) {
			if info, statErr := os.Stat(poster); statErr == nil && info.Mode().IsRegular() && info.Size() > 0 {
				return c.File(poster)
			}
		}
		poster, err = encode.EnsureExportPoster(c.Request().Context(), db.New(dbc.Pool), exportsDir, downloadsDir, id, snapshot)
		if err != nil || !safePosterPath(exportsDir, poster) {
			return echo.ErrNotFound
		}
		return c.File(poster)
	}
}

func exportsLogTailProvider() exportq.LogTailFunc {
	return func(ctx context.Context, jobID string, limit int) ([]string, error) {
		if lines := encode.ExportLogTail(jobID); len(lines) > 0 {
			if len(lines) > limit {
				lines = lines[len(lines)-limit:]
			}
			return lines, nil
		}
		return encode.ReadLatestExportLogTail(os.Getenv("EXPORTS_DIR"), jobID, limit)
	}
}

func safePosterPath(root, candidate string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	pathAbs, err := filepath.Abs(candidate)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, pathAbs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func exportsSession(c echo.Context, sm *auth.SessionManager) (pgtype.UUID, string, error) {
	owner, username, err := common.RequireSessionUser(c, sm)
	if err != nil {
		return pgtype.UUID{}, "", echo.NewHTTPError(http.StatusUnauthorized, "session required")
	}
	if common.DenyUnscopedLibrary(c) {
		return pgtype.UUID{}, "", echo.NewHTTPError(http.StatusForbidden, "workspace required")
	}
	return owner, username, nil
}

func exportsActor(c echo.Context, owner pgtype.UUID, username string, sm *auth.SessionManager) exportq.Actor {
	return exportq.Actor{Kind: "human", ID: owner.String(), UserID: owner.String(), Name: username, Admin: sm.GetAccessLevel(c.Request()) == auth.AccessAdmin}
}

func exportsBoardParam(c echo.Context) string {
	if c.QueryParam("view") == "history" {
		return "history"
	}
	return "queue"
}

func applyExportsBoardLimits(board string, opts *exportq.SnapshotOptions) {
	if opts == nil {
		return
	}
	if opts.Limits == nil {
		opts.Limits = map[string]int{}
	}
	if board == "history" {
		opts.Limits["queued"] = 0
		return
	}
	opts.Limits["ready"] = 0
	opts.Limits["error"] = 0
	opts.Limits["cancelled"] = 0
}

func exportsRenderDocument(c echo.Context, dbc *db.DatabaseConnection, service *exportq.Service, actor exportq.Actor) error {
	view, err := exportsView(c, dbc, service, actor)
	if err != nil {
		return exportsError(c, err)
	}
	return templates.ExportsQueue(view).Render(c.Request().Context(), c.Response())
}

func exportsRenderFragment(c echo.Context, dbc *db.DatabaseConnection, service *exportq.Service, actor exportq.Actor) error {
	view, err := exportsView(c, dbc, service, actor)
	if err != nil {
		return exportsError(c, err)
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if err = sse.PatchElementTempl(templates.ExportsViewFragment(view), datastar.WithSelectorID("exports-view")); err != nil {
		return err
	}
	encoded, err := json.Marshal(map[string]any{"exportsBoard": view.Board, "exportsLane": view.Lane})
	if err != nil {
		return err
	}
	return sse.PatchSignals(encoded)
}

func exportsView(c echo.Context, dbc *db.DatabaseConnection, service *exportq.Service, actor exportq.Actor, windows ...exportsSignals) (templates.ExportsQueueView, error) {
	view := templates.ExportsQueueView{Username: actor.Name, Board: exportsBoardParam(c), Lane: queryDefault(c, "lane", "exports"), Status: queryDefault(c, "status", "all"), Query: c.QueryParam("q"), ProjectID: c.QueryParam("project_id"), FolderID: c.QueryParam("folder_id"), Orientation: c.QueryParam("orientation"), Kind: c.QueryParam("kind"), Age: c.QueryParam("age")}
	var signals *exportsSignals
	if len(windows) > 0 {
		signals = &windows[0]
		if c.QueryParam("view") == "" && (signals.Board == "history" || signals.Board == "queue") {
			view.Board = signals.Board
		}
		if c.QueryParam("lane") == "" && (signals.ExportsLane == "exports" || signals.ExportsLane == "frames") {
			view.Lane = signals.ExportsLane
		}
	}
	opts, err := exportsSnapshotOptions(view.Lane, view.Kind, view.Status, view.ProjectID, view.FolderID, view.Orientation, view.Query, view.Age, signals)
	if err != nil {
		return view, err
	}
	applyExportsBoardLimits(view.Board, &opts)
	snap, err := service.Snapshot(c.Request().Context(), actor, opts)
	if err != nil {
		return view, err
	}
	applyExportsSnapshot(&view, snap)
	uploadIDs, err := stitchUploadIDs(view.Result.Jobs)
	if err != nil {
		return view, err
	}
	view.Uploads, err = listYouTubeUploadViews(c.Request().Context(), dbc, "stitch", uploadIDs)
	if err != nil {
		return view, err
	}
	events, err := service.RecentEvents(c.Request().Context(), actor, 8)
	if err != nil {
		view.RecentActionsError = "Recent actions could not be loaded."
	} else {
		view.Queue.RecentActions = events
	}
	view.Projects = exportProjectOptions(view.Result.Jobs)
	folders, err := exportFolderOptions(c.Request().Context(), dbc, actor.UserID)
	if err == nil {
		view.Folders = folders
	}
	if view.Board == "history" && dbc != nil {
		rows, accountErr := dbc.Queries(c.Request().Context()).ListYouTubeAccounts(c.Request().Context())
		if accountErr == nil {
			for _, row := range rows {
				if row == nil || !row.Active || !row.Connected {
					continue
				}
				view.YouTubeAccounts = append(view.YouTubeAccounts, templates.ExportYouTubeAccount{ID: row.ID.String(), Label: row.Label})
			}
		}
	}
	return view, nil
}

func exportsShellView(c echo.Context, actor exportq.Actor) templates.ExportsQueueView {
	return templates.ExportsQueueView{
		Username: actor.Name, Deferred: true, Board: "queue",
		Lane: queryDefault(c, "lane", "exports"), Status: queryDefault(c, "status", "all"),
		Query: c.QueryParam("q"), ProjectID: c.QueryParam("project_id"), FolderID: c.QueryParam("folder_id"),
		Orientation: c.QueryParam("orientation"), Kind: c.QueryParam("kind"), Age: c.QueryParam("age"),
	}
}

func exportProjectOptions(jobs []exportq.Job) []templates.ExportsQueueOption {
	seen := map[string]bool{}
	var out []templates.ExportsQueueOption
	for _, job := range jobs {
		if job.ProjectID == nil || *job.ProjectID == "" || seen[*job.ProjectID] {
			continue
		}
		seen[*job.ProjectID] = true
		out = append(out, templates.ExportsQueueOption{ID: *job.ProjectID, Name: job.ProjectTitle})
	}
	return out
}

func exportFolderOptions(ctx context.Context, dbc *db.DatabaseConnection, userID string) ([]templates.ExportsQueueOption, error) {
	rows, err := dbc.Queries(ctx).ListExportQueueFolders(ctx, userID)
	if err != nil {
		return nil, err
	}
	var out []templates.ExportsQueueOption
	for _, row := range rows {
		out = append(out, templates.ExportsQueueOption{ID: row.ID, Name: row.Name})
	}
	return out, nil
}

func queryDefault(c echo.Context, key, whenEmpty string) string {
	if v := c.QueryParam(key); v != "" {
		return v
	}
	return whenEmpty
}
func exportsStatus(s string) []string {
	if s == "" || s == "all" {
		return nil
	}
	return []string{s}
}
func exportsAge(age string) (*time.Time, error) {
	var d time.Duration
	switch age {
	case "", "all":
		return nil, nil
	case "1h":
		d = time.Hour
	case "24h":
		d = 24 * time.Hour
	case "7d":
		d = 7 * 24 * time.Hour
	default:
		return nil, exportq.ErrInvalid
	}
	t := time.Now().Add(-d)
	return &t, nil
}

func exportsWindowSize(s exportsSignals, status string) int {
	var n int
	switch status {
	case "processing":
		n = s.LoadedProcessing
	case "queued":
		n = s.LoadedQueued
	case "ready":
		n = s.LoadedReady
	case "error":
		n = s.LoadedError
	case "cancelled":
		n = s.LoadedCancelled
	}
	if n > 2000 {
		return 2000
	}
	return n
}

func exportsJobUploadHash(job exportq.Job, upload templates.YouTubeUploadView) string {
	data, _ := json.Marshal(struct {
		Job    exportq.Job
		Upload templates.YouTubeUploadView
	}{job, upload})
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func exportsProgressUploadKey(job exportq.Job, upload templates.YouTubeUploadView) string {
	return exportq.JobProgressKey(job) + "|" + exportsJSON(upload)
}

func stitchUploadIDs(jobs []exportq.Job) ([]pgtype.UUID, error) {
	ids := make([]pgtype.UUID, 0, len(jobs))
	seen := make(map[string]struct{}, len(jobs))
	for _, job := range jobs {
		if _, ok := seen[job.ID]; ok {
			continue
		}
		seen[job.ID] = struct{}{}
		var id pgtype.UUID
		if err := id.Scan(job.ID); err != nil {
			return nil, fmt.Errorf("invalid Stitch export id %q: %w", job.ID, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

type exportsSignals struct {
	IDs              []string            `json:"ids"`
	Selected         []string            `json:"exportsSelected"`
	ID               string              `json:"id"`
	ActionID         string              `json:"exportsActionID"`
	ActionKind       string              `json:"exportsActionKind"`
	RetryReason      string              `json:"exportsRetryReason"`
	WorkerAction     string              `json:"exportsWorkerAction"`
	OpenJob          string              `json:"exportsOpenJob"`
	BeforeID         string              `json:"before_id"`
	AfterID          string              `json:"after_id"`
	ExportsBeforeID  string              `json:"exportsBeforeID"`
	ExportsAfterID   string              `json:"exportsAfterID"`
	Tier             string              `json:"exportsPriority"`
	Move             string              `json:"exportsMove"`
	Priority         *int                `json:"priority"`
	Paused           *bool               `json:"paused"`
	ExportsPaused    *bool               `json:"exportsPaused"`
	Concurrency      *int                `json:"concurrency"`
	Step             int                 `json:"step"`
	ExportsStep      int                 `json:"exportsStep"`
	Precise          *int                `json:"exportsPrecise"`
	UndoEvent        int64               `json:"exportsUndoEvent"`
	Lane             string              `json:"lane"`
	Board            string              `json:"exportsBoard"`
	ExportsLane      string              `json:"exportsLane"`
	Status           string              `json:"status"`
	Query            string              `json:"q"`
	ProjectID        string              `json:"project_id"`
	FolderID         string              `json:"folder_id"`
	Orientation      string              `json:"orientation"`
	Kind             string              `json:"kind"`
	Age              string              `json:"age"`
	Cursor           string              `json:"cursor"`
	LoadedProcessing int                 `json:"exportsLoadedProcessing"`
	LoadedQueued     int                 `json:"exportsLoadedQueued"`
	LoadedReady      int                 `json:"exportsLoadedReady"`
	LoadedError      int                 `json:"exportsLoadedError"`
	LoadedCancelled  int                 `json:"exportsLoadedCancelled"`
	RenderedState    map[string]string   `json:"exportsRenderedState"`
	RenderedStatuses map[string]string   `json:"exportsRenderedStatuses"`
	RenderedOrder    map[string][]string `json:"exportsRenderedOrder"`
}

func exportsReadSignals(c echo.Context) (exportsSignals, error) {
	var s exportsSignals
	if err := datastar.ReadSignals(c.Request(), &s); err == nil {
		return s, nil
	}
	if err := json.NewDecoder(c.Request().Body).Decode(&s); err != nil {
		return s, echo.NewHTTPError(http.StatusBadRequest, "invalid queue request")
	}
	return s, nil
}

func exportsMutate(c echo.Context, dbc *db.DatabaseConnection, service *exportq.Service, actor exportq.Actor, action string) error {
	s, err := exportsReadSignals(c)
	if err != nil {
		return err
	}
	ids := s.IDs
	if len(ids) == 0 {
		ids = s.Selected
	}
	id := s.ID
	if id == "" {
		id = s.ActionID
	}
	if len(ids) == 0 && id != "" {
		ids = []string{id}
	}
	ctx := c.Request().Context()
	var mutation exportq.MutationResult
	switch action {
	case "reorder":
		beforeID, afterID := s.BeforeID, s.AfterID
		if beforeID == "" {
			beforeID = s.ExportsBeforeID
		}
		if afterID == "" {
			afterID = s.ExportsAfterID
		}
		// Row actions send the same job as both the action ID and selection.
		// Pass just one representation to the queue service.
		if len(ids) == 1 && ids[0] == id {
			id = ""
		}
		req := exportq.ReorderRequest{ID: id, IDs: ids, BeforeID: beforeID, AfterID: afterID}
		if s.ActionKind == "top" {
			req.ToTop = true
		}
		if s.ActionKind == "bottom" {
			req.ToBottom = true
		}
		mutation, err = service.Reorder(ctx, actor, req)
	case "priority":
		if s.ActionKind == "precise" {
			mutation, err = service.SetPriority(ctx, actor, exportq.PriorityRequest{IDs: ids, Priority: s.Precise})
		} else {
			mutation, err = service.SetPriority(ctx, actor, exportq.PriorityRequest{IDs: ids, Tier: s.Tier})
		}
	case "cancel":
		mutation, err = service.Cancel(ctx, actor, exportq.IDsRequest{IDs: ids})
	case "retry":
		mutation, err = service.Retry(ctx, actor, exportq.IDsRequest{IDs: ids, Reason: s.RetryReason})
	case "worker":
		step := s.Step
		if step == 0 {
			step = s.ExportsStep
		}
		var paused *bool
		var stepRequest *int
		if s.WorkerAction == "step" {
			stepRequest = &step
		} else if s.WorkerAction == "toggle" {
			paused = s.Paused
			if paused == nil {
				paused = s.ExportsPaused
			}
		}
		mutation, err = service.SetWorker(ctx, actor, exportq.WorkerRequest{Paused: paused, Step: stepRequest})
	case "undo":
		mutation, err = service.Undo(ctx, actor, s.UndoEvent)
	case "delete":
		target := strings.TrimSpace(id)
		if target == "" && len(ids) > 0 {
			target = strings.TrimSpace(ids[0])
		}
		dir := os.Getenv("EXPORTS_DIR")
		if dir == "" {
			dir = "/exports"
		}
		deleted, delErr := service.Delete(ctx, actor, target, dir)
		if exportsWantsJSON(c) {
			if delErr != nil {
				return c.JSON(exportDeleteStatus(delErr), map[string]string{"error": delErr.Error()})
			}
			return c.JSON(http.StatusOK, deleted)
		}
		err = delErr
	}
	if err != nil {
		return exportsActionError(c, err)
	}
	view, err := exportsView(c, dbc, service, actor, s)
	if err != nil {
		return exportsActionError(c, err)
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if err = sse.PatchElementTempl(templates.ExportsProcessingFragment(view), datastar.WithSelectorID("exports-processing")); err != nil {
		return err
	}
	if err = sse.PatchElementTempl(templates.ExportsQueuedFragment(view), datastar.WithSelectorID("exports-queued")); err != nil {
		return err
	}
	if err = sse.PatchElementTempl(templates.ExportsDoneFragment(view), datastar.WithSelectorID("exports-done")); err != nil {
		return err
	}
	if err = sse.PatchElementTempl(templates.ExportsFailedFragment(view), datastar.WithSelectorID("exports-failed")); err != nil {
		return err
	}
	if err = sse.PatchElementTempl(templates.ExportsLaneNav(view), datastar.WithSelectorID("exports-lane")); err != nil {
		return err
	}
	if err = sse.PatchElementTempl(templates.ExportsCountFragment(view), datastar.WithSelectorID("exports-tabs")); err != nil {
		return err
	}
	if err = sse.PatchElementTempl(templates.ExportsWorkerStatus(view.Queue), datastar.WithSelectorID("exports-worker-status")); err != nil {
		return err
	}
	if err = sse.PatchElementTempl(templates.ExportsWorkerToggle(view.Queue.Paused), datastar.WithSelectorID("exports-worker-toggle")); err != nil {
		return err
	}
	if err = sse.PatchElementTempl(templates.ExportsConcurrencyValue(view.Queue.Concurrency), datastar.WithSelectorID("exports-concurrency-value")); err != nil {
		return err
	}
	if err = sse.PatchElementTempl(templates.ExportsFrameStatus(view.Queue), datastar.WithSelectorID("exports-frame-status")); err != nil {
		return err
	}
	recent := templates.ExportsRecentActions(view.Queue.RecentActions)
	if view.RecentActionsError != "" {
		recent = templates.ExportsRecentActionsError(view.RecentActionsError)
	}
	if err = sse.PatchElementTempl(recent, datastar.WithSelectorID("exports-recent-actions")); err != nil {
		return err
	}
	toastMessage := "Queue order updated"
	if action == "priority" {
		toastMessage = "Priority updated"
	}
	if action == "worker" {
		toastMessage = "Worker setting updated"
	}
	toastEvent := mutation.EventID
	if action == "delete" {
		toastMessage = "Export deleted"
	}
	if action == "undo" || action == "cancel" || action == "retry" || action == "delete" {
		toastEvent = 0
	}
	if err = sse.PatchElementTempl(templates.ExportsUndoToast(toastEvent, toastMessage), datastar.WithSelectorID("exports-toast")); err != nil {
		return err
	}
	return sse.PatchElementTempl(templates.ExportsError(""), datastar.WithSelectorID("exports-errors"))
}

func exportsList(c echo.Context, dbc *db.DatabaseConnection, service *exportq.Service, actor exportq.Actor) error {
	s, err := exportsReadSignals(c)
	if err != nil {
		return err
	}
	if s.Lane == "" {
		s.Lane = c.QueryParam("lane")
	}
	if s.Status == "" {
		s.Status = c.QueryParam("status")
	}
	if s.Cursor == "" {
		s.Cursor = c.QueryParam("cursor")
	}
	if s.Query == "" {
		s.Query = c.QueryParam("q")
	}
	if s.ProjectID == "" {
		s.ProjectID = c.QueryParam("project_id")
	}
	if s.FolderID == "" {
		s.FolderID = c.QueryParam("folder_id")
	}
	if s.Orientation == "" {
		s.Orientation = c.QueryParam("orientation")
	}
	if s.Kind == "" {
		s.Kind = c.QueryParam("kind")
	}
	if s.Age == "" {
		s.Age = c.QueryParam("age")
	}
	if s.Status == "" {
		s.Status = "all"
	}
	createdAfter, err := exportsAge(s.Age)
	if err != nil {
		return exportsError(c, err)
	}
	result, err := service.List(c.Request().Context(), actor, exportq.ListOptions{Lane: s.Lane, Kind: s.Kind, Status: exportsStatus(s.Status), ProjectID: s.ProjectID, FolderID: s.FolderID, Orientation: s.Orientation, CreatedAfter: createdAfter, Query: s.Query, PageSize: 50, Cursor: s.Cursor})
	if err != nil {
		return exportsActionError(c, err)
	}
	view := templates.ExportsQueueView{Result: result, Lane: s.Lane, Status: s.Status, Query: s.Query, ProjectID: s.ProjectID, FolderID: s.FolderID, Orientation: s.Orientation, Kind: s.Kind, Age: s.Age}
	uploadIDs, err := stitchUploadIDs(result.Jobs)
	if err != nil {
		return exportsActionError(c, err)
	}
	view.Uploads, err = listYouTubeUploadViews(c.Request().Context(), dbc, "stitch", uploadIDs)
	if err != nil {
		return exportsActionError(c, err)
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if s.Cursor != "" {
		patches := []struct {
			selector  string
			component templ.Component
		}{{"exports-processing", templates.ExportsProcessingRows(view)}, {"exports-queued", templates.ExportsQueueRows(view)}, {"exports-done", templates.ExportsDoneRows(view)}, {"exports-failed", templates.ExportsFailedRows(view)}}
		for _, patch := range patches {
			if err := sse.PatchElementTempl(patch.component, datastar.WithSelectorID(patch.selector), datastar.WithModeAppend()); err != nil {
				return err
			}
		}
		if s.RenderedState == nil {
			s.RenderedState = map[string]string{}
		}
		if s.RenderedStatuses == nil {
			s.RenderedStatuses = map[string]string{}
		}
		if s.RenderedOrder == nil {
			s.RenderedOrder = map[string][]string{}
		}
		for _, job := range result.Jobs {
			s.RenderedState[job.ID] = exportsJobUploadHash(job, view.Uploads[job.ID])
			s.RenderedStatuses[job.ID] = job.Status
			s.RenderedOrder[job.Status] = append(s.RenderedOrder[job.Status], job.ID)
		}
		switch s.Status {
		case "processing":
			s.LoadedProcessing += len(result.Jobs)
		case "queued":
			s.LoadedQueued += len(result.Jobs)
		case "ready":
			s.LoadedReady += len(result.Jobs)
		case "error":
			s.LoadedError += len(result.Jobs)
		case "cancelled":
			s.LoadedCancelled += len(result.Jobs)
		}
	} else {
		patches := []struct {
			selector  string
			component templ.Component
		}{{"exports-processing", templates.ExportsProcessingFragment(view)}, {"exports-queued", templates.ExportsQueuedFragment(view)}, {"exports-done", templates.ExportsDoneFragment(view)}, {"exports-failed", templates.ExportsFailedFragment(view)}}
		for _, patch := range patches {
			if err := sse.PatchElementTempl(patch.component, datastar.WithSelectorID(patch.selector)); err != nil {
				return err
			}
		}
	}
	stateSignals := map[string]any{"exportsRenderedState": s.RenderedState, "exportsRenderedStatuses": s.RenderedStatuses, "exportsRenderedOrder": s.RenderedOrder, "exportsLoadedProcessing": s.LoadedProcessing, "exportsLoadedQueued": s.LoadedQueued, "exportsLoadedReady": s.LoadedReady, "exportsLoadedError": s.LoadedError, "exportsLoadedCancelled": s.LoadedCancelled}
	encodedSignals, _ := json.Marshal(stateSignals)
	if err := sse.PatchSignals(encodedSignals); err != nil {
		return err
	}
	return sse.PatchElementTempl(templates.ExportsPagination(view, s.Status, result.NextCursor), datastar.WithSelectorID("exports-pagination-"+s.Status))
}

func exportsDetail(c echo.Context, service *exportq.Service, actor exportq.Actor, id string) error {
	detail, err := service.Detail(c.Request().Context(), actor, id, 50)
	if err != nil {
		return exportsActionError(c, err)
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if c.QueryParam("refresh") == "1" {
		if err = sse.PatchElementTempl(templates.ExportsDrawerStatus(detail), datastar.WithSelectorID("drawer-status")); err != nil {
			return err
		}
		return sse.PatchElementTempl(templates.ExportsDrawerLog(detail), datastar.WithSelectorID("drawer-log"))
	}
	if err = sse.PatchSignals([]byte(`{"exportsOpenJob":"` + id + `"}`)); err != nil {
		return err
	}
	return sse.PatchElementTempl(templates.ExportsDrawer(detail), datastar.WithSelectorID("exports-drawer-content"))
}

func exportsLog(c echo.Context, service *exportq.Service, actor exportq.Actor, id string) error {
	detail, err := service.Detail(c.Request().Context(), actor, id, 200)
	if err != nil {
		return exportsError(c, err)
	}
	c.Response().Header().Set(echo.HeaderContentType, "text/plain; charset=utf-8")
	if log, e := encode.ReadLatestExportLog(os.Getenv("EXPORTS_DIR"), id); e == nil {
		return c.Blob(http.StatusOK, "text/plain; charset=utf-8", log)
	}
	return c.String(http.StatusOK, strings.Join(detail.LogTail, "\n"))
}

func exportsStream(c echo.Context, dbc *db.DatabaseConnection, service *exportq.Service, actor exportq.Actor) error {
	var signals exportsSignals
	_ = datastar.ReadSignals(c.Request(), &signals)
	opts, err := exportsSnapshotOptions(queryDefault(c, "lane", "exports"), c.QueryParam("kind"), queryDefault(c, "status", "all"), c.QueryParam("project_id"), c.QueryParam("folder_id"), c.QueryParam("orientation"), c.QueryParam("q"), c.QueryParam("age"), &signals)
	if err != nil {
		return exportsError(c, err)
	}
	board := exportsBoardParam(c)
	applyExportsBoardLimits(board, &opts)
	// Subscribe before the first read so a commit during that read is not lost.
	wake, unsubscribe := events.Default.Subscribe("stitch_jobs", "stitch_jobs_changed", "youtube_uploads_changed")
	defer unsubscribe()
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	ctx := c.Request().Context()
	st := exportsLivePatchState{signals: signals}
	view := templates.ExportsQueueView{Board: board, Lane: opts.Lane, Status: opts.Status, Query: opts.Query, ProjectID: opts.ProjectID, FolderID: opts.FolderID, Orientation: opts.Orientation, Kind: opts.Kind, Age: c.QueryParam("age")}
	snapshot := func() error {
		if ctx.Err() != nil {
			return nil
		}
		shell := exportsAwaitingShell(&st)
		live, e := service.Live(ctx, actor, opts)
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			st.readFailed = true
			return sse.PatchElementTempl(templates.ExportsError("The export queue could not be read. This page will retry."), datastar.WithSelectorID("exports-errors"))
		}
		uploadIDs, idErr := stitchUploadIDs(live.Jobs)
		if idErr != nil {
			st.readFailed = true
			return sse.PatchElementTempl(templates.ExportsError("The export queue could not be read. This page will retry."), datastar.WithSelectorID("exports-errors"))
		}
		uploads, uploadErr := listYouTubeUploadViews(ctx, dbc, "stitch", uploadIDs)
		if uploadErr != nil {
			uploads = map[string]templates.YouTubeUploadView{}
		}
		view.Uploads = uploads
		var recent []exportq.Event
		patchRecent := false
		if view.Board == "history" && (shell || live.MaxEventID != st.prevEvent) {
			found, eventErr := service.RecentEvents(ctx, actor, 8)
			if eventErr != nil {
				if err := sse.PatchElementTempl(templates.ExportsRecentActionsError("Recent actions could not be loaded."), datastar.WithSelectorID("exports-recent-actions")); err != nil {
					return err
				}
			} else {
				recent = found
				patchRecent = true
			}
		}
		if err := applyExportsLivePatch(sse, &st, view, live, recent, patchRecent); err != nil {
			return err
		}
		st.readFailed = false
		if uploadErr != nil {
			if err := sse.PatchElementTempl(templates.ExportsError("YouTube status could not be loaded."), datastar.WithSelectorID("exports-errors")); err != nil {
				return err
			}
		}
		if !shell || view.Board != "history" {
			return nil
		}
		view.Projects = exportProjectOptions(live.Jobs)
		folders, folderErr := exportFolderOptions(ctx, dbc, actor.UserID)
		if folderErr != nil {
			if err := sse.PatchElementTempl(templates.ExportsError("Folders could not be loaded."), datastar.WithSelectorID("exports-errors")); err != nil {
				return err
			}
		} else {
			view.Folders = folders
		}
		if err := sse.PatchElementTempl(templates.ExportsProjectFilter(view), datastar.WithSelectorID("exports-project-filter"), datastar.WithModeReplace()); err != nil {
			return err
		}
		return sse.PatchElementTempl(templates.ExportsFolderFilter(view), datastar.WithSelectorID("exports-folder-filter"), datastar.WithModeReplace())
	}
	heartbeat := time.NewTicker(exportsStreamHeartbeat)
	defer heartbeat.Stop()
	err = streamExportsLive(ctx, wake, heartbeat.C, snapshot, func() error {
		if ctx.Err() != nil {
			return nil
		}
		if st.readFailed {
			return snapshot()
		}
		if e := common.WriteSSEKeepalive(c); e != nil {
			return errExportsStreamClosed
		}
		return nil
	})
	if err != nil && ctx.Err() == nil && !errors.Is(err, errExportsStreamClosed) {
		return err
	}
	return nil
}

func exportsSnapshotOptions(lane, kind, status, project, folder, orientation, query, age string, signals *exportsSignals) (exportq.SnapshotOptions, error) {
	after, err := exportsAge(age)
	if err != nil {
		return exportq.SnapshotOptions{}, err
	}
	if lane == "" {
		lane = "exports"
	}
	if status == "" {
		status = "all"
	}
	return exportq.SnapshotOptions{
		Lane: lane, Kind: kind, Status: status, ProjectID: project, FolderID: folder,
		Orientation: orientation, CreatedAfter: after, Query: query, Limits: exportsSnapshotLimits(status, signals),
	}, nil
}

func exportsSnapshotLimits(status string, signals *exportsSignals) map[string]int {
	limits := map[string]int{"queued": 50, "ready": 50, "error": 50, "cancelled": 50}
	if signals != nil {
		for _, st := range []string{"queued", "ready", "error", "cancelled"} {
			n := exportsWindowSize(*signals, st)
			if n == 0 && signals.RenderedState == nil {
				n = 50
			}
			limits[st] = n
		}
	}
	if status != "" && status != "all" {
		for st := range limits {
			if st != status {
				limits[st] = 0
			}
		}
	}
	return limits
}

func applyExportsSnapshot(view *templates.ExportsQueueView, snap exportq.Snapshot) {
	view.Result = exportq.ListResult{Jobs: snap.Jobs, Totals: snap.Totals}
	view.Queue = snap.Worker()

	if snap.Cursors != nil {
		view.ProcessingCursor = snap.Cursors["processing"]
		view.QueuedCursor = snap.Cursors["queued"]
		view.DoneCursor = snap.Cursors["ready"]
		view.FailedCursor = snap.Cursors["error"]
		view.CancelledCursor = snap.Cursors["cancelled"]
	}
}

func exportsRendered(signals exportsSignals, id string) (hash, status string, known bool) {
	if signals.RenderedState != nil {
		hash, known = signals.RenderedState[id]
	}
	if signals.RenderedStatuses != nil {
		status = signals.RenderedStatuses[id]
	}
	return hash, status, known
}

func exportsUnchanged(job exportq.Job, upload templates.YouTubeUploadView, oldHash, oldStatus string, known bool) bool {
	if !known || oldStatus != job.Status {
		return false
	}
	return oldHash == exportsProgressUploadKey(job, upload) || oldHash == exportsJobUploadHash(job, upload)
}

func exportsNextHash(job exportq.Job, upload templates.YouTubeUploadView, oldHash string, known bool) string {
	if known && oldHash == exportsJobUploadHash(job, upload) {
		return exportsProgressUploadKey(job, upload)
	}
	if oldHash != "" {
		return oldHash
	}
	return exportsProgressUploadKey(job, upload)
}

func exportsSectionReplaced(status, oldStatus string, known bool, ordersChanged map[string]bool) bool {
	if ordersChanged["error"] || ordersChanged["cancelled"] {
		if status == "error" || status == "cancelled" || (known && (oldStatus == "error" || oldStatus == "cancelled")) {
			return true
		}
	}
	if ordersChanged[status] {
		return true
	}
	return known && oldStatus != "" && ordersChanged[oldStatus]
}

func exportsSameIDs(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func exportsWorkerFingerprint(q exportq.QueueState) string {
	lanes := q.Lanes
	if lanes == nil {
		lanes = map[string]exportq.LaneCounts{}
	}
	parts := []string{
		strconv.FormatBool(q.Paused),
		strconv.Itoa(q.Concurrency),
		strconv.FormatInt(q.MemoryLimitBytes, 10),
		strconv.FormatInt(lanes["frames"].Queued, 10),
		strconv.FormatInt(lanes["frames"].Processing, 10),
		strconv.Itoa(len(q.ProcessingIDs)),
	}
	return strings.Join(parts, "|")
}

func exportsJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func exportsCursorForStatus(view templates.ExportsQueueView, status string) string {
	switch status {
	case "processing":
		return view.ProcessingCursor
	case "queued":
		return view.QueuedCursor
	case "ready":
		return view.DoneCursor
	case "error":
		return view.FailedCursor
	case "cancelled":
		return view.CancelledCursor
	default:
		return ""
	}
}

func exportsSectionMounted(view templates.ExportsQueueView, status string) bool {
	if view.Board == "history" {
		return status == "ready" || status == "error" || status == "cancelled"
	}
	return status == "processing" || status == "queued"
}

func exportsSectionID(status string) string {
	switch status {
	case "processing":
		return "exports-processing"
	case "queued":
		return "exports-queued"
	case "ready":
		return "exports-done"
	default:
		return "exports-failed"
	}
}

func exportsListAll(ctx context.Context, service *exportq.Service, actor exportq.Actor) (exportq.ListResult, error) {
	all := exportq.ListResult{Totals: exportq.Totals{}}
	cursor := ""
	for {
		page, err := service.List(ctx, actor, exportq.ListOptions{Lane: "all", PageSize: 200, Cursor: cursor})
		if err != nil {
			return all, err
		}
		all.Jobs = append(all.Jobs, page.Jobs...)
		all.Totals = page.Totals
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func exportsError(c echo.Context, err error) error {
	if errors.Is(err, exportq.ErrForbidden) {
		return echo.NewHTTPError(http.StatusForbidden, "forbidden")
	}
	if errors.Is(err, exportq.ErrNotFound) {
		return echo.ErrNotFound
	}
	if errors.Is(err, exportq.ErrInvalid) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid queue request")
	}
	return echo.NewHTTPError(http.StatusInternalServerError, "export queue unavailable")
}

func exportsActionError(c echo.Context, err error) error {
	message := "Unable to apply export queue action."
	if errors.Is(err, exportq.ErrForbidden) {
		message = "You are not allowed to change one or more selected jobs."
	} else if errors.Is(err, exportq.ErrInvalid) {
		message = "The requested queue action is invalid for the selected jobs."
	} else if errors.Is(err, exportq.ErrNotFound) {
		message = "One or more selected jobs are no longer available."
	} else if errors.Is(err, exportq.ErrRetryReason) {
		message = "A stopped export needs a reason of 1 to 4000 characters before it can run again."
	} else if err != nil && (strings.Contains(err.Error(), "cancel it first") || strings.Contains(err.Error(), "export ")) {
		message = err.Error()
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return sse.PatchElementTempl(templates.ExportsError(message), datastar.WithSelectorID("exports-errors"))
}

func exportsWantsJSON(c echo.Context) bool {
	return c.QueryParam("format") == "json"
}

func exportDeleteStatus(err error) int {
	switch {
	case errors.Is(err, exportq.ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, exportq.ErrNotFound):
		return http.StatusNotFound
	case err != nil && strings.Contains(err.Error(), "cancel it first"):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

func exportsInt(raw string, whenEmpty int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return whenEmpty, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid integer %q", raw)
	}
	return n, nil
}
