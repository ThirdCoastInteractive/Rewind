package stitch_api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/encode"
	rewindmcp "thirdcoast.systems/rewind/internal/mcp"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/storage"
)

type captionPreviewSignal struct {
	Revision       *int64  `json:"revision"`
	TimeSeconds    float64 `json:"time_seconds"`
	CanvasWidth    int     `json:"canvas_width"`
	CanvasHeight   int     `json:"canvas_height"`
	CaptionIDsText string  `json:"caption_ids_text"`
	Caption        struct {
		PresetID   string              `json:"preset_id"`
		PresetName string              `json:"preset_name"`
		MaxChars   int                 `json:"max_chars_per_line"`
		MaxLines   int                 `json:"max_lines"`
		ChunkWords int                 `json:"chunk_words"`
		Animation  string              `json:"animation"`
		Custom     stitch.CaptionStyle `json:"custom_style"`
	} `json:"caption"`
}

func registerCaptionPreviewRoutes(e *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	e.POST("/stitch/projects/:id/captions/preset", captionPresetLoad(sm, dbc))
	e.POST("/stitch/projects/:id/captions/save-preset", captionPresetSave(sm, dbc))
	e.POST("/stitch/projects/:id/captions/cue-prev", captionStyleAction(sm, dbc, "cue-prev"))
	e.POST("/stitch/projects/:id/captions/cue-next", captionStyleAction(sm, dbc, "cue-next"))
	e.POST("/stitch/projects/:id/captions/dry-run", captionStyleAction(sm, dbc, "dry-run"))
	e.POST("/stitch/projects/:id/captions/apply", captionStyleAction(sm, dbc, "apply"))
	e.POST("/stitch/projects/:id/captions/preview", captionStyleAction(sm, dbc, "preview"))
}

func captionPresetLoad(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		var sig captionPreviewSignal
		if err := datastar.ReadSignals(c.Request(), &sig); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid caption preset signal")
		}
		if sig.Revision == nil || *sig.Revision < 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "project revision is required")
		}
		if strings.TrimSpace(sig.Caption.PresetID) == "" {
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchSignals([]byte(`{}`))
		}
		var name, showID string
		var raw []byte
		if err := dbc.QueryRow(c.Request().Context(), `SELECT name,coalesce(show_creator_id::text,''),style FROM caption_presets WHERE id=$1 AND created_by=$2`, sig.Caption.PresetID, owner).Scan(&name, &showID, &raw); err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "caption preset not found")
		}
		var style stitch.CaptionStyle
		if err := json.Unmarshal(raw, &style); err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "caption preset is invalid")
		}
		sig.Caption.Custom = style
		sig.Caption.MaxLines = style.MaxLines
		sig.Caption.MaxChars = style.MaxCharsPerLine
		sig.Caption.ChunkWords = style.ChunkWords
		sig.Caption.Animation = style.Animation
		project, err := editorID(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid project")
		}
		if sig.Revision == nil || *sig.Revision < 0 || math.IsNaN(sig.TimeSeconds) || math.IsInf(sig.TimeSeconds, 0) || sig.TimeSeconds < 0 || sig.TimeSeconds > 24*60*60 {
			return echo.NewHTTPError(http.StatusBadRequest, "revision and a bounded nonnegative frame time are required")
		}
		opts := captionOptionsFromSignal(sig)
		op, err := stitch.NewTeaserCaptionOperation(opts, "", "")
		if err != nil {
			return captionStyleFeedback(c, "Invalid caption style: "+err.Error(), "", *sig.Revision, nil)
		}
		op.Type = "style_teaser_captions"
		result, err := stitch.NewStore(dbc).DryRun(c.Request().Context(), owner, project, *sig.Revision, []stitch.Operation{op})
		if err != nil {
			return captionStyleFeedback(c, "Caption preview could not be prepared: "+err.Error(), "", -1, nil)
		}
		assetURL, err := renderCaptionPreview(c, dbc, owner, project, *sig.Revision, sig.TimeSeconds, result.Document)
		if err != nil {
			return captionStyleFeedback(c, "Caption preview failed: "+err.Error(), "", -1, nil)
		}
		patch, err := json.Marshal(map[string]any{"caption": map[string]any{"custom_style": style, "max_lines": style.MaxLines, "max_chars_per_line": style.MaxCharsPerLine, "chunk_words": style.ChunkWords, "animation": style.Animation, "preset_name": name, "show_creator_id": showID}})
		if err != nil {
			return err
		}
		presets, err := captionPresetOptions(c.Request().Context(), dbc, owner)
		if err != nil {
			return err
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := sse.PatchSignals(patch); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.StitchCaptionPresetChips(c.Param("id"), presets, sig.Caption.PresetID), datastar.WithSelectorID("stitch-caption-presets")); err != nil {
			return err
		}
		return captionStyleFeedbackOnSSE(sse, "Preset loaded and previewed.", assetURL, result.Revision, result.ChangedIDs)
	}
}

