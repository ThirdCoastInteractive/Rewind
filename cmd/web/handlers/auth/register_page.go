package auth

import (
	"log/slog"

	"github.com/labstack/echo/v4"
	webauth "thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/db"
)

// HandleRegisterPage serves GET /register, rendering the registration form or blocking if registration is disabled.
// The first OSS admin still sees the form, and must enter the setup token from the logs.
func HandleRegisterPage(sm *webauth.SessionManager, dbc *db.DatabaseConnection, sc *db.SettingsCache) echo.HandlerFunc {
	return func(c echo.Context) error {
		accessLevel, _ := c.Get("accessLevel").(string)
		if accessLevel != "" && accessLevel != string(webauth.AccessUnauthenticated) {
			return c.Redirect(302, "/")
		}

		ctx := c.Request().Context()
		needsSetup, err := setupRequired(ctx, dbc)
		if err != nil {
			slog.Error("failed to check setup state", "error", err)
			return renderRegister(c, "An error occurred. Please try again.", false)
		}
		if needsSetup {
			return renderRegister(c, "", true)
		}

		q := dbc.Queries(ctx)
		userCount, err := q.CountUsers(ctx)
		if err != nil {
			slog.Error("failed to count users", "error", err)
			return renderRegister(c, "An error occurred. Please try again.", false)
		}
		if userCount > 0 {
			settings := sc.Get()
			if settings == nil || !settings.RegistrationEnabled {
				return renderRegister(c, "Registration is disabled on this instance", false)
			}
		}
		return renderRegister(c, "", false)
	}
}
