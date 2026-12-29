// package video_api provides video-related API handlers.
package video_api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/search"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

var videoSearchTracer = otel.Tracer("thirdcoast.systems/rewind/video_search")

// videosListSignals is the DataStar/query shape for the library grid.
type videosListSignals struct {
	Scope            string `json:"scope"`
	ScopeChosen      bool   `json:"scopeChosen"`
	mineUserID       pgtype.UUID
	libraryUserID    pgtype.UUID
	AssetFilters     map[string]bool `json:"assetFilters"`
	RequiredAssets   []string        `json:"requiredAssets"`
	Query            string          `json:"q"`
	SearchIn         string          `json:"searchIn"`
	Sort             string          `json:"sort"`
	Duration         string          `json:"duration"`
	Uploader         string          `json:"uploader"`
	UploaderExcluded bool            `json:"uploaderExcluded"`
	CreatorID        string          `json:"creatorId"`
	ChannelID        string          `json:"channelId"`
	Tags             []string        `json:"tags"`
	TagsText         string          `json:"tagsText"`
	TagIDs           []string        `json:"tagIds"`
	DateType         *string         `json:"dateType"`
	DateFrom         *string         `json:"dateFrom"`
	DateTo           *string         `json:"dateTo"`
	HasClips         bool            `json:"hasClips"`
	HasMarkers       bool            `json:"hasMarkers"`
	ReadyToClip      bool            `json:"readyToClip"`
	Page             int             `json:"page"`
	PageSize         int             `json:"pageSize"`
}

// HandleIndex returns a filtered/paginated list of videos.
func HandleIndex(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		signals, err := loadVideosListSignals(c, sm, dbc)
		if signals == nil || err != nil {
			return err
		}
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return patchVideosList(c, dbc, sse, signals)
	}
}

// HandleCatalog returns metadata-only suggestions for the current library search.
// This is a separate request so the video grid can finish while catalog SQL runs.
// The request context cancels that query when the client aborts.
func HandleCatalog(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		signals, err := loadVideosListSignals(c, sm, dbc)
		if signals == nil || err != nil {
			return err
		}
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if signals.Scope != "all" || signals.SearchIn != "library" || dbParamsTenantIsLive(c) {
			return sse.PatchElementTempl(templates.CatalogCandidates(nil))
		}
		libraryQuery := search.ParseLibrary(strings.TrimSpace(signals.Query))
		return patchCatalog(c.Request().Context(), dbc, sse, libraryQuery.General.TSQuery, len(libraryQuery.Fields), libraryRequiredAssets(signals), parseOptionalUUID(signals.CreatorID), parseOptionalUUID(signals.ChannelID))
	}
}

func loadVideosListSignals(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection) (*videosListSignals, error) {
	userID, _, err := sm.GetSession(c.Request())
	if err != nil {
		return nil, c.String(401, "unauthorized")
	}
	if common.DenyUnscopedLibrary(c) {
		return nil, c.String(403, "forbidden")
	}

	signals := &videosListSignals{}
	readErr := datastar.ReadSignals(c.Request(), signals)
	if readErr != nil {
		signals.Scope = c.QueryParam("scope")
		// Fallback to query params for initial load
		signals.Query = strings.TrimSpace(c.QueryParam("q"))
		signals.Sort = c.QueryParam("sort")
		signals.Duration = c.QueryParam("duration")
		signals.Uploader = c.QueryParam("uploader")
		signals.UploaderExcluded = c.QueryParam("uploaderExcluded") == "true"
		signals.CreatorID = c.QueryParam("creator_id")
		signals.ChannelID = c.QueryParam("channel_id")
		signals.Tags = parseTagsString(c.QueryParam("tags"))
		signals.TagIDs = parseTagsString(c.QueryParam("tagIds"))
		if dt := c.QueryParam("dateType"); dt != "" {
			signals.DateType = &dt
		}
		if df := c.QueryParam("dateFrom"); df != "" {
			signals.DateFrom = &df
		}
		if dto := c.QueryParam("dateTo"); dto != "" {
			signals.DateTo = &dto
		}
		signals.RequiredAssets = parseTagsString(c.QueryParam("requiredAssets"))
		if signals.AssetFilters == nil {
			signals.AssetFilters = map[string]bool{}
		}
		for _, name := range signals.RequiredAssets {
			signals.AssetFilters[name] = true
		}
		signals.HasClips = c.QueryParam("hasClips") == "true"
		signals.HasMarkers = c.QueryParam("hasMarkers") == "true"
		signals.ReadyToClip = c.QueryParam("readyToClip") == "true"
		if p, err := strconv.Atoi(c.QueryParam("page")); err == nil {
			signals.Page = p
		}
		if ps, err := strconv.Atoi(c.QueryParam("pageSize")); err == nil {
			signals.PageSize = ps
		}
	} else {
		signals.Tags = parseTagsString(signals.TagsText)
	}
	if scope := c.QueryParam("search_in"); signals.SearchIn == "" && scope != "" {
		signals.SearchIn = scope
	}
	signals.SearchIn = search.NormalizeLibrarySearchIn(signals.SearchIn)
	resolveVideosListScope(c, dbc, signals, userID)
	if err := applyLibraryScope(signals, userID, liveWorkspace(c)); err != nil {
		return nil, err
	}
	return signals, nil
}

