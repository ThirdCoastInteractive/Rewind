package thumbnail_api

import (
	"bytes"
	"context"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/mcp"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type frameHandler struct {
	sm *auth.SessionManager
	db *db.DatabaseConnection
}

// RegisterFrames installs H-0 synchronous, authenticated source-frame routes.
// These handlers delegate all decoding and caching to the shared frames service.
func RegisterFrames(e *echo.Echo, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	h := &frameHandler{sm: sm, db: dbc}
	e.GET("/frames/project/:id", h.project)
	e.GET("/frames/:video", h.video)
}

type framePrincipal struct {
	user pgtype.UUID
	ctx  context.Context
	bot  bool
}

func (h *frameHandler) principal(c echo.Context) (framePrincipal, error) {
	ctx := c.Request().Context()
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.Request().Header.Get("Authorization"))), "bearer ") {
		token, err := mcp.Authenticate(ctx, h.db, c.Request().Header.Get("Authorization"))
		if err != nil {
			return framePrincipal{}, echo.NewHTTPError(http.StatusUnauthorized, "invalid bearer token")
		}
		if !hasScope(token.Scopes, "mcp:read") {
			return framePrincipal{}, echo.NewHTTPError(http.StatusForbidden, "token requires mcp:read")
		}
		var tenant string
		if authn := plugin.Auth(); authn != nil {
			resolver, ok := authn.(interface {
				WorkspaceForUser(context.Context, string) (string, error)
			})
			if ok {
				tenant, err = resolver.WorkspaceForUser(ctx, token.UserID.String())
				if err != nil {
					return framePrincipal{}, echo.NewHTTPError(http.StatusForbidden, "workspace unavailable")
				}
			}
		}
		if plugin.LiveIngest() != nil {
			if strings.TrimSpace(tenant) == "" {
				return framePrincipal{}, echo.NewHTTPError(http.StatusForbidden, "workspace required")
			}
			ctx = plugin.WithTenantScope(ctx, tenant, true)
		}
		c.SetRequest(c.Request().WithContext(ctx))
		return framePrincipal{user: token.UserID, ctx: ctx, bot: true}, nil
	}
	user, _, err := common.RequireSessionUser(c, h.sm)
	if err != nil {
		return framePrincipal{}, err
	}
	if actor := common.ActorFrom(c); actor != nil && actor.TenantID != "" {
		ctx = plugin.WithTenantScope(ctx, actor.TenantID, true)
	}
	c.SetRequest(c.Request().WithContext(ctx))
	return framePrincipal{user: user, ctx: ctx}, nil
}

func hasScope(scopes []string, required string) bool {
	for _, s := range scopes {
		if s == required {
			return true
		}
	}
	return false
}

func (h *frameHandler) video(c echo.Context) error {
	if c.QueryParam("exp") != "" || c.QueryParam("sig") != "" {
		return h.signedVideo(c)
	}
	p, err := h.principal(c)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "video")
	if err != nil {
		return err
	}
	if !p.bot {
		if _, err = common.RequireVideo(c, h.db.Queries(p.ctx), id, plugin.ActionVideoRead); err != nil {
			return err
		}
	} else if _, err = tenantVideo(p.ctx, h.db, id); err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "video not found")
	}
	asset, err := videoAsset(p.ctx, h.db, id)
	if err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "video not found")
	}
	at, err := queryTime(c)
	if err != nil {
		return err
	}
	return h.writeFrame(c, asset, at)
}

func (h *frameHandler) signedVideo(c echo.Context) error {
	idText := strings.TrimSpace(c.Param("video"))
	if !mcp.ValidFrameSignature(idText, c.QueryParam("t"), c.QueryParam("w"), c.QueryParam("fmt"), c.QueryParam("exp"), c.QueryParam("sig"), time.Now()) {
		return echo.NewHTTPError(http.StatusUnauthorized, "invalid frame capability")
	}
	id, err := common.ParseUUID(idText)
	if err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "video not found")
	}
	asset, err := videoAsset(c.Request().Context(), h.db, id)
	if err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "video not found")
	}
	at, err := queryTime(c)
	if err != nil {
		return err
	}
	return h.writeFrame(c, asset, at)
}

