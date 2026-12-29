package settings_api

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
)

const usernameMaxRunes = 64

// HandleSettingsUsername serves POST /settings/username.
func HandleSettingsUsername(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userUUID, current, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}

		next, msg := normalizeUsername(c.FormValue("username"))
		if msg != "" {
			return redirectSettings(c, "err", msg)
		}
		if next == current {
			return redirectSettings(c, "msg", "Username updated")
		}

		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		taken, err := q.UsernameTaken(ctx, next)
		if err != nil {
			slog.Error("username check failed", "error", err)
			return redirectSettings(c, "err", "Username could not be saved")
		}
		if taken {
			return redirectSettings(c, "err", "Username is already taken")
		}

		if err := q.UpdateUserName(ctx, &db.UpdateUserNameParams{UserName: next, ID: userUUID}); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return redirectSettings(c, "err", "Username is already taken")
			}
			slog.Error("username update failed", "error", err)
			return redirectSettings(c, "err", "Username could not be saved")
		}

		if err := sm.SaveSession(c.Response().Writer, c.Request(), userUUID.String(), next, sm.GetAccessLevel(c.Request())); err != nil {
			slog.Error("username session refresh failed", "error", err)
			return redirectSettings(c, "err", "Username was saved. Sign in again to refresh the header.")
		}
		return redirectSettings(c, "msg", "Username updated")
	}
}

func normalizeUsername(raw string) (string, string) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", "Username cannot be empty"
	}
	if utf8.RuneCountInString(name) > usernameMaxRunes {
		return "", "Username must be 64 characters or fewer"
	}
	if strings.ContainsAny(name, "\r\n\t") {
		return "", "Username cannot contain line breaks"
	}
	return name, ""
}

func redirectSettings(c echo.Context, key, message string) error {
	return c.Redirect(http.StatusSeeOther, "/settings?section=account&"+key+"="+url.QueryEscape(message))
}
