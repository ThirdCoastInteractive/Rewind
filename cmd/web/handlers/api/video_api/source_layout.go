package video_api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/mcp"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleClearSourceLayout removes only the caller-authorized video's saved
// host layout. It never changes video or source media rows.
func HandleClearSourceLayout(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		if _, err := common.RequireVideo(c, dbc.Queries(ctx), videoID, plugin.ActionVideoWrite); err != nil {
			return err
		}
		if _, err := dbc.Queries(ctx).ClearStitchSourceLayout(ctx, videoID); err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not clear source layout")
		}
		return c.Redirect(http.StatusSeeOther, "/videos/"+videoID.String())
	}
}

// RegisterVideoSuggestions mounts the preview posts for host crops and show
// segments. Clearing a saved layout stays on its existing route.
func RegisterVideoSuggestions(apiGroup *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	if apiGroup == nil {
		return
	}
	apiGroup.POST("/videos/:id/source-layout/detect", HandleDetectSourceLayout(sm, dbc))
	apiGroup.POST("/videos/:id/show-segments/suggest", HandleSuggestShowSegments(sm, dbc))
}

// HandleDetectSourceLayout proposes crops from stored faces at the posted
// playhead. suggest_stack_layout saves a confident layout; this post puts
// the previous row back so nothing is kept.
func HandleDetectSourceLayout(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if dbc == nil || dbc.Pool == nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "database unavailable")
		}
		ctx := c.Request().Context()
		if _, err = common.RequireVideo(c, dbc.Queries(ctx), videoID, plugin.ActionVideoWrite); err != nil {
			return err
		}
		timestamp, err := readLayoutTimestamp(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "timestamp must be a non-negative number")
		}
		view, err := detectSourceLayout(ctx, dbc, userID, videoID, timestamp)
		if err != nil {
			slog.Warn("detect source layout", "error", err, "video_id", videoID.String())
			view = templates.SourceLayoutPreviewView{Message: suggestionMessage(err)}
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.PatchElementTempl(templates.SourceLayoutPreview(view), datastar.WithSelectorID(templates.SourceLayoutPreviewID))
	}
}

func detectSourceLayout(ctx context.Context, dbc *db.DatabaseConnection, userID, videoID pgtype.UUID, timestamp float64) (view templates.SourceLayoutPreviewView, err error) {
	before, hadRow, err := loadSourceLayout(ctx, dbc, videoID)
	if err != nil {
		return view, err
	}
	defer func() {
		if restoreErr := restoreSourceLayout(ctx, dbc, videoID, before, hadRow); restoreErr != nil {
			slog.Error("restore source layout after preview", "error", restoreErr, "video_id", videoID.String())
			if err == nil {
				err = restoreErr
			}
		}
	}()
	text, err := callSuggestionTool(ctx, dbc, userID, "suggest_stack_layout", map[string]any{
		"video_id":  videoID.String(),
		"timestamp": timestamp,
	})
	if err != nil {
		return view, err
	}
	return sourceLayoutPreviewFromTool(text, timestamp)
}

func loadSourceLayout(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) (*db.GetStitchSourceLayoutRow, bool, error) {
	row, err := dbc.Queries(ctx).GetStitchSourceLayout(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return row, true, nil
}

// restoreSourceLayout puts the pre-preview row back when suggest_stack_layout
// wrote a confident layout. An unchanged row is left alone.
func restoreSourceLayout(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, before *db.GetStitchSourceLayoutRow, hadRow bool) error {
	after, err := dbc.Queries(ctx).GetStitchSourceLayout(ctx, videoID)
	afterMissing := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !afterMissing {
		return err
	}
	if !sourceLayoutChanged(before, hadRow, after, afterMissing) {
		return nil
	}
	if !hadRow {
		_, err = dbc.Queries(ctx).ClearStitchSourceLayout(ctx, videoID)
		return err
	}
	return dbc.Queries(ctx).UpsertStitchSourceLayout(ctx, &db.UpsertStitchSourceLayoutParams{
		VideoID:      videoID,
		Layout:       before.Layout,
		Confident:    before.Confident,
		FaceVerified: before.FaceVerified,
	})
}

func sourceLayoutChanged(before *db.GetStitchSourceLayoutRow, hadRow bool, after *db.GetStitchSourceLayoutRow, afterMissing bool) bool {
	if !hadRow {
		return !afterMissing
	}
	if afterMissing || after == nil || before == nil {
		return true
	}
	return !bytes.Equal(before.Layout, after.Layout) || before.Confident != after.Confident || before.FaceVerified != after.FaceVerified || !before.UpdatedAt.Time.Equal(after.UpdatedAt.Time) || before.UpdatedAt.Valid != after.UpdatedAt.Valid
}

func sourceLayoutPreviewFromTool(text string, timestamp float64) (templates.SourceLayoutPreviewView, error) {
	var payload struct {
		Layout    stitch.TeaserLayout `json:"layout"`
		Confident bool                `json:"confident"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		return templates.SourceLayoutPreviewView{}, err
	}
	view := templates.SourceLayoutPreviewView{Timestamp: timestamp, Confident: payload.Confident}
	for _, crop := range payload.Layout.Crops {
		if crop.Width <= 0 || crop.Height <= 0 {
			continue
		}
		view.Crops = append(view.Crops, templates.LayoutCropView{
			Name: crop.Name, X: crop.X, Y: crop.Y, W: crop.Width, H: crop.Height,
		})
	}
	if len(view.Crops) == 0 {
		return view, errors.New("no crops in the suggested layout")
	}
	return view, nil
}

func readLayoutTimestamp(c echo.Context) (float64, error) {
	ct := c.Request().Header.Get(echo.HeaderContentType)
	if strings.Contains(ct, "application/json") {
		var body struct {
			Timestamp *float64 `json:"timestamp"`
		}
		dec := json.NewDecoder(c.Request().Body)
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			return 0, errBadTimestamp
		}
		if body.Timestamp == nil {
			return 0, nil
		}
		if err := finiteTimestamp(*body.Timestamp); err != nil {
			return 0, err
		}
		return *body.Timestamp, nil
	}
	raw := strings.TrimSpace(c.FormValue("timestamp"))
	if raw == "" {
		raw = strings.TrimSpace(c.QueryParam("timestamp"))
	}
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, errBadTimestamp
	}
	if err = finiteTimestamp(v); err != nil {
		return 0, err
	}
	return v, nil
}

var errBadTimestamp = errors.New("timestamp must be a non-negative number")

func finiteTimestamp(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return errBadTimestamp
	}
	return nil
}

func callSuggestionTool(ctx context.Context, dbc *db.DatabaseConnection, userID pgtype.UUID, name string, args map[string]any) (string, error) {
	if dbc == nil || dbc.Pool == nil {
		return "", errors.New("a database is required")
	}
	session, err := mcp.LocalSession(ctx, dbc, userID)
	if err != nil {
		return "", err
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "", err
	}
	text := toolResultText(result)
	if result.IsError {
		text = strings.TrimSpace(text)
		if text == "" {
			text = name + " failed"
		}
		return "", errors.New(text)
	}
	return text, nil
}

func toolResultText(result *mcpsdk.CallToolResult) string {
	if result == nil {
		return ""
	}
	var b strings.Builder
	for _, content := range result.Content {
		if text, ok := content.(*mcpsdk.TextContent); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

func suggestionMessage(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	lower := strings.ToLower(msg)
	if msg == "" || strings.Contains(lower, "sqlstate") || strings.Contains(lower, "syntax error") || strings.Contains(lower, "password") {
		return "Suggestion failed."
	}
	return msg
}