func captionStyleAction(sm *auth.SessionManager, dbc *db.DatabaseConnection, action string) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, username, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid project")
		}
		var sig captionPreviewSignal
		if err := datastar.ReadSignals(c.Request(), &sig); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid caption style signals")
		}
		if sig.Revision == nil || *sig.Revision < 0 || math.IsNaN(sig.TimeSeconds) || math.IsInf(sig.TimeSeconds, 0) || sig.TimeSeconds < 0 || sig.TimeSeconds > 24*60*60 {
			return echo.NewHTTPError(http.StatusBadRequest, "revision and a bounded nonnegative frame time are required")
		}
		if action == "apply" && (c.Request().Header.Get("Sec-Fetch-Site") == "cross-site") {
			return echo.NewHTTPError(http.StatusForbidden, "cross-site apply rejected")
		}
		opts := captionOptionsFromSignal(sig)
		op, err := stitch.NewTeaserCaptionOperation(opts, "", "")
		if err != nil {
			return captionStyleFeedback(c, "Invalid caption style: "+err.Error(), "", *sig.Revision, nil)
		}
		op.Type = "style_teaser_captions"
		store := stitch.NewStore(dbc)
		result, err := store.DryRun(c.Request().Context(), owner, project, *sig.Revision, []stitch.Operation{op})
		if err != nil {
			return captionStyleFeedback(c, "Caption style could not be applied: "+err.Error(), "", -1, nil)
		}
		switch action {
		case "dry-run":
			return captionStyleFeedback(c, fmt.Sprintf("Dry run passed. %d timeline items will change; no project data or jobs were written.", len(result.ChangedIDs)), "", result.Revision, result.ChangedIDs)
		case "apply":
			key, err := serverOperationKey(c.Request(), "")
			if err != nil {
				return echo.NewHTTPError(http.StatusBadRequest, err.Error())
			}
			actor := stitch.Actor{Kind: "user", ID: owner.String(), Name: username}
			applied, err := store.Commit(c.Request().Context(), owner, project, *sig.Revision, key, actor, "Style teaser captions", []stitch.Operation{op})
			if err != nil {
				return captionStyleFeedback(c, "Caption style could not be saved: "+err.Error(), "", -1, nil)
			}
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			if err := sse.PatchSignals([]byte(`{"revision":` + strconv.FormatInt(applied.Revision, 10) + `}`)); err != nil {
				return err
			}
			return sse.PatchElementTempl(templates.StitchCaptionPreviewFeedback("Caption style saved.", applied.Revision, applied.ChangedIDs), datastar.WithSelectorID("stitch-caption-feedback"))
		case "preview":
			assetURL, err := renderCaptionPreview(c, dbc, owner, project, *sig.Revision, sig.TimeSeconds, result.Document)
			if err != nil {
				return captionStyleFeedback(c, "Caption preview failed: "+err.Error(), "", -1, nil)
			}
			if strings.TrimSpace(sig.Caption.PresetID) == "" {
				presets, err := captionPresetOptions(c.Request().Context(), dbc, owner)
				if err != nil {
					return err
				}
				sse := datastar.NewSSE(c.Response().Writer, c.Request())
				if err := sse.PatchElementTempl(templates.StitchCaptionPresetChips(c.Param("id"), presets, ""), datastar.WithSelectorID("stitch-caption-presets")); err != nil {
					return err
				}
				return captionStyleFeedbackOnSSE(sse, "Preview ready.", assetURL, *sig.Revision, result.ChangedIDs)
			}
			return captionStyleFeedback(c, "Preview ready.", assetURL, *sig.Revision, result.ChangedIDs)
		case "cue-prev", "cue-next":
			targetUS, ok := adjacentCaptionStart(result.Document.Captions, int64(math.Round(sig.TimeSeconds*1_000_000)), action == "cue-next")
			if !ok {
				return captionStyleFeedback(c, "No caption cues are available to navigate.", "", *sig.Revision, result.ChangedIDs)
			}
			assetURL, err := renderCaptionPreview(c, dbc, owner, project, *sig.Revision, float64(targetUS)/1_000_000, result.Document)
			if err != nil {
				return captionStyleFeedback(c, "Caption preview failed: "+err.Error(), "", -1, nil)
			}
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			patch, _ := json.Marshal(map[string]any{"time_seconds": float64(targetUS) / 1_000_000})
			if err := sse.PatchSignals(patch); err != nil {
				return err
			}
			return captionStyleFeedbackOnSSE(sse, "Preview moved to the adjacent cue.", assetURL, *sig.Revision, result.ChangedIDs)
		default:
			return echo.NewHTTPError(http.StatusBadRequest, "unknown caption style action")
		}
	}
}

