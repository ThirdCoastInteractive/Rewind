package content

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/catalog"
	"thirdcoast.systems/rewind/internal/channelid"
	"thirdcoast.systems/rewind/internal/creators"
	"thirdcoast.systems/rewind/internal/db"
)

// HandleChannelsPage serves the legacy /channels redirect to creator management.
func HandleChannelsPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		return c.Redirect(302, "/creators")
	}
}

// HandleIndexChannelCatalog starts or refreshes every catalog feed for a channel.
func HandleIndexChannelCatalog(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		var ch *db.Channel
		if rawID := strings.TrimSpace(c.FormValue("channel_id")); rawID != "" {
			var id pgtype.UUID
			if err := id.Scan(rawID); err != nil || !id.Valid {
				return echo.NewHTTPError(400, "invalid channel_id")
			}
			ch, err = q.GetChannel(ctx, id)
		} else {
			name := strings.TrimSpace(c.FormValue("uploader"))
			matches, lookupErr := creators.New(dbc).LookupChannelsByUploader(ctx, name)
			if lookupErr != nil || len(matches) != 1 {
				return c.Redirect(302, "/creators?q="+url.QueryEscape(name))
			}
			var id pgtype.UUID
			_ = id.Scan(matches[0].ID)
			ch, err = q.GetChannel(ctx, id)
		}
		if err != nil || ch == nil {
			return echo.NewHTTPError(404, "channel identity not found")
		}
		if catalog.SkipPlatform(ch.Platform) {
			return c.Redirect(302, "/creators/channels/"+ch.ID.String())
		}
		refresh := c.FormValue("refresh") == "true"
		if _, err := catalog.IndexChannel(ctx, q, ch, userID, refresh); err != nil {
			slog.Error("failed to create channel catalog crawls", "error", err, "channel_id", ch.ID)
			return echo.NewHTTPError(500, "could not start catalog")
		}
		return c.Redirect(302, "/creators/channels/"+ch.ID.String())
	}
}

// HandleCatalogCrawlControl pauses, resumes, cancels, or retries a crawl.
func HandleCatalogCrawlControl(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		status := map[string]string{"pause": "paused", "resume": "queued", "cancel": "cancelled", "retry": "queued"}[c.Param("action")]
		if status == "" {
			return echo.NewHTTPError(400, "unknown catalog action")
		}
		if err := dbc.Queries(c.Request().Context()).SetCatalogCrawlStatus(c.Request().Context(), &db.SetCatalogCrawlStatusParams{ID: id, Status: status, LastError: ""}); err != nil {
			return err
		}
		return c.Redirect(302, c.Request().Referer())
	}
}

// HandleChannelViewPage serves GET /channels/view?name=<uploader>, showing one
// channel's stats and its archived videos.
func HandleChannelViewPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		name := strings.TrimSpace(c.QueryParam("name"))
		if name == "" {
			return c.Redirect(302, "/creators")
		}
		ctx := c.Request().Context()
		matches, err := creators.New(dbc).LookupChannelsByUploader(ctx, name)
		if err != nil {
			slog.Error("legacy channel lookup failed", "error", err, "uploader", name)
			return c.Redirect(302, "/creators?q="+url.QueryEscape(name))
		}
		if len(matches) != 1 {
			return c.Redirect(302, "/creators?q="+url.QueryEscape(name))
		}
		return c.Redirect(302, "/creators/channels/"+matches[0].ID)
	}
}

// HandleChannelUUIDViewPage renders one channel identity and only its UUID-linked videos.
func HandleChannelUUIDViewPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		ctx := c.Request().Context()
		serviceChannel, err := creators.New(dbc).ChannelByID(ctx, id.String())
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		channel, err := dbc.Queries(ctx).GetChannel(ctx, id)
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		params := &db.ListVideosByChannelIDParams{ChannelRowID: id, PageLimit: 60}
		tenantProbe := &db.ListVideosPaginatedParams{}
		common.WithActorTenant(c, tenantProbe)
		params.TenantID = tenantProbe.TenantID
		rows, err := dbc.Queries(ctx).ListVideosByChannelID(ctx, params)
		if err != nil {
			slog.Error("list channel videos", "error", err, "channel_id", id)
			rows = nil
		}
		videos := channelVideoCardsByID(rows)
		var edges []*db.ListChannelEdgesForChannelRow
		if found, edgeErr := dbc.Queries(ctx).ListChannelEdgesForChannel(ctx, id); edgeErr == nil {
			edges = found
		}
		crawls, _ := dbc.Queries(ctx).ListCatalogCrawlsForChannel(ctx, id)
		vaultPages, _ := wikiStore(dbc).PagesForChannel(ctx, id)
		vaultPages = decorateWikiPages(vaultPages, wikiClipLookup(ctx, dbc))
		protected, _ := dbc.Queries(ctx).GetChannelProtectionByID(ctx, id)
		return templates.ChannelIdentityView(channel, serviceChannel, videos, edges, crawls, vaultPages, protected, username).Render(ctx, c.Response())
	}
}

