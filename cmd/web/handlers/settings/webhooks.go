package settings_api

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/webhooks"
	"thirdcoast.systems/rewind/pkg/encryption"
)

func HandleSettingsWebhookCreate(sm *auth.SessionManager, dbc *db.DatabaseConnection, enc *encryption.Manager, sc *db.SettingsCache) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		if err = c.Request().ParseForm(); err != nil {
			return webhookSettingsRedirect(c, "err", "Could not read the form")
		}
		in, err := settingsWebhookInput(c, true, nil)
		if err != nil {
			return webhookSettingsRedirect(c, "err", err.Error())
		}
		in.Active = true
		in.UserID = user
		ctx := c.Request().Context()
		row, err := webhooks.Create(ctx, dbc.Queries(ctx), in, enc)
		if err != nil {
			return webhookSettingsRedirect(c, "err", err.Error())
		}
		cookies, _ := dbc.Queries(ctx).GetUserCookies(ctx, user)
		return renderSettingsPage(c, sm, dbc, enc, sc, user, username, generateCookiesFile(enc, cookies), "Webhook created. Copy the signing secret now.", "", row.Secret)
	}
}

func HandleSettingsWebhookUpdate(sm *auth.SessionManager, dbc *db.DatabaseConnection, enc *encryption.Manager, sc *db.SettingsCache) echo.HandlerFunc {
	return webhookSettingsAction(sm, dbc, enc, sc, func(c echo.Context, user, id pgtype.UUID) (string, error) {
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		row, err := webhooks.Lookup(ctx, q, id)
		if err != nil {
			return "", err
		}
		if err = webhooks.Owned(row, user); err != nil {
			return "", err
		}
		if err = c.Request().ParseForm(); err != nil {
			return "", echo.NewHTTPError(http.StatusBadRequest, "Could not read the form")
		}
		filter, err := webhooks.ParseFilter(row.Filter)
		if err != nil {
			return "", err
		}
		in, err := settingsWebhookInput(c, false, row.HeaderNames)
		if err != nil {
			return "", err
		}
		in.Filter = filter
		in.Active = row.Active
		in.Description = row.Description
		in.AutoClip = row.AutoClip
		in.UserID = user
		if _, err = webhooks.Update(ctx, q, id, in, enc); err != nil {
			return "", err
		}
		return "Webhook saved", nil
	})
}

func HandleSettingsWebhookActive(sm *auth.SessionManager, dbc *db.DatabaseConnection, enc *encryption.Manager, sc *db.SettingsCache) echo.HandlerFunc {
	return webhookSettingsAction(sm, dbc, enc, sc, func(c echo.Context, user, id pgtype.UUID) (string, error) {
		err := webhooks.SetActive(c.Request().Context(), dbc.Queries(c.Request().Context()), id, user, c.FormValue("active") == "on")
		return "Webhook updated", err
	})
}

func HandleSettingsWebhookPause(sm *auth.SessionManager, dbc *db.DatabaseConnection, enc *encryption.Manager, sc *db.SettingsCache) echo.HandlerFunc {
	return webhookSettingsAction(sm, dbc, enc, sc, func(c echo.Context, user, id pgtype.UUID) (string, error) {
		err := webhooks.SetActive(c.Request().Context(), dbc.Queries(c.Request().Context()), id, user, false)
		return "Webhook paused", err
	})
}

func HandleSettingsWebhookDelete(sm *auth.SessionManager, dbc *db.DatabaseConnection, enc *encryption.Manager, sc *db.SettingsCache) echo.HandlerFunc {
	return webhookSettingsAction(sm, dbc, enc, sc, func(c echo.Context, user, id pgtype.UUID) (string, error) {
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		row, err := webhooks.Lookup(ctx, q, id)
		if err != nil {
			return "", err
		}
		if err = webhooks.Owned(row, user); err != nil {
			return "", err
		}
		if err = webhooks.Delete(ctx, q, id); err != nil {
			return "", err
		}
		return "Webhook deleted", nil
	})
}