func adjacentCaptionStart(captions []stitch.Caption, frameUS int64, next bool) (int64, bool) {
	starts := make([]int64, 0, len(captions))
	for _, caption := range captions {
		if caption.EndUS > caption.StartUS {
			starts = append(starts, caption.StartUS)
		}
	}
	sort.Slice(starts, func(i, j int) bool { return starts[i] < starts[j] })
	if len(starts) == 0 {
		return 0, false
	}
	unique := starts[:1]
	for _, start := range starts[1:] {
		if start != unique[len(unique)-1] {
			unique = append(unique, start)
		}
	}
	starts = unique
	if next {
		for _, start := range starts {
			if start > frameUS {
				return start, true
			}
		}
		return starts[len(starts)-1], true
	}
	for i := len(starts) - 1; i >= 0; i-- {
		if starts[i] < frameUS {
			return starts[i], true
		}
	}
	return starts[0], true
}

func captionPresetOptions(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID) ([]templates.StitchCaptionPresetOption, error) {
	rows, err := sqlcQueries(dbc).CaptionPreviewCaptionPresetOptionsArgs(ctx, owner)
	if err != nil {
		return nil, err
	}
	presets := make([]templates.StitchCaptionPresetOption, 0)
	for _, sqlcRow := range rows {
		var option templates.StitchCaptionPresetOption
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&option.ID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&option.Name, sqlcRow.Name); err != nil {
				return err
			}
			if err := sqlcAssign(&option.ShowCreatorID, sqlcRow.Coalesce); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		presets = append(presets, option)
	}
	return presets, err
}

func captionPresetSave(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		var sig captionPreviewSignal
		if err := datastar.ReadSignals(c.Request(), &sig); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid caption preset signal")
		}
		if sig.Revision == nil || *sig.Revision < 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "project revision is required")
		}
		name := strings.TrimSpace(sig.Caption.PresetName)
		if name == "" || len(name) > 80 {
			return captionStyleFeedback(c, "Preset name must be 1–80 characters.", "", -1, nil)
		}
		style := sig.Caption.Custom
		style.MaxLines = sig.Caption.MaxLines
		style.MaxCharsPerLine = sig.Caption.MaxChars
		style.ChunkWords = sig.Caption.ChunkWords
		style.Animation = sig.Caption.Animation
		if err := stitch.ValidateCaptionStyle(style); err != nil {
			return captionStyleFeedback(c, "Invalid caption style: "+err.Error(), "", -1, nil)
		}
		if !stitch.CaptionFontKnown(style.Font) {
			return captionStyleFeedback(c, "Unknown caption font: "+style.Font, "", -1, nil)
		}
		style.Font = stitch.CanonicalCaptionFont(style.Font)
		raw, err := json.Marshal(style)
		if err != nil {
			return err
		}
		var collision bool
		if err := dbc.QueryRow(c.Request().Context(), `SELECT EXISTS(SELECT 1 FROM caption_presets WHERE created_by=$1 AND show_creator_id IS NULL AND lower(btrim(regexp_replace(name, '[-[:space:]]+', ' ', 'g')))=lower(btrim(regexp_replace($2, '[-[:space:]]+', ' ', 'g'))))`, owner, name).Scan(&collision); err != nil {
			return err
		}
		if collision {
			return captionStyleFeedback(c, "A preset with that name already exists. Choose another name.", "", -1, nil)
		}
		var id string
		if err := dbc.QueryRow(c.Request().Context(), `INSERT INTO caption_presets(created_by,name,style) VALUES($1,$2,$3) RETURNING id::text`, owner, name, raw).Scan(&id); err != nil {
			return captionStyleFeedback(c, "Preset could not be saved: "+err.Error(), "", -1, nil)
		}
		presets, err := captionPresetOptions(c.Request().Context(), dbc, owner)
		if err != nil {
			return err
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		patch, _ := json.Marshal(map[string]any{"caption": map[string]any{"preset_id": id}})
		if err := sse.PatchSignals(patch); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.StitchCaptionPresetChips(c.Param("id"), presets, id), datastar.WithSelectorID("stitch-caption-presets")); err != nil {
			return err
		}
		return captionStyleFeedbackOnSSE(sse, "Caption preset saved.", "", *sig.Revision, nil)
	}
}

