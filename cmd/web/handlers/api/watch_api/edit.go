package watch_api

import (
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/cronspec"
	"thirdcoast.systems/rewind/internal/db"
)

// normalizeCapture accepts the add-follow capture choice.
// Empty and "media" download video files. "catalog" records metadata only.
func normalizeCapture(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "media":
		return "media", nil
	case "catalog":
		return "catalog", nil
	default:
		return "", errors.New("choose download or catalog only")
	}
}

// resolveWatchEdit checks a name/schedule edit. An unchanged schedule keeps
// the stored next run. A new schedule takes the next occurrence after now.
func resolveWatchEdit(currentSchedule, selected, custom string, now time.Time, currentNext pgtype.Timestamptz) (string, pgtype.Timestamptz, error) {
	schedule := strings.TrimSpace(selected)
	if schedule == "custom" {
		schedule = strings.TrimSpace(custom)
	}
	if err := cronspec.Validate(schedule); err != nil {
		return "", pgtype.Timestamptz{}, err
	}
	if schedule == strings.TrimSpace(currentSchedule) && currentNext.Valid {
		return schedule, currentNext, nil
	}
	next, err := cronspec.Next(schedule, now)
	if err != nil {
		return "", pgtype.Timestamptz{}, err
	}
	return schedule, pgtype.Timestamptz{Time: next, Valid: true}, nil
}

// HandleUpdate serves POST /api/watches/:id, saving a follow's name and schedule.
func HandleUpdate(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		if err := c.Request().ParseForm(); err != nil {
			return renderSection(c, q, "Could not read the follow form")
		}
		label := strings.TrimSpace(c.Request().FormValue("label"))
		if len(label) > 500 {
			return renderSection(c, q, "Name is too long")
		}
		watch, err := q.GetWatchedChannel(ctx, id)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return renderSection(c, q, "Follow not found")
			}
			slog.Error("failed to load follow", "error", err, "watch_id", c.Param("id"))
			return renderSection(c, q, "Failed to update follow")
		}
		schedule, next, err := resolveWatchEdit(watch.CronSchedule, c.Request().FormValue("schedule"), c.Request().FormValue("custom_cron"), time.Now(), watch.NextScanAt)
		if err != nil {
			return renderSection(c, q, err.Error())
		}
		if err := q.UpdateWatchedChannelSchedule(ctx, &db.UpdateWatchedChannelScheduleParams{
			Label:        label,
			CronSchedule: schedule,
			NextScanAt:   next,
			ID:           id,
		}); err != nil {
			slog.Error("failed to update follow", "error", err, "watch_id", c.Param("id"))
			return renderSection(c, q, "Failed to update follow")
		}
		return renderSection(c, q, "")
	}
}
