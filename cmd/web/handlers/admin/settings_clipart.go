package admin

import (
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/clipart"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/encryption"
)

// HandleAdminClipart saves or removes the FreeSVG sign-in at POST /admin/settings/clipart.
// The password is not stored and is not placed on the redirect.
func HandleAdminClipart(sm *auth.SessionManager, dbc *db.DatabaseConnection, enc *encryption.Manager, exportsDir string) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx := c.Request().Context()
		user, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		if err = runtimecfg.RequireAdmin(ctx, dbc, user); err != nil {
			return echo.NewHTTPError(403, "administrator access required")
		}
		store := clipart.NewStore(dbc, exportsDir, enc)
		switch strings.TrimSpace(c.FormValue("action")) {
		case "disconnect":
			if err = store.Disconnect(ctx); err != nil {
				return c.Redirect(302, clipartSettingsURL("", "FreeSVG could not be disconnected"))
			}
			return c.Redirect(302, clipartSettingsURL("FreeSVG disconnected", ""))
		case "connect":
			email := strings.TrimSpace(c.FormValue("email"))
			password := c.FormValue("password")
			if email == "" || password == "" {
				return c.Redirect(302, clipartSettingsURL("", "Enter the FreeSVG email and sign-in"))
			}
			result, err := store.Connect(ctx, email, password)
			message := publicClipartError(err, password)
			password = ""
			if err != nil {
				return c.Redirect(302, clipartSettingsURL("", message))
			}
			note := "FreeSVG connected"
			if result.ExpiryMissing {
				note = "FreeSVG connected. Expiry was not in the token."
			}
			return c.Redirect(302, clipartSettingsURL(note, ""))
		default:
			return c.Redirect(302, clipartSettingsURL("", "Unknown clipart action"))
		}
	}
}

func clipartSettingsURL(msg, errText string) string {
	values := url.Values{}
	values.Set("section", "clipart")
	if text := strings.TrimSpace(errText); text != "" {
		values.Set("err", text)
	} else if text = strings.TrimSpace(msg); text != "" {
		values.Set("msg", text)
	}
	return "/admin/settings?" + values.Encode()
}

func publicClipartError(err error, secret string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "")
		msg = strings.TrimSpace(msg)
	}
	if msg == "" {
		return "FreeSVG sign-in failed"
	}
	if len(msg) > 180 {
		msg = msg[:180]
	}
	return msg
}
