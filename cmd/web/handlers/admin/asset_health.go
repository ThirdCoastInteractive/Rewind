package admin

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

// HandleAdminAssetHealthPage serves GET /admin/asset-health, showing videos with asset generation errors.
func HandleAdminAssetHealthPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		alertType := ""
		alertMsg := ""
		if errMsg := c.QueryParam("err"); errMsg != "" {
			alertType = "error"
			alertMsg = errMsg
		} else if msg := c.QueryParam("msg"); msg != "" {
			alertType = "success"
			alertMsg = msg
		}

		return renderAssetHealth(c, dbc, alertType, alertMsg, false)
	}
}

func renderAssetHealth(c echo.Context, dbc *db.DatabaseConnection, alertType, alertMsg string, patch bool) error {
	ctx := c.Request().Context()
	q := dbc.Queries(ctx)
	count, err := q.CountVideosWithAssetErrors(ctx)
	var rows []*templates.AdminAssetErrorRow
	if err != nil {
		slog.Error("failed to count videos with asset errors", "error", err)
		alertType, alertMsg = "error", "Failed to load asset errors."
	} else if count > 0 {
		dbRows, err := q.ListVideosWithAssetErrors(ctx, 200)
		if err != nil {
			slog.Error("failed to list videos with asset errors", "error", err)
			alertType, alertMsg = "error", "Failed to load error details."
		} else {
			rows = make([]*templates.AdminAssetErrorRow, 0, len(dbRows))
			for _, r := range dbRows {
				rows = append(rows, &templates.AdminAssetErrorRow{
					ID:             r.ID,
					Title:          r.Title,
					ErrorCount:     extractInt(r.AssetsStatus, "_error_count"),
					LastErrorAt:    formatErrorTime(r.AssetsStatus, "_last_error_at"),
					Errors:         extractErrorMap(r.AssetsStatus, "_errors"),
					AssetsBooleans: extractBoolMap(r.AssetsStatus),
				})
			}
		}
	}
	if patch {
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.AdminAssetHealthPanel(count, rows, alertType, alertMsg))
	}
	username, _ := c.Get("currentUsername").(string)
	return templates.AdminAssetHealth(username, count, rows, alertType, alertMsg).Render(ctx, c.Response().Writer)
}

func assetHealthResult(c echo.Context, dbc *db.DatabaseConnection, alertType, message string) error {
	if c.QueryParam("render") == "1" {
		return renderAssetHealth(c, dbc, alertType, message, true)
	}
	param := "msg"
	if alertType == "error" {
		param = "err"
	}
	return c.Redirect(http.StatusFound, "/admin/asset-health?"+param+"="+url.QueryEscape(message))
}

// HandleAdminAssetHealthRetry serves POST /admin/asset-health/:id/retry, clearing errors for one video so assets are retried.
func HandleAdminAssetHealthRetry(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		videoID := c.Param("id")
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)

		var uuid pgtype.UUID
		if err := uuid.Scan(videoID); err != nil {
			return assetHealthResult(c, dbc, "error", "Invalid video ID")
		}

		if err := q.ClearVideoAssetErrors(ctx, uuid); err != nil {
			slog.Error("failed to clear video asset errors", "error", err, "video_id", videoID)
			return assetHealthResult(c, dbc, "error", "Failed to clear errors")
		}

		return assetHealthResult(c, dbc, "success", "Cleared asset errors for this video. The asset worker can retry on its next catchup cycle.")
	}
}

// HandleAdminAssetHealthRetryAll serves POST /admin/asset-health/retry-all, clearing asset errors for all videos.
func HandleAdminAssetHealthRetryAll(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)

		if err := q.ClearAllVideoAssetErrors(ctx); err != nil {
			slog.Error("failed to clear all video asset errors", "error", err)
			return assetHealthResult(c, dbc, "error", "Failed to clear errors")
		}

		return assetHealthResult(c, dbc, "success", "Cleared all asset errors. The asset worker can retry on its next catchup cycle.")
	}
}

// Helper functions to extract typed values from AssetMap (map[string]any).

func extractInt(m db.AssetMap, key string) int {
	if m == nil {
		return 0
	}
	v, ok := m[key]
	if !ok {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return 0
	}
}

func formatErrorTime(m db.AssetMap, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.Format("2006-01-02 15:04")
}

func extractErrorMap(m db.AssetMap, key string) map[string]string {
	if m == nil {
		return nil
	}
	v, ok := m[key]
	if !ok {
		return nil
	}
	raw, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	result := make(map[string]string, len(raw))
	for k, val := range raw {
		if s, ok := val.(string); ok {
			result[k] = s
		} else {
			result[k] = fmt.Sprintf("%v", val)
		}
	}
	return result
}

func extractBoolMap(m db.AssetMap) map[string]bool {
	if m == nil {
		return nil
	}
	result := make(map[string]bool)
	for k, v := range m {
		// Skip internal error-tracking keys.
		if k == "_error_count" || k == "_last_error_at" || k == "_errors" {
			continue
		}
		if b, ok := v.(bool); ok {
			result[k] = b
		}
	}
	return result
}
