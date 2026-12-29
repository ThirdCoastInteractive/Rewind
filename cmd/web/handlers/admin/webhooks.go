package admin

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/webhooks"
	"thirdcoast.systems/rewind/pkg/encryption"
)

// HandleAdminWebhooksPage serves GET /admin/webhooks.
func HandleAdminWebhooksPage(_ *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		alertType, alertMsg := webhookAlert(c)
		return renderAdminWebhooks(c, dbc, "", alertType, alertMsg)
	}
}

// HandleAdminWebhookCreate serves POST /admin/webhooks and shows the secret once.
func HandleAdminWebhookCreate(_ *auth.SessionManager, dbc *db.DatabaseConnection, enc *encryption.Manager) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx := c.Request().Context()
		user, _ := c.Get("currentUserUUID").(pgtype.UUID)
		in, err := webhookInput(c, true, nil)
		if err != nil {
			return webhookRedirect(c, "err", err.Error())
		}
		in.UserID = user
		row, err := webhooks.Create(ctx, dbc.Queries(ctx), in, enc)
		if err != nil {
			return webhookRedirect(c, "err", err.Error())
		}
		return renderAdminWebhooks(c, dbc, row.Secret, "success", "Webhook created. Copy the signing secret now.")
	}
}

// HandleAdminWebhookUpdate serves POST /admin/webhooks/:id.
func HandleAdminWebhookUpdate(_ *auth.SessionManager, dbc *db.DatabaseConnection, enc *encryption.Manager) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return webhookRedirect(c, "err", "Invalid webhook id")
		}
		ctx := c.Request().Context()
		existing, err := webhooks.Lookup(ctx, dbc.Queries(ctx), id)
		if err != nil {
			return webhookRedirect(c, "err", err.Error())
		}
		in, err := webhookInput(c, false, existing.HeaderNames)
		if err != nil {
			return webhookRedirect(c, "err", err.Error())
		}
		if _, err = webhooks.Update(ctx, dbc.Queries(ctx), id, in, enc); err != nil {
			return webhookRedirect(c, "err", err.Error())
		}
		return webhookRedirect(c, "msg", "Webhook saved")
	}
}

// HandleAdminWebhookRotate serves POST /admin/webhooks/:id/rotate and shows the new secret once.
func HandleAdminWebhookRotate(_ *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return webhookRedirect(c, "err", "Invalid webhook id")
		}
		ctx := c.Request().Context()
		secret, err := webhooks.Rotate(ctx, dbc.Queries(ctx), id)
		if err != nil {
			return webhookRedirect(c, "err", err.Error())
		}
		return renderAdminWebhooks(c, dbc, secret, "success", "Signing secret rotated. Copy it now.")
	}
}

// HandleAdminWebhookDelete serves POST /admin/webhooks/:id/delete.
func HandleAdminWebhookDelete(_ *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return webhookRedirect(c, "err", "Invalid webhook id")
		}
		ctx := c.Request().Context()
		if err = webhooks.Delete(ctx, dbc.Queries(ctx), id); err != nil {
			return webhookRedirect(c, "err", err.Error())
		}
		return webhookRedirect(c, "msg", "Webhook deleted")
	}
}

// HandleAdminWebhookTest serves POST /admin/webhooks/:id/test.
func HandleAdminWebhookTest(_ *auth.SessionManager, dbc *db.DatabaseConnection, enc *encryption.Manager) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return webhookRedirect(c, "err", "Invalid webhook id")
		}
		ctx := c.Request().Context()
		result, err := webhooks.SendTest(ctx, dbc.Queries(ctx), &http.Client{Timeout: 10 * time.Second}, id, enc)
		if err != nil {
			msg := "Test failed"
			if result.ResponseCode > 0 {
				msg = fmt.Sprintf("Test failed with HTTP %d", result.ResponseCode)
			}
			if result.Error != "" {
				msg += ": " + result.Error
			} else if err.Error() != "" {
				msg += ": " + err.Error()
			}
			return webhookRedirect(c, "err", msg)
		}
		return webhookRedirect(c, "msg", fmt.Sprintf("Test delivered with HTTP %d", result.ResponseCode))
	}
}

