package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/agent"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/editorial"
	"thirdcoast.systems/rewind/internal/mcp"
)

type obj = map[string]any

// Reused by registration and OpenAPI so the resource aliases stay in sync.
var editorialResources = []struct{ method, path, op string }{
	{"GET", "/models", "get_model_workspace"},
	{"GET", "/clipping-jobs", "list_clipping_jobs"},
	{"GET", "/clipping-jobs/:job_id", "get_clipping_job"},
	{"GET", "/clipping-profiles", "list_clipping_profiles"},
	{"GET", "/editorial-candidates", "list_editorial_candidates"},
	{"GET", "/editorial-feedback", "get_editorial_feedback"},
	{"GET", "/episodes/:video_id/coverage", "get_episode_coverage"},
	{"GET", "/setup", "get_rewind_capabilities"},
	{"GET", "/projects/:project_id/validation", "validate_stitch_project"},
	{"GET", "/clipping-jobs/:job_id/validation", "validate_clipping_job"},
	{"GET", "/projects/:project_id/packaging", "preview_title_cover_pair"},
	{"POST", "/clipping-jobs", "create_clipping_job"},
	{"POST", "/clipping-profiles", "update_clipping_profile"},
	{"POST", "/projects/:project_id/edits", "extend_stitch_project"},
	{"POST", "/projects/:project_id/packaging", "select_project_packaging"},
	{"POST", "/editorial-candidates", "save_clip_candidates"},
	{"POST", "/review-batches", "prepare_review_batch"},
	{"POST", "/editorial-feedback", "return_for_revision"},
	{"POST", "/clipping-jobs/:job_id/delegate", "delegate"},
}