func renderCaptionPreview(c echo.Context, dbc *db.DatabaseConnection, owner, project pgtype.UUID, revision int64, timeSeconds float64, document stitch.Document) (string, error) {
	frameUS := int64(math.Round(timeSeconds * 1_000_000))
	options := stitch.RenderOptions{Format: "png", Quality: "high", CaptionMode: "burn", Scope: "range", FrameTimeUS: frameUS, StartUS: frameUS, EndUS: frameUS + 1}
	snapshot, err := stitch.NewStore(dbc).FrameSnapshotDocument(c.Request().Context(), owner, project, revision, document, options)
	if err != nil {
		return "", err
	}
	fingerprint, err := stitch.CaptionFrameSourceFingerprint(c.Request().Context(), dbc, snapshot)
	if err != nil {
		return "", err
	}
	id, cached := stitch.CaptionFramePreviewCacheIDWithFingerprint(owner.String(), project.String(), fingerprint, revision, snapshot, frameUS)
	if cached {
		if assetURL, signErr := rewindmcp.SignStitchFrameURL(id, time.Now()); signErr == nil {
			return assetURL, nil
		}
	}
	exportsDir := strings.TrimSpace(os.Getenv("EXPORTS_DIR"))
	if exportsDir == "" {
		exportsDir = "/exports"
	}
	png, err := encode.RenderCanonicalFrame(c.Request().Context(), dbc.Queries(c.Request().Context()), exportsDir, storage.MediaRoot(), snapshot, frameUS)
	if err != nil {
		return "", err
	}
	id, err = stitch.CacheCaptionFramePreviewForViewerWithFingerprint(owner.String(), project.String(), fingerprint, revision, snapshot, frameUS, png)
	if err != nil {
		return "", err
	}
	return rewindmcp.SignStitchFrameURL(id, time.Now())
}

func captionOptionsFromSignal(sig captionPreviewSignal) stitch.TeaserCaptionOptions {
	style := "basic"
	ids := make([]string, 0)
	for _, id := range strings.Split(sig.CaptionIDsText, ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	custom := sig.Caption.Custom
	if custom.Background == "" {
		custom.Background = "#000000"
	}
	custom.MaxLines = sig.Caption.MaxLines
	custom.MaxCharsPerLine = sig.Caption.MaxChars
	custom.ChunkWords = sig.Caption.ChunkWords
	custom.Animation = sig.Caption.Animation
	opts := stitch.TeaserCaptionOptions{CaptionIDs: ids, Style: style, MaxLines: sig.Caption.MaxLines, MaxCharsPerLine: sig.Caption.MaxChars, ChunkWords: sig.Caption.ChunkWords, CanvasWidth: sig.CanvasWidth, CanvasHeight: sig.CanvasHeight, PresetStyle: &custom}
	return opts
}

func captionStyleFeedback(c echo.Context, message, assetURL string, revision int64, changed []string) error {
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return captionStyleFeedbackOnSSE(sse, message, assetURL, revision, changed)
}

func captionStyleFeedbackOnSSE(sse *datastar.ServerSentEventGenerator, message, assetURL string, revision int64, changed []string) error {
	if err := sse.PatchElementTempl(templates.StitchCaptionPreviewFeedback(message, revision, changed), datastar.WithSelectorID("stitch-caption-feedback")); err != nil {
		return err
	}
	if err := sse.PatchElementTempl(templates.StitchCaptionFrame(assetURL), datastar.WithSelectorID("caption-preview")); err != nil {
		return err
	}
	return nil
}