func libraryRequiredAssets(signals *videosListSignals) []string {
	required := append([]string(nil), signals.RequiredAssets...)
	for _, asset := range []string{"context", "transcript", "thumbnail", "preview", "waveform", "seek"} {
		if signals.AssetFilters[asset] {
			required = append(required, asset)
		}
	}
	return required
}

// liveWorkspace is true for Rewind Live. Recordings there are the tenant
// library. The personal Mine list is an OSS save list.
func liveWorkspace(c echo.Context) bool {
	live, _ := c.Request().Context().Value(ctxkeys.LiveProduct).(bool)
	return live
}

// resolveVideosListScope applies a remembered scope, or Shared when Mine is empty
// and this user has never chosen. scopeChosen (or ?scope=) is an explicit choice
// and is the only signal that updates the saved preference.
func resolveVideosListScope(c echo.Context, dbc *db.DatabaseConnection, signals *videosListSignals, userID string) {
	if signals == nil {
		return
	}
	live := liveWorkspace(c)
	remembered := common.RememberedLibraryScope(c.Request().Context(), common.PrefVideosScope)
	explicit := ""
	chosen := signals.ScopeChosen
	if chosen {
		explicit = signals.Scope
	} else if _, ok := c.QueryParams()["scope"]; ok && strings.TrimSpace(c.QueryParam("scope")) != "" {
		explicit = c.QueryParam("scope")
		chosen = true
	}
	if chosen {
		mineEmpty := false
		if !live && common.NormalizeLibraryScope(explicit) == "" && remembered == "" {
			mineEmpty = common.MineVideosEmpty(c.Request().Context(), dbc, userID)
		}
		scope, persist := common.ResolveLibraryScope(explicit, remembered, mineEmpty, live)
		signals.Scope = scope
		if persist && dbc != nil {
			var id pgtype.UUID
			if id.Scan(userID) == nil {
				if err := common.SaveLibraryScope(c.Request().Context(), dbc.Queries(c.Request().Context()), id, common.PrefVideosScope, scope); err != nil {
					slog.Error("video library scope was not saved", "error", err)
				}
			}
		}
		return
	}
	if scope := common.NormalizeLibraryScope(signals.Scope); scope != "" {
		signals.Scope = scope
		return
	}
	mineEmpty := false
	if !live && remembered == "" {
		mineEmpty = common.MineVideosEmpty(c.Request().Context(), dbc, userID)
	}
	scope, _ := common.ResolveLibraryScope("", remembered, mineEmpty, live)
	signals.Scope = scope
}

// applyLibraryScope keeps OSS on Mine unless the request asks for the shared
// catalog. Live always lists the workspace, even when a client sends scope=mine.
// Callers resolve a blank scope before this; a blank left here is still Mine.
func applyLibraryScope(signals *videosListSignals, userID string, live bool) error {
	signals.libraryUserID = parseOptionalUUID(userID)
	if live {
		signals.Scope = "all"
		signals.mineUserID = pgtype.UUID{}
		return nil
	}
	if signals.Scope != "all" {
		signals.Scope = "mine"
		signals.mineUserID = parseOptionalUUID(userID)
		if !signals.mineUserID.Valid {
			return echo.NewHTTPError(401, "invalid user")
		}
	}
	return nil
}

