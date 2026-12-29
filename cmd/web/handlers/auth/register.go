package auth

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/labstack/echo/v4"
	webauth "thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/setup"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

// HandleRegister serves POST /register, creating a new user account and logging them in.
// On an OSS instance with no admin, the account requires the setup token from the logs,
// becomes the admin, and registration is turned off.
func HandleRegister(sm *webauth.SessionManager, dbc *db.DatabaseConnection, sc *db.SettingsCache) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx := c.Request().Context()
		needsSetup, err := setupRequired(ctx, dbc)
		if err != nil {
			slog.Error("failed to check setup state", "error", err)
			return renderRegister(c, "An error occurred. Please try again.", false)
		}
		username := strings.TrimSpace(c.FormValue("username"))
		email := strings.TrimSpace(c.FormValue("email"))
		password := c.FormValue("password")
		confirmPassword := c.FormValue("confirm_password")

		if username == "" || email == "" || password == "" {
			return renderRegister(c, "All fields are required", needsSetup)
		}
		if password != confirmPassword {
			return renderRegister(c, "Passwords do not match", needsSetup)
		}

		var user *db.User
		var role string
		if needsSetup {
			q := dbc.Queries(ctx)
			taken, err := q.UsernameTaken(ctx, username)
			if err != nil {
				slog.Error("failed to check username", "error", err)
				return renderRegister(c, "An error occurred. Please try again.", true)
			}
			if taken {
				return renderRegister(c, "Username is already taken", true)
			}
			registered, err := q.EmailRegistered(ctx, email)
			if err != nil {
				slog.Error("failed to check email", "error", err)
				return renderRegister(c, "An error occurred. Please try again.", true)
			}
			if registered {
				return renderRegister(c, "Email is already registered", true)
			}
			emails := []string{}
			if sc != nil && sc.Get() != nil && sc.Get().AdminEmails != nil {
				emails = sc.Get().AdminEmails
			}
			user, err = setup.Redeem(ctx, dbc, setup.Active(), c.FormValue("setup_token"), emails, func(q *db.Queries) (*db.User, error) {
				return q.NewUser(ctx, db.NewUserParams{
					Username: username,
					Email:    email,
					Password: password,
					Role:     "admin",
				})
			})
			if errors.Is(err, setup.ErrBadToken) {
				return renderRegister(c, "Setup token does not match the token in the server logs", true)
			}
			if errors.Is(err, setup.ErrNoToken) {
				return renderRegister(c, "Setup token is not ready. Read the rewind logs and try again.", true)
			}
			if err != nil {
				slog.Error("failed to create admin", "error", err)
				return renderRegister(c, "Password does not meet requirements (minimum 8 characters) or an error occurred", true)
			}
			role = "admin"
			if sc != nil {
				_ = sc.Reload(ctx)
			}
		} else {
			q := dbc.Queries(ctx)
			userCount, err := q.CountUsers(ctx)
			if err != nil {
				slog.Error("failed to count users", "error", err)
				return renderRegister(c, "An error occurred. Please try again.", false)
			}
			settings := sc.Get()
			if userCount > 0 && settings != nil && !settings.RegistrationEnabled {
				return renderRegister(c, "Registration is disabled on this instance", false)
			}
			role = "user"
			taken, err := q.UsernameTaken(ctx, username)
			if err != nil {
				slog.Error("failed to check username", "error", err)
				return renderRegister(c, "An error occurred. Please try again.", false)
			}
			if taken {
				return renderRegister(c, "Username is already taken", false)
			}
			registered, err := q.EmailRegistered(ctx, email)
			if err != nil {
				slog.Error("failed to check email", "error", err)
				return renderRegister(c, "An error occurred. Please try again.", false)
			}
			if registered {
				return renderRegister(c, "Email is already registered", false)
			}
			user, err = q.NewUser(ctx, db.NewUserParams{
				Username: username,
				Email:    email,
				Password: password,
				Role:     role,
			})
			if err != nil {
				slog.Error("failed to create user", "error", err)
				return renderRegister(c, "Password does not meet requirements (minimum 8 characters) or an error occurred", false)
			}
		}

		if a := plugin.Auth(); a != nil {
			if err := a.Register(c.Response().Writer, c.Request()); err != nil && !errors.Is(err, plugin.ErrNotSupported) {
				slog.Error("plugin register", "error", err, "user_id", user.ID)
				return renderRegister(c, "An error occurred. Please try again.", needsSetup)
			}
		}

		accessLevel := webauth.AccessUser
		if role == "admin" {
			accessLevel = webauth.AccessAdmin
		}
		if err := sm.SaveSession(c.Response().Writer, c.Request(), user.ID.String(), user.UserName, accessLevel); err != nil {
			slog.Error("failed to save session", "error", err)
			return renderRegister(c, "Account created but failed to log in. Please try logging in.", needsSetup)
		}
		if needsSetup && builtin.OSSGuards() && plugin.LiveIngest() == nil {
			return c.Redirect(302, "/clipping?view=setup")
		}
		return c.Redirect(302, "/")
	}
}

func renderRegister(c echo.Context, message string, needsSetup bool) error {
	return templates.Register(message, needsSetup).Render(c.Request().Context(), c.Response())
}

func setupRequired(ctx context.Context, dbc *db.DatabaseConnection) (bool, error) {
	if dbc == nil || !builtin.OSSGuards() {
		return false, nil
	}
	admins, err := dbc.Queries(ctx).CountEnabledAdmins(ctx)
	if err != nil {
		return false, err
	}
	return admins == 0, nil
}
