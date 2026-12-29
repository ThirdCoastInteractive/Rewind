package content

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/creative"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func RegisterCreative(root, api *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	root.GET("/creative", func(c echo.Context) error {
		user, name, e := common.RequireSessionUser(c, sm)
		if e != nil || !user.Valid {
			return c.Redirect(http.StatusFound, "/login")
		}
		tenant := db.ParseTenant(common.ActorTenantID(c))
		if !tenant.Valid || common.DenyUnscopedLibrary(c) {
			return echo.ErrForbidden
		}
		ctx := c.Request().Context()
		c.Response().Header().Set("Cache-Control", "private, no-store")
		projects, err := (creative.Service{DB: dbc, UserID: user, TenantID: tenant}).List(ctx)
		if err != nil {
			return err
		}
		var current creative.Overview
		if id := c.QueryParam("project"); id != "" {
			for _, p := range projects {
				if p.ID == id {
					current = p
					break
				}
			}
			if current.ID == "" {
				return echo.ErrNotFound
			}
		}
		tab := c.QueryParam("tab")
		if tab == "" {
			tab = "home"
		}
		return templates.CreativeProduction(name, projects, current, tab, uuid.NewString()).Render(ctx, c.Response())
	})
	wrap := func(fn func(echo.Context, creative.Service) (any, error)) echo.HandlerFunc {
		return func(c echo.Context) error {
			user, name, e := common.RequireSessionUser(c, sm)
			if e != nil || !user.Valid {
				return echo.ErrUnauthorized
			}
			tenant := db.ParseTenant(common.ActorTenantID(c))
			if !tenant.Valid || common.DenyUnscopedLibrary(c) {
				return echo.ErrForbidden
			}
			if c.Request().Header.Get("Sec-Fetch-Site") == "cross-site" {
				return echo.ErrForbidden
			}
			c.Response().Header().Set("Cache-Control", "private, no-store")
			v, e := fn(c, creative.Service{DB: dbc, UserID: user, TenantID: tenant, Actor: stitch.Actor{Kind: "user", ID: user.String(), Name: name}, AllowVideo: func(id string) bool { return common.AllowVideo(c, plugin.ActionVideoRead, id) }})
			if c.Response().Committed {
				return e
			}
			if e != nil {
				status := 400
				if errors.Is(e, creative.ErrMissing) || errors.Is(e, stitch.ErrNotFound) {
					return c.JSON(404, map[string]string{"error": "Production, project or media unavailable"})
				}
				if errors.Is(e, creative.ErrConflict) || errors.Is(e, stitch.ErrConflict) || errors.Is(e, stitch.ErrIdempotency) {
					status = 409
				}
				var pe *os.PathError
				if errors.As(e, &pe) {
					return echo.NewHTTPError(500, "media storage unavailable")
				}
				if stitch.SafeClientMessage(e) == "" {
					return echo.NewHTTPError(500, "request unavailable")
				}
				return c.JSON(status, map[string]string{"error": e.Error()})
			}
			return c.JSON(200, v)
		}
	}
	root.GET("/branding", wrap(func(c echo.Context, s creative.Service) (any, error) {
		return nil, templates.BrandingLibrary(s.Actor.Name).Render(c.Request().Context(), c.Response())
	}))
	api.POST("/branding/search", wrap(func(c echo.Context, s creative.Service) (any, error) {
		var q creative.BrandingQuery
		if e := creativeBody(c, &q); e != nil {
			return nil, e
		}
		return s.SearchBranding(c.Request().Context(), q)
	}))
	api.POST("/branding/inspect", wrap(func(c echo.Context, s creative.Service) (any, error) {
		var in creative.BrandingSelection
		if e := creativeBody(c, &in); e != nil {
			return nil, e
		}
		return s.InspectBranding(c.Request().Context(), in)
	}))
	api.POST("/branding/apply", wrap(func(c echo.Context, s creative.Service) (any, error) {
		var in creative.BrandingApply
		if e := creativeBody(c, &in); e != nil {
			return nil, e
		}
		ctx := c.Request().Context()
		user, err := s.DB.Queries(ctx).SelectUserByID(ctx, s.UserID)
		if err != nil || user == nil || !user.Enabled {
			return nil, creative.ErrMissing
		}
		return s.ApplyBranding(ctx, in)
	}))
	api.GET("/branding/preview", wrap(func(c echo.Context, s creative.Service) (any, error) {
		ctx := c.Request().Context()
		v, err := strconv.ParseInt(c.QueryParam("version"), 10, 64)
		if err != nil {
			return nil, creative.ErrMissing
		}
		in := creative.BrandingSelection{AssetID: c.QueryParam("asset_id"), Version: v}
		part := c.QueryParam("part")
		if part == "cue" || part == "artwork" || part == "video" {
			path, e := s.BrandingFile(ctx, in, part)
			if e != nil {
				return nil, e
			}
			return serveCreativeMedia(c, path)
		}
		result, e := s.PreviewBranding(ctx, in, part)
		if e != nil {
			return nil, e
		}
		return nil, c.Blob(200, result.MIME, result.Media)
	}))
	root.POST("/creative/new", wrap(func(c echo.Context, s creative.Service) (any, error) {
		p, err := s.Apply(c.Request().Context(), "", creative.Change{
			Name: c.FormValue("name"), OperationKey: c.FormValue("key"), Summary: "Created production",
		})
		if err != nil {
			return nil, err
		}
		url := "/creative?project=" + p.ID
		if datastarRequest(c) {
			// NewSSE flushes headers on the underlying writer before its first event.
			stream := datastar.NewSSE(c.Response().Writer, c.Request())
			c.Response().Committed = true
			return nil, stream.Redirect(url)
		}
		return nil, c.Redirect(http.StatusSeeOther, url)
	}))
	api.GET("/creative/projects", wrap(func(c echo.Context, s creative.Service) (any, error) { return s.List(c.Request().Context()) }))
	api.GET("/creative/projects/:id", wrap(func(c echo.Context, s creative.Service) (any, error) {
		var rev int64
		if raw := c.QueryParam("revision"); raw != "" {
			var err error
			rev, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || rev < 0 {
				return nil, errors.New("invalid revision")
			}
		}
		if c.QueryParam("history") == "1" {
			return s.History(c.Request().Context(), c.Param("id"), rev)
		}
		return s.Read(c.Request().Context(), c.Param("id"), rev)
	}))
	api.POST("/creative/projects/:id", wrap(func(c echo.Context, s creative.Service) (any, error) {
		var change creative.Change
		if e := creativeBody(c, &change); e != nil {
			return nil, e
		}
		id := c.Param("id")
		if id == "new" {
			id = ""
		}
		return s.Apply(c.Request().Context(), id, change)
	}))
	api.POST("/creative/projects/:id/run/:action", wrap(func(c echo.Context, s creative.Service) (any, error) {
		var args map[string]any
		if e := creativeBody(c, &args); e != nil {
			return nil, e
		}
		return s.Run(c.Request().Context(), c.Param("id"), c.Param("action"), args, true)
	}))
	api.POST("/creative/upload", wrap(func(c echo.Context, s creative.Service) (any, error) {
		if c.Request().Header.Get("X-Creative-Upload") != "1" {
			return nil, errors.New("expected upload header")
		}
		blob, m, e := s.StoreMedia(c.Request().Context(), c.Request().Body, c.Request().Header.Get("Content-Type"))
		return map[string]string{"blob": blob, "mime": m}, e
	}))
	api.GET("/creative/media/:id", wrap(func(c echo.Context, s creative.Service) (any, error) {
		ctx := c.Request().Context()
		p, e := s.Read(ctx, c.QueryParam("project"), 0)
		if e != nil {
			return nil, e
		}
		path, e := s.Source(ctx, p, c.Param("id"))
		if e != nil {
			return nil, creative.ErrMissing
		}
		return serveCreativeMedia(c, path)
	}))
}

func serveCreativeMedia(c echo.Context, path string) (any, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, creative.ErrMissing
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() {
		return nil, creative.ErrMissing
	}
	c.Response().Header().Set("X-Content-Type-Options", "nosniff")
	c.Response().Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(c.Response(), c.Request(), info.Name(), info.ModTime(), f)
	return nil, nil
}
func creativeBody(c echo.Context, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, 12<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("one JSON object required")
	}
	return nil
}
