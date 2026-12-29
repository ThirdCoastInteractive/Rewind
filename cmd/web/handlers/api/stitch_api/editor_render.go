package stitch_api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/encode"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/pkg/censor"
)

type renderRequest struct {
	ExpectedRevision *int64 `json:"revision"`
	OperationKey     string `json:"operation_key"`
	WordHighlight    *bool  `json:"word_highlight,omitempty"`
	stitch.RenderOptions
}

func (r renderRequest) options() stitch.RenderOptions {
	opts := r.RenderOptions
	if r.WordHighlight != nil {
		opts.WordHighlight, opts.WordHighlightSet = *r.WordHighlight, true
	}
	return opts
}

func registerEditorRenderRoutes(e *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	registerCaptionPreviewRoutes(e, sm, dbc)
	e.POST("/stitch/projects/:id/exports", editorExport(sm, dbc))
	e.POST("/stitch/projects/:id/frames", editorFrame(sm, dbc))
	e.POST("/stitch/projects/:id/proxy", editorProxy(sm, dbc))
	e.GET("/stitch/projects/:id/proxy", editorProxyGet(sm, dbc))
	e.GET("/stitch/projects/:id/render-jobs", editorRenderJobs(sm, dbc))
	e.GET("/stitch/projects/:id/render-jobs/:jobID", editorRenderStatus(sm, dbc))
}

type proxyRequest struct {
	Revision      *int64          `json:"revision"`
	FrameTimeUS   int64           `json:"frame_time_us"`
	DurationUS    int64           `json:"duration_us"`
	CaptionMode   string          `json:"caption_mode,omitempty"`
	WordHighlight *bool           `json:"word_highlight,omitempty"`
	Censor        *censor.Options `json:"censor,omitempty"`
}

func editorProxy(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid project")
		}
		var req proxyRequest
		if err = editorJSON(c, &req); err != nil {
			return err
		}
		if req.Revision == nil || *req.Revision < 0 || req.FrameTimeUS < 0 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "revision and nonnegative frame_time_us are required"})
		}
		if req.DurationUS > 4_000_000 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "duration_us must be at most 4000000"})
		}
		if req.DurationUS < 0 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "duration_us must be nonnegative"})
		}
		store := stitch.NewStore(dbc)
		current, err := store.Get(c.Request().Context(), owner, project)
		if err != nil {
			return editorError(c, err)
		}
		if err = requireStitchDocumentSources(c, dbc, current.Document, map[string]bool{}, 0); err != nil {
			return err
		}
		captionMode := stitch.ResolveCaptionMode(req.CaptionMode, current.Document.Settings.CaptionMode)
		opts := stitch.ProxyRenderOptions(req.FrameTimeUS, captionMode, false, req.Censor)
		if req.WordHighlight != nil {
			opts.WordHighlight, opts.WordHighlightSet = *req.WordHighlight, true
		}
		snap, err := store.FrameSnapshot(c.Request().Context(), owner, project, *req.Revision, opts)
		if err != nil {
			return editorError(c, err)
		}
		exports := strings.TrimSpace(os.Getenv("EXPORTS_DIR"))
		if exports == "" {
			exports = "/exports"
		}
		data, err := encode.RenderCanonicalProxy(c.Request().Context(), dbc.Queries(c.Request().Context()), exports, storage.MediaRoot(), snap, req.FrameTimeUS, req.DurationUS)
		if err != nil {
			return editorError(c, fmt.Errorf("project %s proxy render failed: %w", project.String(), err))
		}
		c.Response().Header().Set("Cache-Control", "no-store")
		c.Response().Header().Set("X-Stitch-Project-ID", project.String())
		c.Response().Header().Set("X-Stitch-Revision", fmt.Sprint(*req.Revision))
		c.Response().Header().Set("X-Stitch-Frame-Time-US", fmt.Sprint(req.FrameTimeUS))
		return c.Blob(http.StatusOK, "video/mp4", data)
	}
}