// patchVideosList queries the library with the given signals and patches grid + pagination.
func patchVideosList(c echo.Context, dbc *db.DatabaseConnection, sse *datastar.ServerSentEventGenerator, signals *videosListSignals) error {
	params := DefaultVideosListParams()
	params.Query = strings.TrimSpace(signals.Query)
	if signals.Sort != "" {
		params.Sort = signals.Sort
	}
	params.Duration = signals.Duration
	params.Uploader = signals.Uploader
	if len(signals.Tags) > 0 {
		params.Tags = signals.Tags
	}
	if signals.DateType != nil {
		params.DateType = *signals.DateType
	}
	if signals.DateFrom != nil {
		params.DateFrom = *signals.DateFrom
	}
	if signals.DateTo != nil {
		params.DateTo = *signals.DateTo
	}
	params.HasClips = signals.HasClips
	params.HasMarkers = signals.HasMarkers
	if signals.Page > 0 {
		params.Page = signals.Page
	}
	if signals.PageSize > 0 {
		params.PageSize = signals.PageSize
	}
	params.Validate()
	requiredAssets := libraryRequiredAssets(signals)
	libraryQuery := search.ParseLibrary(params.Query)
	if hint := libraryQuery.InputHint(); hint != "" {
		if err := sse.PatchElementTempl(templates.VideosGrid(nil)); err != nil {
			return err
		}
		if err := sse.PatchElements(`<div id="videos-pagination"></div>`); err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]any{"searching": false, "videoSearchHint": hint, "videoResultCount": 0})
		return sse.PatchSignals(payload)
	}
	compiled := libraryQuery.General
	creatorID := parseOptionalUUID(signals.CreatorID)
	channelRowID := parseOptionalUUID(signals.ChannelID)
	if params.Query != "" && strings.TrimSpace(signals.Sort) == "" {
		// Default listing sort is newest; switch to relevance while a query is
		// active unless the user picked something else.
		params.Sort = "relevance"
	}

	ctx := c.Request().Context()
	if params.Query != "" {
		searchCtx, span := videoSearchTracer.Start(ctx, "video.library.search")
		ctx = searchCtx
		span.SetAttributes(attribute.String("search.source", signals.SearchIn))
		defer span.End()
		_ = common.WriteSSEKeepalive(c)
	}
	showError := func(err error) error {
		if ctx.Err() != nil {
			return nil
		}
		span := trace.SpanFromContext(ctx)
		span.RecordError(err)
		span.SetStatus(codes.Error, "query failed")
		slog.Error("video search failed", "source", signals.SearchIn, "error", err)
		return sse.PatchSignals([]byte(`{"searching":false,"searchError":"Search couldn’t finish. Try again."}`))
	}
	// Prefetch shares the exact same authorization, filters and cache keys.
	// Never send a speculative result to the visible grid.
	prefetch := c.QueryParam("prefetch") == "1"
	streamed := false
	options := db.LibraryPageOptions{}
	if signals.ReadyToClip {
		requiredAssets = withReadyClipAssets(requiredAssets)
		options.Ready = readyClipMatches
		options.ReadyLimit = readyClipScanCap
	}
	if !prefetch && c.QueryParam("progressive") == "1" {
		options.OnCards = func(rows []*db.ListVideosPaginatedRow) error {
			if err := sse.PatchElementTempl(templates.VideoSearchGrid(rows, compiled)); err != nil {
				return err
			}
			streamed = true
			return nil
		}
	}

	// If the current page is now empty after deletions, clamp to last page on a second fetch.
	fetch := func(page int) ([]*db.ListVideosPaginatedRow, components.Pagination, error) {
		p := params
		p.Page = page
		p.Validate()
		dbParams := newLibraryListParams(c, p, signals, libraryQuery, compiled, requiredAssets, creatorID, channelRowID)
		rows, err := dbc.LibraryPage(ctx, dbParams, options)
		if err != nil {
			return nil, components.Pagination{}, fmt.Errorf("list videos: %w", err)
		}
		return rows, paginationFor(rows, p.Page, p.PageSize), nil
	}

	page := params.Page
	rows, pagination, err := fetch(page)
	if err != nil {
		return showError(err)
	}
	if prefetch {
		return nil
	}
	rows, pagination, err = recoverEmptyVideoPage(page, rows, pagination, func(page int) ([]*db.ListVideosPaginatedRow, components.Pagination, error) {
		options.OnCards = nil
		return fetch(page)
	})
	if err != nil {
		return showError(err)
	}

	if streamed {
		if err := sse.PatchElementTempl(templates.VideoTranscriptExcerpts(rows, compiled)); err != nil {
			return err
		}
	} else if err := sse.PatchElementTempl(templates.VideoSearchGrid(rows, compiled)); err != nil {
		slog.Error("failed to send videos grid SSE patch", "error", err)
		return err
	}
	if err := sse.PatchElementTempl(components.PaginationControls(pagination)); err != nil {
		slog.Error("failed to send pagination SSE patch", "error", err)
		return err
	}
	return patchSearchSettled(sse, pagination, params.Page)
}