// HandleAdminWebhookRedeliver serves POST /admin/webhooks/:id/deliveries/:delivery/redeliver.
func HandleAdminWebhookRedeliver(_ *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return webhookRedirect(c, "err", "Invalid webhook id")
		}
		delivery, err := common.RequireUUIDParam(c, "delivery")
		if err != nil {
			return webhookRedirect(c, "err", "Invalid delivery id")
		}
		ctx := c.Request().Context()
		if err = webhooks.Redeliver(ctx, dbc.Queries(ctx), id, delivery); err != nil {
			return webhookRedirect(c, "err", err.Error())
		}
		return webhookRedirect(c, "msg", "Delivery queued again")
	}
}

func renderAdminWebhooks(c echo.Context, dbc *db.DatabaseConnection, secret, alertType, alertMsg string) error {
	ctx := c.Request().Context()
	q := dbc.Queries(ctx)
	username, _ := c.Get("currentUsername").(string)
	rows, err := loadAdminWebhooks(c, q)
	if err != nil {
		slog.Error("load admin webhooks", "error", err)
		if alertMsg == "" {
			alertType = "error"
			alertMsg = "Could not load webhooks."
		}
	}
	return templates.AdminWebhooks(username, secret, alertType, alertMsg, rows).Render(ctx, c.Response())
}

func loadAdminWebhooks(c echo.Context, q *db.Queries) ([]templates.AdminWebhookRow, error) {
	ctx := c.Request().Context()
	subs, err := webhooks.List(ctx, q)
	if err != nil {
		return nil, err
	}
	rows := make([]templates.AdminWebhookRow, 0, len(subs))
	for _, sub := range subs {
		var id pgtype.UUID
		if err = id.Scan(sub.ID); err != nil {
			return nil, err
		}
		logged, err := webhooks.Deliveries(ctx, q, id, 15)
		if err != nil {
			return nil, err
		}
		deliveries := make([]templates.AdminWebhookDelivery, 0, len(logged))
		for _, item := range logged {
			code := ""
			if item.ResponseCode != nil {
				code = strconv.FormatInt(int64(*item.ResponseCode), 10)
			}
			latency := ""
			if item.LatencyMs != nil {
				latency = strconv.FormatInt(int64(*item.LatencyMs), 10) + " ms"
			}
			deliveries = append(deliveries, templates.AdminWebhookDelivery{
				ID:      item.ID,
				Status:  item.Status,
				Attempt: item.Attempt,
				Code:    code,
				Latency: latency,
				When:    item.CreatedAt,
				Error:   item.LastError,
			})
		}
		rows = append(rows, templates.AdminWebhookRow{
			ID:             sub.ID,
			URL:            sub.URL,
			EventTypes:     strings.Join(sub.EventTypes, ", "),
			Description:    sub.Description,
			CreatorID:      sub.Filter.CreatorID,
			ChannelID:      sub.Filter.ChannelID,
			Show:           sub.Filter.Show,
			FolderID:       sub.Filter.FolderID,
			Active:         sub.Active,
			AutoClip:       sub.AutoClip,
			FailureStreak:  sub.FailureStreak,
			DisabledReason: sub.DisabledReason,
			HeaderNames:    webhooks.MaskHeaderNames(sub.HeaderNames),
			Delivery:       sub.Delivery,
			Deliveries:     deliveries,
		})
	}
	return rows, nil
}

func webhookInput(c echo.Context, creating bool, savedNames []string) (webhooks.Input, error) {
	types := strings.TrimSpace(c.FormValue("event_types"))
	if types == "" {
		types = "*"
	}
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
		EventTypes: []string{types},
		Filter: webhooks.Filter{
			CreatorID: strings.TrimSpace(c.FormValue("creator_id")),
			ChannelID: strings.TrimSpace(c.FormValue("channel_id")),
			Show:      strings.TrimSpace(c.FormValue("show")),
			FolderID:  strings.TrimSpace(c.FormValue("folder_id")),
		},
		Active:      c.FormValue("active") == "on",
		Description: c.FormValue("description"),
		AutoClip:    c.FormValue("auto_clip") == "on",
		Headers:     headers,
		SetHeaders:  set,
		Delivery:    delivery,
	}, nil
}

func webhookAlert(c echo.Context) (string, string) {
	if errMsg := c.QueryParam("err"); errMsg != "" {
		return "error", errMsg
	}
	if msg := c.QueryParam("msg"); msg != "" {
		return "success", msg
	}
	return "", ""
}

func webhookRedirect(c echo.Context, kind, msg string) error {
	return c.Redirect(http.StatusFound, "/admin/webhooks?"+kind+"="+url.QueryEscape(msg))
}