func (h *frameHandler) project(c echo.Context) error {
	p, err := h.principal(c)
	if err != nil {
		return err
	}
	project, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return err
	}
	timelineTime, err := queryTime(c)
	if err != nil {
		return err
	}
	snapshot, err := stitch.NewStore(h.db).ReadSnapshot(p.ctx, p.user, project)
	if err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "project not found")
	}
	timelineUS := int64(timelineTime * 1_000_000)
	if rawRev := c.QueryParam("rev"); rawRev != "" {
		rev, e := strconv.ParseInt(rawRev, 10, 64)
		if e != nil || rev <= 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid project revision")
		}
		if rev != snapshot.Revision {
			return echo.NewHTTPError(http.StatusConflict, "project revision changed")
		}
	}
	for _, segment := range snapshot.Document.Segments {
		if segment.Type != "video" && segment.Type != "clip" {
			continue
		}
		if timelineUS < segment.StartUS || timelineUS >= segment.StartUS+segment.DurationUS {
			continue
		}
		videoID, e := common.ParseUUID(segment.VideoID)
		if e != nil {
			return echo.NewHTTPError(http.StatusNotFound, "source frame not found")
		}
		if !p.bot {
			if _, e = common.RequireVideo(c, h.db.Queries(p.ctx), videoID, plugin.ActionVideoRead); e != nil {
				return e
			}
		} else if _, e = tenantVideo(p.ctx, h.db, videoID); e != nil {
			return echo.NewHTTPError(http.StatusNotFound, "source frame not found")
		}
		asset, e := videoAsset(p.ctx, h.db, videoID)
		if e != nil {
			return echo.NewHTTPError(http.StatusNotFound, "source frame not found")
		}
		sourceTime := float64(segment.SourceInUS+timelineUS-segment.StartUS) / 1_000_000
		return h.writeFrame(c, asset, sourceTime)
	}
	return echo.NewHTTPError(http.StatusNotFound, "no source frame at project time")
}

func queryTime(c echo.Context) (float64, error) {
	t, err := strconv.ParseFloat(c.QueryParam("t"), 64)
	if err != nil || math.IsNaN(t) || math.IsInf(t, 0) || t < 0 {
		return 0, echo.NewHTTPError(http.StatusBadRequest, "invalid timestamp")
	}
	return t, nil
}

func tenantVideo(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) (*db.Video, error) {
	if raw, scoped := plugin.TenantScope(ctx); scoped {
		tenant := db.ParseTenant(raw)
		if !tenant.Valid {
			return nil, echo.NewHTTPError(http.StatusNotFound, "video not found")
		}
		return dbc.Queries(ctx).GetTenantVideoByID(ctx, &db.GetTenantVideoByIDParams{ID: id, TenantID: tenant})
	}
	return dbc.Queries(ctx).GetVideoByID(ctx, id)
}

func videoAsset(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) (frames.Asset, error) {
	v, err := tenantVideo(ctx, dbc, id)
	if err != nil || v == nil {
		return frames.Asset{}, echo.NewHTTPError(http.StatusNotFound, "video not found")
	}
	path := ""
	if v.VideoPath != nil {
		path = *v.VideoPath
	}
	duration := 0.0
	if v.DurationSeconds != nil {
		duration = float64(*v.DurationSeconds)
	}
	return frames.Resolve(id.String(), path, duration)
}

func (h *frameHandler) writeFrame(c echo.Context, asset frames.Asset, timestamp float64) error {
	width := 960
	if raw := c.QueryParam("w"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 1920 {
			return echo.NewHTTPError(http.StatusBadRequest, "w must be 1..1920")
		}
		width = parsed
	}
	format := strings.ToLower(c.QueryParam("fmt"))
	if format == "" {
		format = "jpg"
	}
	if format != "jpg" && format != "png" {
		return echo.NewHTTPError(http.StatusBadRequest, "fmt must be jpg or png")
	}
	result, err := frames.Default.Get(c.Request().Context(), asset, []float64{timestamp}, "detail", width)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	if len(result) == 0 || result[0].Error != "" {
		if len(result) > 0 {
			return echo.NewHTTPError(http.StatusNotFound, result[0].Error)
		}
		return echo.NewHTTPError(http.StatusNotFound, "frame unavailable")
	}
	c.Response().Header().Set("Cache-Control", "private, max-age=60")
	if format == "jpg" {
		return c.Blob(http.StatusOK, "image/jpeg", result[0].JPEG)
	}
	img, err := jpeg.Decode(bytes.NewReader(result[0].JPEG))
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "cannot encode frame as png")
	}
	var out bytes.Buffer
	if err = png.Encode(&out, img); err != nil {
		return err
	}
	return c.Blob(http.StatusOK, "image/png", out.Bytes())
}
