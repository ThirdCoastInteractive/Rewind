package video_api

import (
	"strconv"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleCensorSpans serves GET /api/videos/:id/censor-spans.
// Playback captions stay clean. This list is only for the timeline.
func HandleCensorSpans(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := sm.GetSession(c.Request()); err != nil {
			return c.String(401, "unauthorized")
		}
		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		if _, err := common.RequireVideo(c, q, videoUUID, plugin.ActionVideoRead); err != nil {
			return err
		}
		opt := censor.Options{
			Enabled:  queryBool(c.QueryParam("enabled")),
			Moderate: queryBool(c.QueryParam("moderate")),
			Mild:     queryBool(c.QueryParam("mild")),
			Extra:    c.QueryParam("extra"),
			Allow:    c.QueryParam("allow"),
			Mode:     "silence",
			Mask:     "asterisks",
			PadMS:    50,
		}
		if pad, err := strconv.ParseFloat(c.QueryParam("pad_ms"), 64); err == nil {
			opt.PadMS = pad
		}
		opt.Normalize()
		var raw []byte
		if row, err := q.GetRepairedVideoTranscript(ctx, videoUUID); err == nil && row != nil {
			raw = row.Cues
		}
		if len(raw) == 0 {
			if row, err := q.GetVideoTranscript(ctx, videoUUID); err == nil && row != nil {
				raw = row.Cues
			}
		}
		cues, err := censor.LoadRich(raw)
		if err != nil {
			cues = nil
		}
		var duration float64
		for _, cue := range cues {
			duration = max(duration, cue.End)
		}
		spans := []censor.Span{}
		for _, row := range censor.Place(censor.WordHits(cues, opt), []censor.Cut{{Duration: duration}}, opt.PadMS/1000) {
			spans = append(spans, censor.Span{Start: row.Start, End: row.End, Word: row.Word, Kind: "word"})
		}
		c.Response().Header().Set("Cache-Control", "private, no-store")
		return c.JSON(200, map[string]any{
			"spans":      spans,
			"transcript": len(cues) > 0,
		})
	}
}

func queryBool(v string) bool {
	b, err := strconv.ParseBool(v)
	if err == nil {
		return b
	}
	return v == "1"
}
