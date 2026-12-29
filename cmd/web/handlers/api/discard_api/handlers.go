package discard_api

import (
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
	"thirdcoast.systems/rewind/internal/discarditem"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Register exposes authenticated human controls for durable discards.
func Register(e *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	e.GET("/discards/:source", list(sm, dbc))
	e.POST("/discards", create(sm, dbc))
	e.POST("/discards/:id/restore", restore(sm, dbc))
}

func list(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		source, err := common.RequireUUIDParam(c, "source")
		if err != nil {
			return err
		}
		if _, err = common.RequireVideo(c, dbc.Queries(c.Request().Context()), source, plugin.ActionVideoRead); err != nil {
			return err
		}
		records, err := discard.New(dbc.Pool).List(c.Request().Context(), user.String(), pgUUID(source))
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "failed to list discards")
		}
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.PatchElementTempl(templates.DiscardPanel(source.String(), records))
	}
}

func create(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		itemType := c.FormValue("item_type")
		itemIdentity := strings.TrimSpace(c.FormValue("item_identity"))
		reason := strings.TrimSpace(c.FormValue("reason"))
		if reason == "" {
			return echo.NewHTTPError(http.StatusBadRequest, "reason is required")
		}
		if itemType == "moment" && itemIdentity == "" {
			itemIdentity = uuid.NewString()
		}
		if itemIdentity == "" {
			return echo.NewHTTPError(http.StatusBadRequest, "item identity is required")
		}
		tx, err := dbc.Begin(c.Request().Context())
		if err != nil {
			return err
		}
		defer tx.Rollback(c.Request().Context())
		var resolved []discarditem.Resolved
		if itemType == "moment" {
			source, parseErr := common.ParseUUID(c.FormValue("source_video_id"))
			if parseErr != nil {
				return echo.NewHTTPError(http.StatusBadRequest, "invalid source video")
			}
			startSeconds, parseErr := strconv.ParseFloat(c.FormValue("start_seconds"), 64)
			if parseErr != nil {
				return echo.NewHTTPError(http.StatusBadRequest, "invalid start seconds")
			}
			endSeconds, parseErr := strconv.ParseFloat(c.FormValue("end_seconds"), 64)
			if parseErr != nil {
				return echo.NewHTTPError(http.StatusBadRequest, "invalid end seconds")
			}
			if math.IsNaN(startSeconds) || math.IsInf(startSeconds, 0) || math.IsNaN(endSeconds) || math.IsInf(endSeconds, 0) || startSeconds < 0 || endSeconds <= startSeconds {
				return echo.NewHTTPError(http.StatusBadRequest, "moment end must be after start")
			}
			startUS, endUS := int64(startSeconds*1_000_000), int64(endSeconds*1_000_000)
			resolved = []discarditem.Resolved{{ItemIdentity: itemIdentity, OwnerID: user.String(), SourceVideoID: pgUUID(source), StartUS: startUS, EndUS: endUS}}
		} else {
			resolved, err = discarditem.ResolveStoredTx(c.Request().Context(), tx, dbc, user, itemType, itemIdentity)
			if err != nil {
				return echo.NewHTTPError(http.StatusBadRequest, err.Error())
			}
		}
		if len(resolved) == 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "discard item has no source video range")
		}
		service := discard.New(dbc.Pool)
		sources := make([]uuid.UUID, 0, len(resolved))
		for _, entry := range resolved {
			sources = append(sources, entry.SourceVideoID)
		}
		if err := service.LockSources(c.Request().Context(), tx, sources); err != nil {
			return err
		}
		for _, entry := range resolved {
			source := pgtype.UUID{Bytes: entry.SourceVideoID, Valid: true}
			if _, accessErr := common.RequireVideo(c, db.New(tx), source, plugin.ActionVideoWrite); accessErr != nil {
				return accessErr
			}
			item := discard.Item{Type: itemType, ItemIdentity: entry.ItemIdentity, SourceVideoID: entry.SourceVideoID, StartUS: entry.StartUS, EndUS: entry.EndUS, LayoutIdentity: entry.LayoutIdentity, Reason: reason, OwnerID: entry.OwnerID, AuthorID: user.String(), AuthorName: username, AuthorKind: discard.Human}
			if _, createErr := service.Create(c.Request().Context(), tx, item); createErr != nil {
				return echo.NewHTTPError(http.StatusBadRequest, createErr.Error())
			}
		}
		if err := tx.Commit(c.Request().Context()); err != nil {
			return err
		}
		source := pgtype.UUID{Bytes: resolved[0].SourceVideoID, Valid: true}
		if strings.Contains(c.Request().Header.Get("Accept"), "text/event-stream") {
			manageAll := sm.GetAccessLevel(c.Request()) == auth.AccessAdmin || common.LiveWorkspaceWrite()
			return patchSource(c, dbc, user, manageAll, resolved[0].OwnerID, source, itemType, itemIdentity)
		}
		if itemType == "segment" || itemType == "layout" {
			projectID := strings.SplitN(itemIdentity, "#", 2)[0]
			return c.Redirect(http.StatusSeeOther, "/stitch/projects/"+projectID)
		}
		if itemType == "project" {
			return c.Redirect(http.StatusSeeOther, "/stitch/projects/"+itemIdentity)
		}
		return c.Redirect(http.StatusSeeOther, "/videos/"+source.String()+"/cut")
	}
}