func channelVideoCardsByID(rows []*db.ListVideosByChannelIDRow) []*db.ListVideosPaginatedRow {
	if len(rows) == 0 {
		return nil
	}
	out := make([]*db.ListVideosPaginatedRow, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, &db.ListVideosPaginatedRow{ID: row.ID, CreatedAt: row.CreatedAt, Title: row.Title, Uploader: row.Uploader, Media: row.Media, Format: row.Format, UploadDate: row.UploadDate, DurationSeconds: row.DurationSeconds, ViewCount: row.ViewCount, LikeCount: row.LikeCount, CommentCount: row.CommentCount, ThumbGradientStart: row.ThumbGradientStart, ThumbGradientEnd: row.ThumbGradientEnd, ThumbGradientAngle: row.ThumbGradientAngle, ClipCount: row.ClipCount, MarkerCount: row.MarkerCount, ArchivedByUsername: row.ArchivedByUsername})
	}
	return out
}

// HandleIndexChannelMetadata serves POST /channels/view/index-metadata.
// It enqueues a metadata-catalog job for the channel URL so descriptions can
// be indexed without downloading media.
func HandleIndexChannelMetadata(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userUUID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}

		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		var channel *db.Channel
		if rawID := strings.TrimSpace(c.FormValue("channel_id")); rawID != "" {
			var id pgtype.UUID
			if err := id.Scan(rawID); err != nil || !id.Valid {
				return echo.NewHTTPError(400, "invalid channel_id")
			}
			channel, err = q.GetChannel(ctx, id)
		} else {
			name := strings.TrimSpace(c.FormValue("uploader"))
			matches, lookupErr := creators.New(dbc).LookupChannelsByUploader(ctx, name)
			if lookupErr != nil || len(matches) != 1 {
				return c.Redirect(302, "/creators?q="+url.QueryEscape(name))
			}
			var id pgtype.UUID
			_ = id.Scan(matches[0].ID)
			channel, err = q.GetChannel(ctx, id)
		}
		if err != nil || channel == nil {
			return c.Redirect(302, "/creators")
		}
		channelURL := strings.TrimSpace(channel.CanonicalURL)
		if channelURL == "" {
			return c.Redirect(302, "/creators/channels/"+channel.ID.String())
		}

		job, err := q.EnqueueMetadataCatalogJob(ctx, &db.EnqueueMetadataCatalogJobParams{
			URL:        channelURL,
			ArchivedBy: userUUID,
		})
		if err != nil {
			slog.Error("failed to enqueue metadata catalog", "error", err, "uploader", channel.Uploader, "url", channelURL)
			return c.Redirect(302, "/jobs")
		}

		slog.Info("enqueued metadata catalog", "job_id", job.ID, "uploader", channel.Uploader, "url", channelURL)
		return c.Redirect(302, "/jobs/"+job.ID.String())
	}
}

func channelVideoCards(rows []*db.ListVideosByUploaderRow) []*db.ListVideosPaginatedRow {
	if len(rows) == 0 {
		return nil
	}
	out := make([]*db.ListVideosPaginatedRow, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, &db.ListVideosPaginatedRow{
			ID:                 row.ID,
			CreatedAt:          row.CreatedAt,
			Title:              row.Title,
			Uploader:           row.Uploader,
			Media:              row.Media,
			Format:             row.Format,
			UploadDate:         row.UploadDate,
			DurationSeconds:    row.DurationSeconds,
			ViewCount:          row.ViewCount,
			LikeCount:          row.LikeCount,
			CommentCount:       row.CommentCount,
			ThumbGradientStart: row.ThumbGradientStart,
			ThumbGradientEnd:   row.ThumbGradientEnd,
			ThumbGradientAngle: row.ThumbGradientAngle,
			ClipCount:          row.ClipCount,
			MarkerCount:        row.MarkerCount,
			ArchivedByUsername: row.ArchivedByUsername,
		})
	}
	return out
}

func lookupChannelByURL(ctx context.Context, q analyzerChannelReader, overview *db.GetChannelOverviewRow) *db.Channel {
	if overview == nil {
		return nil
	}
	for _, raw := range []string{overview.ChannelURL, overview.UploaderURL} {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		id := channelid.FromURL(raw)
		if id.Key == "" || id.Key == "unknown" {
			continue
		}
		ch, err := q.GetChannelByIdentity(ctx, &db.GetChannelByIdentityParams{
			Platform:    id.Platform,
			IdentityKey: id.Key,
		})
		if err == nil && ch != nil {
			return ch
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			slog.Error("channel identity lookup failed", "error", err, "url", raw)
		}
	}
	return nil
}
