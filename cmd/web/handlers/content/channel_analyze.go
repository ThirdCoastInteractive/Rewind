package content

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/analyzer"
	"thirdcoast.systems/rewind/internal/creators"
	"thirdcoast.systems/rewind/internal/db"
)

// analyzeRefreshCap is how many channels one Analyze click rebuilds before
// the rest stay dirty for the worker.
const analyzeRefreshCap = 12

// HandleChannelAnalyze serves POST /channels/view/analyze.
// Assigned channels refresh their creator's analysis. An unassigned channel
// refreshes by itself and remains unassigned.
func HandleChannelAnalyze(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		uploader := strings.TrimSpace(c.FormValue("uploader"))
		channelKey := strings.TrimSpace(c.FormValue("channel_id"))
		if uploader == "" && channelKey == "" {
			return c.Redirect(302, "/channels")
		}
		back := "/channels"
		if dbc == nil || dbc.Pool == nil {
			return c.Redirect(302, back)
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		ch, err := analyzeChannel(ctx, dbc, q, uploader, channelKey)
		if err != nil || ch == nil || !ch.ID.Valid {
			slog.Error("analyze channel lookup", "error", err, "uploader", uploader, "channel_id", channelKey)
			return c.Redirect(302, back)
		}
		if uploader == "" {
			uploader = strings.TrimSpace(ch.Uploader)
		}
		channels := []*db.Channel{ch}
		if ch.CreatorID.Valid {
			channels, err = q.ListChannelsByCreator(ctx, ch.CreatorID)
			if err != nil {
				slog.Error("analyze list creator channels", "error", err, "creator_id", ch.CreatorID.String())
				channels = []*db.Channel{ch}
			}
		}
		ids := analyzeOrder(ch.ID, channels)
		if err := q.MarkAnalyzerDirty(ctx, ids); err != nil && !db.IsUndefinedColumnErr(err) {
			slog.Error("analyze mark dirty", "error", err, "channel_id", ch.ID.String())
		}
		refresher := &analyzer.Refresher{DB: dbc.Pool}
		limit := len(ids)
		if limit > analyzeRefreshCap {
			limit = analyzeRefreshCap
		}
		var cleared []pgtype.UUID
		for _, id := range ids[:limit] {
			if err := refresher.RefreshChannel(ctx, id); err != nil {
				slog.Error("analyze refresh", "error", err, "channel_id", id.String())
				if db.IsUndefinedColumnErr(err) {
					break
				}
				continue
			}
			cleared = append(cleared, id)
		}
		if len(cleared) > 0 {
			if err := q.ClearAnalyzerDirty(ctx, cleared); err != nil && !db.IsUndefinedColumnErr(err) {
				slog.Error("analyze clear dirty", "error", err, "channel_id", ch.ID.String())
			}
		}
		dest := analyzeDestination(ch)
		if ch.CreatorID.Valid {
			if next := strings.TrimSpace(c.FormValue("next")); safeCreatorNext(next, ch.CreatorID.String()) {
				dest = next
			}
		}
		return c.Redirect(302, dest)
	}
}

func analyzeDestination(ch *db.Channel) string {
	if ch == nil || !ch.ID.Valid {
		return "/channels"
	}
	if ch.CreatorID.Valid {
		return "/creators/" + ch.CreatorID.String()
	}
	return "/creators/channels/" + ch.ID.String()
}

// safeCreatorNext allows Analyze to return to the creator page that asked
// for it. Anything other than that creator's path is ignored.
func safeCreatorNext(next, id string) bool {
	if id == "" || strings.Contains(next, "://") || strings.HasPrefix(next, "//") {
		return false
	}
	prefix := "/creators/" + id
	if next != prefix && !strings.HasPrefix(next, prefix+"?") {
		return false
	}
	return true
}

func analyzeChannel(ctx context.Context, dbc *db.DatabaseConnection, q *db.Queries, uploader, channelKey string) (*db.Channel, error) {
	if channelKey != "" {
		var id pgtype.UUID
		if err := id.Scan(channelKey); err != nil || !id.Valid {
			return nil, err
		}
		return q.GetChannel(ctx, id)
	}
	matches, err := creators.New(dbc).LookupChannelsByUploader(ctx, uploader)
	if err != nil {
		return nil, err
	}
	id, err := uniqueAnalyzeChannelID(matches)
	if err != nil {
		return nil, err
	}
	var channelID pgtype.UUID
	if err := channelID.Scan(id); err != nil || !channelID.Valid {
		return nil, errors.New("analyze channel has an invalid id")
	}
	return q.GetChannel(ctx, channelID)
}

func uniqueAnalyzeChannelID(matches []creators.Channel) (string, error) {
	if len(matches) != 1 || strings.TrimSpace(matches[0].ID) == "" {
		return "", errors.New("analyze uploader must identify exactly one archived channel")
	}
	return matches[0].ID, nil
}

func analyzeOrder(first pgtype.UUID, channels []*db.Channel) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(channels)+1)
	if first.Valid {
		ids = append(ids, first)
	}
	for _, ch := range channels {
		if ch == nil || !ch.ID.Valid || ch.ID == first {
			continue
		}
		ids = append(ids, ch.ID)
	}
	if ids == nil {
		return []pgtype.UUID{}
	}
	return ids
}