func editorProxyGet(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		revision, err := strconv.ParseInt(c.QueryParam("revision"), 10, 64)
		if err != nil || revision < 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "revision is required")
		}
		atUS, err := strconv.ParseInt(c.QueryParam("frame_time_us"), 10, 64)
		if err != nil || atUS < 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "frame_time_us is required")
		}
		durationUS := int64(3_000_000)
		if raw := c.QueryParam("duration_us"); raw != "" {
			durationUS, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || durationUS <= 0 || durationUS > 4_000_000 {
				return echo.NewHTTPError(http.StatusBadRequest, "duration_us must be between 1 and 4000000")
			}
		}
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid project")
		}
		store := stitch.NewStore(dbc)
		current, err := store.Get(c.Request().Context(), owner, project)
		if err != nil {
			return editorError(c, err)
		}
		if err = requireStitchDocumentSources(c, dbc, current.Document, map[string]bool{}, 0); err != nil {
			return err
		}
		captionMode := stitch.ResolveCaptionMode("", current.Document.Settings.CaptionMode)
		opts := stitch.ProxyRenderOptions(atUS, captionMode, false, nil)
		snapshot, err := store.FrameSnapshot(c.Request().Context(), owner, project, revision, opts)
		if err != nil {
			return editorError(c, err)
		}
		exports := strings.TrimSpace(os.Getenv("EXPORTS_DIR"))
		if exports == "" {
			exports = "/exports"
		}
		data, err := encode.RenderCanonicalProxy(c.Request().Context(), dbc.Queries(c.Request().Context()), exports, storage.MediaRoot(), snapshot, atUS, durationUS)
		if err != nil {
			return editorError(c, fmt.Errorf("project %s proxy render failed: %w", project.String(), err))
		}
		c.Response().Header().Set("Cache-Control", "no-store")
		c.Response().Header().Set("X-Stitch-Project-ID", project.String())
		c.Response().Header().Set("X-Stitch-Revision", strconv.FormatInt(revision, 10))
		c.Response().Header().Set("X-Stitch-Frame-Time-US", strconv.FormatInt(atUS, 10))
		return c.Blob(http.StatusOK, "video/mp4", data)
	}
}

// pageRequest is a browser fetch. Page scripts cannot strip Sec-Fetch-Site.
// Go clients, MCP, and the fixture scripts do not send it.
func pageRequest(r *http.Request) bool {
	return r != nil && strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")) != ""
}

// serverOperationKey mints an idempotency key for every browser request.
// Callers that omit Sec-Fetch-Site may still pass an explicit key.
func serverOperationKey(r *http.Request, key string) (string, error) {
	if pageRequest(r) {
		return uuid.NewString(), nil
	}
	key = strings.TrimSpace(key)
	if len(key) > 200 {
		return "", fmt.Errorf("operation_key is too long")
	}
	if key == "" {
		return uuid.NewString(), nil
	}
	return key, nil
}

func validRenderRequest(r *http.Request, req *renderRequest) error {
	if req == nil || req.ExpectedRevision == nil || *req.ExpectedRevision < 0 {
		return fmt.Errorf("revision is required")
	}
	key, err := serverOperationKey(r, req.OperationKey)
	if err != nil {
		return err
	}
	req.OperationKey = key
	if strings.TrimSpace(req.Scope) == "" {
		req.Scope = "all"
	}
	return nil
}

func renderJobResponse(job stitch.RenderJob) map[string]any {
	kind := job.Kind
	if kind == "" {
		kind = "export"
	}
	result := map[string]any{
		"id": job.ID, "project_id": job.ProjectID, "revision": job.Revision,
		"kind": kind, "status": job.Status, "options": job.Options,
		"mime": job.MIME, "progress": job.Progress, "progress_pct": job.Progress,
	}
	if job.Error != "" {
		result["error"] = job.Error
	}
	if len(job.SidecarURLs) > 0 {
		result["sidecar_urls"] = job.SidecarURLs
	}
	if job.AssetURL != "" {
		result["asset_url"] = "/api/stitch/" + job.ID.String() + "/stream"
	}
	return result
}