func HandleSettingsWebhookTest(sm *auth.SessionManager, dbc *db.DatabaseConnection, enc *encryption.Manager, sc *db.SettingsCache) echo.HandlerFunc {
	return webhookSettingsAction(sm, dbc, enc, sc, func(c echo.Context, user, id pgtype.UUID) (string, error) {
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		row, err := webhooks.Lookup(ctx, q, id)
		if err != nil {
			return "", err
		}
		if err = webhooks.Owned(row, user); err != nil {
			return "", err
		}
		result, err := webhooks.SendTest(ctx, q, &http.Client{Timeout: 10 * time.Second}, id, enc)
		if err != nil {
			msg := "Test failed"
			if result.ResponseCode > 0 {
				msg = "Test failed with HTTP " + strconv.Itoa(result.ResponseCode)
			}
			if result.Error != "" {
				msg += ": " + result.Error
			}
			return "", echo.NewHTTPError(http.StatusBadGateway, msg)
		}
		return "Test delivered with HTTP " + strconv.Itoa(result.ResponseCode), nil
	})
}

func webhookSettingsAction(sm *auth.SessionManager, dbc *db.DatabaseConnection, enc *encryption.Manager, sc *db.SettingsCache, act func(echo.Context, pgtype.UUID, pgtype.UUID) (string, error)) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return webhookSettingsRedirect(c, "err", "Invalid webhook id")
		}
		msg, err := act(c, user, id)
		if err != nil {
			if httpErr, ok := err.(*echo.HTTPError); ok {
				if text, ok := httpErr.Message.(string); ok && text != "" {
					return webhookSettingsRedirect(c, "err", text)
				}
			}
			return webhookSettingsRedirect(c, "err", err.Error())
		}
		return webhookSettingsRedirect(c, "msg", msg)
	}
}

func settingsWebhookInput(c echo.Context, creating bool, savedNames []string) (webhooks.Input, error) {
	name := strings.TrimSpace(c.FormValue("header_name"))
	value := c.FormValue("header_value")
	var headers map[string]string
	set := false
	if name != "" || strings.TrimSpace(value) != "" {
		set = true
		headers = map[string]string{name: value}
	}
	delivery, headers, set, err := webhooks.BindReceiver(c.FormValue("delivery"), c.FormValue("grok_bot_key"), headers, set, creating, savedNames)
	if err != nil {
		return webhooks.Input{}, err
	}
	return webhooks.Input{
		URL:        c.FormValue("url"),
		EventTypes: c.Request().PostForm["event_types"],
		Headers:    headers,
		SetHeaders: set,
		Delivery:   delivery,
	}, nil
}

func webhookSettingsRedirect(c echo.Context, kind, msg string) error {
	return c.Redirect(http.StatusSeeOther, "/settings?section=connections&"+kind+"="+url.QueryEscape(msg))
}

func settingsWebhookRows(ctx echo.Context, q *db.Queries, user pgtype.UUID) []templates.SettingsWebhookRow {
	if q == nil || !user.Valid {
		return nil
	}
	rows, err := webhooks.ListForUser(ctx.Request().Context(), q, user)
	if err != nil {
		return nil
	}
	out := make([]templates.SettingsWebhookRow, 0, len(rows))
	for _, row := range rows {
		code := "—"
		if row.LastResponseCode != nil {
			code = strconv.FormatInt(int64(*row.LastResponseCode), 10)
		}
		when := "no deliveries"
		if row.LastDeliveryAt != "" {
			if parsed, err := time.Parse(time.RFC3339, row.LastDeliveryAt); err == nil {
				when = humanize.Time(parsed)
			} else {
				when = row.LastDeliveryAt
			}
		}
		out = append(out, templates.SettingsWebhookRow{
			ID:         row.ID,
			URL:        row.URL,
			Events:     strings.Join(row.EventTypes, ", "),
			EventTypes: append([]string(nil), row.EventTypes...),
			Active:     row.Active,
			Headers:    webhooks.MaskHeaderNames(row.HeaderNames),
			Delivery:   row.Delivery,
			LastCode:   code,
			LastWhen:   when,
		})
	}
	return out
}