func restore(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ownerID := user.String()
		if raw := strings.TrimSpace(c.FormValue("owner_id")); raw != "" {
			ownerID = raw
		}
		ownerUUID, err := common.ParseUUID(ownerID)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid discard owner")
		}
		service := discard.New(dbc.Pool)
		record, err := service.Get(c.Request().Context(), ownerID, uuid.UUID(id.Bytes))
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "discard not found")
		}
		source := pgtype.UUID{Bytes: record.SourceVideoID, Valid: true}
		if _, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), source, plugin.ActionVideoWrite); err != nil {
			return err
		}
		if record.Type == "segment" || record.Type == "layout" || record.Type == "project" {
			projectID := record.ItemIdentity
			if record.Type != "project" || strings.Contains(projectID, "#") {
				projectID = strings.SplitN(projectID, "#", 2)[0]
			}
			parsed, parseErr := uuid.Parse(projectID)
			if parseErr != nil {
				return echo.NewHTTPError(http.StatusForbidden, "project access denied")
			}
			resolvedOwner, ownerErr := stitch.NewStore(dbc).ResolveOwner(c.Request().Context(), user, pgtype.UUID{Bytes: parsed, Valid: true})
			if ownerErr != nil || resolvedOwner != ownerUUID {
				return echo.NewHTTPError(http.StatusForbidden, "project access denied")
			}
		} else if ownerUUID != user {
			return echo.NewHTTPError(http.StatusForbidden, "discard belongs to another owner")
		}
		tx, err := dbc.Begin(c.Request().Context())
		if err != nil {
			return err
		}
		defer tx.Rollback(c.Request().Context())
		if err := service.Restore(c.Request().Context(), tx, uuid.UUID(id.Bytes), ownerID, discard.Author{ID: user.String(), Name: username, Kind: discard.Human}); err != nil {
			return echo.NewHTTPError(http.StatusForbidden, err.Error())
		}
		if err := tx.Commit(c.Request().Context()); err != nil {
			return err
		}
		if strings.Contains(c.Request().Header.Get("Accept"), "text/event-stream") {
			manageAll := sm.GetAccessLevel(c.Request()) == auth.AccessAdmin || common.LiveWorkspaceWrite()
			return patchSource(c, dbc, user, manageAll, record.OwnerID, pgtype.UUID{Bytes: record.SourceVideoID, Valid: true}, record.Type, record.ItemIdentity)
		}
		if ref := c.Request().Referer(); ref != "" {
			if parsed, parseErr := url.ParseRequestURI(ref); parseErr == nil && strings.HasPrefix(parsed.Path, "/") && !strings.HasPrefix(parsed.Path, "//") {
				return c.Redirect(http.StatusSeeOther, parsed.RequestURI())
			}
		}
		return c.Redirect(http.StatusSeeOther, "/stitch")
	}
}

func patchSource(c echo.Context, dbc *db.DatabaseConnection, user pgtype.UUID, manageAll bool, ownerScope string, source pgtype.UUID, itemType, itemIdentity string) error {
	ctx := c.Request().Context()
	records, err := discard.New(dbc.Pool).List(ctx, ownerScope, pgUUID(source))
	if err != nil {
		return err
	}
	var snapshot *stitch.Snapshot
	projectID := ""
	if itemType == "segment" || itemType == "layout" || itemType == "project" {
		projectID = strings.SplitN(itemIdentity, "#", 2)[0]
		parsed, parseErr := uuid.Parse(projectID)
		if parseErr == nil {
			loaded, getErr := stitch.NewStore(dbc).Get(ctx, user, pgtype.UUID{Bytes: parsed, Valid: true})
			if getErr != nil {
				return echo.NewHTTPError(http.StatusInternalServerError, "failed to reload Stitch project for discard update: "+getErr.Error())
			}
			snapshot = &loaded
			sources, sourceErr := discarditem.SourceIDs(ctx, dbc, loaded.Document)
			if sourceErr != nil {
				return echo.NewHTTPError(http.StatusInternalServerError, "failed to resolve Stitch source videos: "+sourceErr.Error())
			}
			many, listErr := discard.New(dbc.Pool).ListMany(ctx, ownerScope, sources)
			if listErr != nil {
				return echo.NewHTTPError(http.StatusInternalServerError, "failed to reload Stitch discards: "+listErr.Error())
			}
			ctx = templates.WithDiscardRecords(ctx, many)
		} else {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid Stitch project identity")
		}
	}
	if strings.Contains(c.Request().Referer(), "/cut") {
		ctx = components.WithClipDiscards(ctx, records)
		ctx = components.WithClipViewer(ctx, user, manageAll)
	}
	c.SetRequest(c.Request().WithContext(ctx))
	common.SetSSEHeaders(c)
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if !strings.Contains(c.Request().Referer(), "/stitch/projects/") {
		if err := sse.PatchElementTempl(templates.DiscardPanel(source.String(), records), datastar.WithSelectorID("discard-panel-"+source.String())); err != nil {
			return err
		}
	}
	if strings.Contains(c.Request().Referer(), "/cut") {
		clips, err := dbc.Queries(ctx).ListClipsByVideo(ctx, source)
		if err != nil {
			return err
		}
		if err := sse.PatchElementTempl(components.ClipList(clips, "cut"), datastar.WithSelector("[data-clip-list]")); err != nil {
			return err
		}
	}
	if snapshot != nil {
		if err := sse.PatchElementTempl(templates.StitchEditorSegments(projectID, snapshot.Revision, snapshot.Document, false), datastar.WithSelectorID("stitch-segment-list")); err != nil {
			return err
		}
	}
	return nil
}

func pgUUID(v pgtype.UUID) uuid.UUID { return uuid.UUID(v.Bytes) }