// An empty OFFSET result has no window total_count. Read page one to recover
// that count, then jump to the last page instead of scanning every stale page.
func recoverEmptyVideoPage(page int, rows []*db.ListVideosPaginatedRow, pagination components.Pagination, fetch func(int) ([]*db.ListVideosPaginatedRow, components.Pagination, error)) ([]*db.ListVideosPaginatedRow, components.Pagination, error) {
	if len(rows) != 0 || page <= 1 {
		return rows, pagination, nil
	}
	rows, pagination, err := fetch(1)
	if err != nil {
		return nil, components.Pagination{}, err
	}
	if len(rows) != 0 && pagination.TotalPages > 1 {
		return fetch(pagination.TotalPages)
	}
	return rows, pagination, nil
}

func dbParamsTenantIsLive(c echo.Context) bool {
	p := &db.ListVideosPaginatedParams{}
	common.WithActorTenant(c, p)
	return p.TenantID.Valid && p.TenantID != db.OSSTenant()
}

func newLibraryListParams(c echo.Context, p VideosListParams, signals *videosListSignals, libraryQuery search.LibraryQuery, compiled search.Result, requiredAssets []string, creatorID, channelRowID pgtype.UUID) *db.ListVideosPaginatedParams {
	dbParams := &db.ListVideosPaginatedParams{
		FieldClauses:     libraryQuery.FieldsJSON(),
		RequiredAssets:   requiredAssets,
		Query:            nullableString(compiled.Raw),
		Tsquery:          nullableString(compiled.TSQuery),
		SearchIn:         nullableString(search.NormalizeLibrarySearchIn(signals.SearchIn)),
		Uploader:         nullableString(p.Uploader),
		UploaderExcluded: nullableBool(signals.UploaderExcluded),
		ChannelID:        nil,
		CreatorID:        creatorID,
		ChannelRowID:     channelRowID,
		DurationFilter:   nullableString(p.Duration),
		Tags:             p.Tags,
		TagIds:           parseUUIDList(signals.TagIDs),
		DateType:         nullableString(p.DateType),
		DateFrom:         parseDate(p.DateFrom),
		DateTo:           parseDate(p.DateTo),
		HasClips:         nullableBool(p.HasClips),
		HasMarkers:       nullableBool(p.HasMarkers),
		SortOrder:        p.Sort,
		PageOffset:       p.Offset(),
		PageLimit:        int32(p.PageSize),
	}
	common.WithActorTenant(c, dbParams)
	if builtin.OSSGuards() && !dbParams.TenantID.Valid {
		dbParams.TenantID = db.OSSTenant()
	}
	dbParams.MineUserID = signals.mineUserID
	dbParams.LibraryUserID = signals.libraryUserID
	return dbParams
}

func parseOptionalUUID(raw string) pgtype.UUID {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return pgtype.UUID{}
	}
	var id pgtype.UUID
	if err := id.Scan(raw); err != nil || !id.Valid {
		return pgtype.UUID{}
	}
	return id
}

// parseUUIDList parses tag id strings into a UUID slice for the tag filter,
// returning nil (→ NULL filter, i.e. no tag filtering) when none are valid.
func parseUUIDList(ids []string) []pgtype.UUID {
	out := make([]pgtype.UUID, 0, len(ids))
	for _, s := range ids {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if g, err := uuid.Parse(s); err == nil {
			out = append(out, pgtype.UUID{Bytes: [16]byte(g), Valid: true})
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