func queueExportRequest(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection) error {
	owner, _, err := editorUser(c, sm, dbc)
	if err != nil {
		return err
	}
	project, err := editorID(c)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid project")
	}
	var req renderRequest
	if err := editorJSON(c, &req); err != nil {
		return err
	}
	if err := validRenderRequest(c.Request(), &req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	store := stitch.NewStore(dbc)
	snapshot, err := store.Get(c.Request().Context(), owner, project)
	if err != nil {
		return editorError(c, err)
	}
	if err := requireStitchDocumentSources(c, dbc, snapshot.Document, map[string]bool{}, 0); err != nil {
		return err
	}
	job, err := store.QueueExport(c.Request().Context(), owner, project, *req.ExpectedRevision, req.OperationKey, req.options())
	if err != nil {
		return editorError(c, err)
	}
	return c.JSON(http.StatusOK, renderJobResponse(job))
}

func editorExport(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error { return queueExportRequest(c, sm, dbc) }
}

func editorFrame(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid project")
		}
		var req renderRequest
		if err := editorJSON(c, &req); err != nil {
			return err
		}
		if err := validRenderRequest(c.Request(), &req); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		if req.FrameTimeUS < 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "frame_time_us is required")
		}
		if strings.TrimSpace(req.Quality) == "" {
			req.Quality = "high"
		}
		if strings.TrimSpace(req.Format) == "" {
			req.Format = "png"
		}
		store := stitch.NewStore(dbc)
		current, err := store.Get(c.Request().Context(), owner, project)
		if err != nil {
			return editorError(c, err)
		}
		if err := requireStitchDocumentSources(c, dbc, current.Document, map[string]bool{}, 0); err != nil {
			return err
		}
		snapshot, err := store.FrameSnapshot(c.Request().Context(), owner, project, *req.ExpectedRevision, req.options())
		if err != nil {
			return editorError(c, err)
		}
		exportsDir := strings.TrimSpace(os.Getenv("EXPORTS_DIR"))
		if exportsDir == "" {
			exportsDir = "/exports"
		}
		png, err := encode.RenderCanonicalFrame(c.Request().Context(), dbc.Queries(c.Request().Context()), exportsDir, storage.MediaRoot(), snapshot, req.FrameTimeUS)
		if err != nil {
			return editorError(c, err)
		}
		c.Response().Header().Set("X-Stitch-Project-ID", project.String())
		c.Response().Header().Set("X-Stitch-Revision", fmt.Sprint(*req.ExpectedRevision))
		c.Response().Header().Set("X-Stitch-Frame-Time-US", fmt.Sprint(req.FrameTimeUS))
		if snapshot.Document.Width > 0 {
			c.Response().Header().Set("X-Stitch-Canvas-Width", fmt.Sprint(snapshot.Document.Width))
		}
		if snapshot.Document.Height > 0 {
			c.Response().Header().Set("X-Stitch-Canvas-Height", fmt.Sprint(snapshot.Document.Height))
		}
		for _, segment := range snapshot.Resolved {
			if req.FrameTimeUS < segment.StartUS || req.FrameTimeUS >= segment.StartUS+segment.DurationUS || segment.Layout == nil {
				continue
			}
			if layout, marshalErr := json.Marshal(segment.Layout); marshalErr == nil {
				c.Response().Header().Set("X-Stitch-Frame-Layout", string(layout))
			}
			break
		}
		c.Response().Header().Set("Cache-Control", "no-store")
		return c.Blob(http.StatusOK, "image/png", png)
	}
}

func editorRenderJobs(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid project")
		}
		jobs, err := stitch.NewStore(dbc).ListRenderJobs(c.Request().Context(), owner, project)
		if err != nil {
			return editorError(c, err)
		}
		out := make([]map[string]any, 0, len(jobs))
		for _, job := range jobs {
			out = append(out, renderJobResponse(job))
		}
		return c.JSON(http.StatusOK, map[string]any{"jobs": out})
	}
}

func editorRenderStatus(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid project")
		}
		jobID, err := common.RequireUUIDParam(c, "jobID")
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid job")
		}
		job, err := stitch.NewStore(dbc).GetRenderJob(c.Request().Context(), owner, jobID)
		if err != nil {
			return editorError(c, err)
		}
		if job.ProjectID != project {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "render job not found"})
		}
		return c.JSON(http.StatusOK, renderJobResponse(job))
	}
}