func (s *Webserver) editorialCredential(c echo.Context) (*db.APIToken, bool, error) {
	if h := c.Request().Header.Get("Authorization"); h != "" {
		t, e := mcp.Authenticate(c.Request().Context(), s.dbc, h)
		if e != nil {
			return nil, false, echo.NewHTTPError(401, "Check the agent token")
		}
		return t, false, nil
	}
	uid, _, e := common.RequireSessionUser(c, s.sessionManager)
	if e != nil {
		return nil, false, e
	}
	return &db.APIToken{UserID: uid, Scopes: []string{"mcp:read", "mcp:write"}}, true, nil
}
func editorialError(c echo.Context, e error) error {
	status := 400
	msg := e.Error()
	var sql *pgconn.PgError
	switch {
	case errors.Is(e, editorial.Denied):
		status = 403
	case errors.Is(e, editorial.Conflict):
		status = 409
	case errors.Is(e, editorial.Missing) || errors.Is(e, pgx.ErrNoRows):
		status = 404
	case errors.As(e, &sql):
		if sql.Code == "23505" {
			status = 409
			msg = "This item already exists"
		} else {
			status = 500
			msg = "Could not save or load editorial state"
			c.Logger().Errorf("editorial database error %s: %s", sql.Code, sql.Message)
		}
	}
	return c.JSON(status, obj{"error": msg, "message": msg, "status": status})
}
func (s *Webserver) registerEditorialRoutes() {
	s.GET("/clipping", func(c echo.Context) error {
		_, name, e := common.RequireSessionUser(c, s.sessionManager)
		if e != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		c.Response().Header().Set("Content-Type", "text/html; charset=utf-8")
		return templates.Clipping(name).Render(c.Request().Context(), c.Response())
	})
	api := s.Group("/api/v1")
	api.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Response().Header().Set("Cache-Control", "no-store")
			t, h, e := s.editorialCredential(c)
			if e != nil {
				return e
			}
			if !slices.Contains(t.Scopes, "mcp:read") {
				return editorialError(c, editorial.Denied)
			}
			c.Set("editorial_token", t)
			c.Set("editorial_human", h)
			contentType, _, _ := mime.ParseMediaType(c.Request().Header.Get("Content-Type"))
			if c.Request().Method == "POST" && contentType != "application/json" {
				return echo.NewHTTPError(415, "Use application/json")
			}
			return next(c)
		}
	})
	api.GET("/catalog", func(c echo.Context) error { return c.JSON(200, editorial.Catalog) })
	api.GET("/openapi.json", func(c echo.Context) error { return c.JSON(200, editorialSpec()) })
	for op, meta := range editorial.Catalog {
		api.POST("/"+meta.Group+"/"+op, s.editorialCall(op))
	}
	for _, resource := range editorialResources {
		api.Add(resource.method, resource.path, s.editorialCall(resource.op))
	}
	api.GET("/events", s.editorialEvents)
	api.GET("/videos", s.editorialVideos)
	api.GET("/agent-connections", func(c echo.Context) error {
		t := c.Get("editorial_token").(*db.APIToken)
		rows, e := s.dbc.Queries(c.Request().Context()).ListAPITokensByUser(c.Request().Context(), t.UserID)
		if e != nil {
			return editorialError(c, e)
		}
		items := []obj{}
		for _, v := range rows {
			if !c.Get("editorial_human").(bool) && v.ID != t.ID {
				continue
			}
			items = append(items, obj{"id": v.ID, "name": v.Name, "last_used_at": v.LastUsedAt, "revoked_at": v.RevokedAt, "scopes": v.Scopes, "connected": v.LastUsedAt.Valid && !v.RevokedAt.Valid})
		}
		return c.JSON(200, obj{"items": items})
	})
}
func (s *Webserver) editorialCall(op string) echo.HandlerFunc {
	return func(c echo.Context) error {
		var a editorial.Input
		ctx := c.Request().Context()
		t := c.Get("editorial_token").(*db.APIToken)
		human := c.Get("editorial_human").(bool)
		if c.Request().Method == "POST" {
			d := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, 2<<20))
			d.DisallowUnknownFields()
			if e := d.Decode(&a); e != nil || d.Decode(new(any)) != io.EOF {
				return echo.NewHTTPError(400, "Check the request fields and value types")
			}
			if a.Key == "" {
				a.Key = c.Request().Header.Get("Idempotency-Key")
			}
		} else {
			a.Job = c.QueryParam("job_id")
			a.Video = c.QueryParam("video_id")
			a.Project = c.QueryParam("project_id")
			if q := c.QueryParam("expected_revision"); q != "" {
				rev, e := strconv.ParseInt(q, 10, 64)
				if e != nil || rev < 0 {
					return echo.NewHTTPError(400, "Expected revision must be a nonnegative number")
				}
				a.Revision = rev
			}
			a.Limit, _ = strconv.Atoi(c.QueryParam("limit"))
			a.Offset, _ = strconv.Atoi(c.QueryParam("offset"))
		}
		if v := c.Param("job_id"); v != "" {
			a.Job = v
		}
		if v := c.Param("video_id"); v != "" {
			a.Video = v
		}
		if v := c.Param("project_id"); v != "" {
			a.Project = v
		}
		if op == "delegate" {
			if !human || a.Key == "" {
				return editorialError(c, editorial.Denied)
			}
			job, e := mcp.RunEditorial(ctx, s.dbc, t, true, "get_clipping_job", a)
			if e != nil {
				return editorialError(c, e)
			}
			if job["status"] != "active" {
				return editorialError(c, editorial.Conflict)
			}
			prompt := "Continue my manual Rewind clipping assignment " + a.Job + ". Call get_clipping_job, then claim available tasks. Respect the saved brief and existing projects. Validate and submit drafts for human review. Do not publish or schedule. " + a.Instructions
			run, e := agent.SubmitDelegated(ctx, s.dbc, t.UserID, "clipping:"+a.Job+":"+a.Key, prompt)
			if e != nil {
				return editorialError(c, e)
			}
			return c.JSON(202, obj{"run_id": run.ID, "status": run.Status, "job_id": a.Job})
		}
		result, e := mcp.RunEditorial(ctx, s.dbc, t, human, op, a)
		if e != nil {
			return editorialError(c, e)
		}
		return c.JSON(200, result)
	}
}
func (s *Webserver) editorialVideos(c echo.Context) error {
	limit, _ := strconv.Atoi(c.QueryParam("limit"))
	if limit <= 0 || limit > 100 {
		limit = 40
	}
	off, _ := strconv.Atoi(c.QueryParam("offset"))
	if off < 0 || off > 1000000 {
		return echo.NewHTTPError(400, "Choose an offset between 0 and 1000000")
	}
	ctx := c.Request().Context()
	rows, e := s.dbc.Queries(ctx).ListEditorialRecordings(ctx, &db.ListEditorialRecordingsParams{Search: c.QueryParam("q"), PageSize: int32(limit), PageOffset: int32(off)})
	if e != nil {
		return editorialError(c, e)
	}
	items := make([]json.RawMessage, len(rows))
	for i, b := range rows {
		items[i] = json.RawMessage(b)
	}
	return c.JSON(200, obj{"items": items, "next_offset": off + len(items)})
}
func (s *Webserver) editorialEvents(c echo.Context) error {
	ctx := c.Request().Context()
	t := c.Get("editorial_token").(*db.APIToken)
	w := c.Response()
	if !c.Get("editorial_human").(bool) {
		return editorialError(c, editorial.Denied)
	}
	last, _ := strconv.ParseInt(c.Request().Header.Get("Last-Event-ID"), 10, 64)
	if last <= 0 {
		var e error
		if last, e = s.dbc.Queries(ctx).LatestEditorialEventID(ctx, t.UserID); e != nil {
			return e
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		if _, e := fmt.Fprint(w, ": connected\n\n"); e != nil {
			return nil
		}
		w.Flush()
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		rows, e := s.dbc.Queries(ctx).ListEditorialActivity(ctx, &db.ListEditorialActivityParams{UserID: t.UserID, CursorID: last})
		if e != nil {
			return e
		}
		for _, v := range rows {
			last = v.ID
			raw, e := json.Marshal(obj{"id": v.ID, "job_id": v.JobID, "operation": v.Operation})
			if e != nil {
				return e
			}
			if _, e = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", last, raw); e != nil {
				return nil
			}
		}
	}
}
