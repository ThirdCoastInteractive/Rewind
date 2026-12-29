package video_api

import (
	"encoding/json"
	"log/slog"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/pkg/filters"
)

// HandleFilterCards renders the server-side filter card list and patches it
// into the DOM via SSE. This is a render-only endpoint - it does NOT persist
// filter_stack to the database. Persistence goes through the unified clip
// SAVE button → HandleUpdate.
//
// The _filterStack signal (array of {type, params}) is read from the request.
// Because the signal has an underscore prefix, the frontend must explicitly
// include it via filterSignals:{include:/_filterStack|_selectedClipId/} on the
// @post() call.
func HandleFilterCards() echo.HandlerFunc {
	return func(c echo.Context) error {
		// IMPORTANT: ReadSignals MUST happen BEFORE NewSSE.
		// NewSSE flushes response headers which closes the request body.
		type Signals struct {
			FilterStack []filters.FilterStackEntry `json:"_filterStack"`
			Op          string                     `json:"_filterOp"`
			Type        string                     `json:"_filterType"`
			Index       *int                       `json:"_filterIndex"`
			Dir         int                        `json:"_filterDir"`
			Key         string                     `json:"_filterKey"`
			Value       json.RawMessage            `json:"_filterValue"`
			Params      json.RawMessage            `json:"_filterParams"`
		}
		signals := &Signals{}
		if err := datastar.ReadSignals(c.Request(), signals); err != nil {
			slog.Warn("failed to read filter-cards signals", "error", err)
			return nil
		}

		next, err := filters.Apply(signals.FilterStack, filters.Op{
			Name:   signals.Op,
			Type:   signals.Type,
			Index:  signals.Index,
			Dir:    signals.Dir,
			Key:    signals.Key,
			Value:  signals.Value,
			Params: signals.Params,
		})
		if err != nil {
			slog.Warn("filter op rejected", "op", signals.Op, "error", err)
			next = signals.FilterStack
		}

		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if signals.Op != "" {
			payload, marshalErr := json.Marshal(map[string]any{
				"_filterStack":  next,
				"_filterOp":     "",
				"_filterType":   "",
				"_filterIndex":  nil,
				"_filterDir":    0,
				"_filterKey":    "",
				"_filterValue":  nil,
				"_filterParams": nil,
			})
			if marshalErr != nil {
				return marshalErr
			}
			if err := sse.PatchSignals(payload); err != nil {
				return err
			}
		}

		videoID := c.Param("id")

		// Crop options for the crop filter. For now, a single placeholder
		// option is provided. A future enhancement can read crops from the
		// database when a clip is selected.
		cropOptions := []filters.FilterOption{
			{Value: "", Label: "(select crop)"},
		}

		sse.PatchElementTempl(
			components.FilterCardList(next, filters.CutFilterConfig(videoID), cropOptions),
			datastar.WithSelectorID("filter-stack-list"),
		)

		return nil
	}
}
