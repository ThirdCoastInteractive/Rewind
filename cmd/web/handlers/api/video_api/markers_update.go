// package video_api provides video-related API handlers.
package video_api

import (
	"math"
	"strings"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleMarkersUpdate creates a new marker for a video.
func HandleMarkersUpdate(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userUUID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}

		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}

		if _, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoUUID, plugin.ActionVideoWrite); err != nil {
			return err
		}

		var req struct {
			Timestamp     float64  `json:"timestamp"`
			Title         string   `json:"title"`
			Description   string   `json:"description"`
			Color         string   `json:"color"`
			MarkerType    string   `json:"marker_type"`
			FlagForReview bool     `json:"flag_for_review"`
			Duration      *float64 `json:"duration"`
		}
		if err := c.Bind(&req); err != nil {
			return c.String(400, "invalid json")
		}
		if req.Timestamp < 0 || math.IsNaN(req.Timestamp) || math.IsInf(req.Timestamp, 0) {
			return c.String(400, "timestamp must be >= 0")
		}
		markerType := strings.TrimSpace(req.MarkerType)
		if markerType == "" {
			markerType = "point"
		}
		if markerType != "point" && markerType != "chapter" {
			return c.String(400, "invalid marker_type")
		}
		var sourceRef string
		if req.FlagForReview {
			if markerType != "point" {
				return c.String(400, "a review flag must be a point or a passage")
			}
			if req.Duration != nil && (*req.Duration <= 0 || math.IsNaN(*req.Duration) || math.IsInf(req.Timestamp+*req.Duration, 0)) {
				return c.String(400, "a flagged passage needs a positive duration")
			}
			sourceRef = db.WatchFlagRef
			req.Title = "Flagged for review"
		} else {
			req.Duration = nil
		}
		markerTypeEnum := db.MarkerType(markerType)
		color := strings.TrimSpace(req.Color)
		if color == "" {
			color = "#3b82f6"
		}

		created, err := dbc.Queries(c.Request().Context()).CreateMarker(c.Request().Context(), &db.CreateMarkerParams{
			VideoID:     videoUUID,
			Timestamp:   req.Timestamp,
			Title:       req.Title,
			Description: req.Description,
			Color:       color,
			MarkerType:  markerTypeEnum,
			CreatedBy:   userUUID,
			SourceRef:   sourceRef,
			Duration:    req.Duration,
		})
		if err != nil {
			return c.String(500, "failed to create marker")
		}

		if strings.TrimSpace(c.Request().Header.Get("Sec-Fetch-Site")) != "" {
			return c.String(200, "created")
		}
		return c.JSON(200, created)
	}
}
