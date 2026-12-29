package stitch_api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
	"thirdcoast.systems/rewind/internal/discarditem"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/audiobeds"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

// RegisterEditor registers canonical Stitch document, command, history, and event routes.
func RegisterEditor(e *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	registerEditorRenderRoutes(e, sm, dbc)
	RegisterEditorAlignment(e, sm, dbc)
	e.GET("/stitch/projects/:id/document", editorDocument(sm, dbc))
	e.GET("/stitch/projects/:id/inspector", editorInspector(sm, dbc))
	e.GET("/stitch/projects/:id/sources", editorSourceBrowser(sm, dbc))
	e.GET("/stitch/projects/:id/settings", editorSettingsFragment(sm, dbc))
	e.GET("/stitch/projects/:id/overlays", editorOverlayFragment(sm, dbc))
	e.POST("/stitch/projects/:id/copy", HandleCopyProject(sm, dbc))
	e.PUT("/stitch/projects/:id/youtube", editorYouTube(sm, dbc))
	e.POST("/stitch/projects/:id/commands", editorCommands(sm, dbc))
	e.POST("/stitch/projects/:id/proposal", confirmProposal(sm, dbc))
	e.POST("/stitch/projects/:id/undo", editorUndo(sm, dbc))
	e.POST("/stitch/projects/:id/redo", editorRedo(sm, dbc))
	e.POST("/stitch/projects/:id/exports/html", editorExportHTML(sm, dbc))
	e.GET("/stitch/projects/:id/render-jobs/html", editorRenderJobsHTML(sm, dbc))
	e.GET("/stitch/projects/:id/history", editorHistory(sm, dbc))
	e.GET("/stitch/projects/:id/events", editorEvents(sm, dbc))
	e.POST("/stitch/projects/:id/censor-audio", editorCensorAudioUpload(sm, dbc))
	registerEditorYouTubeHTML(e, sm, dbc)
	RegisterEditorSafeZoneHTML(e, sm, dbc)
}

type editorRequest struct {
	ExpectedRevision *int64             `json:"expected_revision"`
	OperationKey     string             `json:"operation_key"`
	Summary          string             `json:"summary"`
	Operations       []stitch.Operation `json:"operations"`
}
type editorResponse struct {
	stitch.Snapshot
	Resolved         []stitch.ResolvedSegment `json:"resolved"`
	ResolvedCaptions []stitch.Caption         `json:"resolved_captions"`
	ChangedIDs       []string                 `json:"changed_ids,omitempty"`
	EditID           pgtype.UUID              `json:"edit_id,omitempty"`
	Summary          string                   `json:"summary,omitempty"`
}

// editorSignals contains the small scalar fields submitted by the Stitch UI.
// The server translates these into the same typed operations used by MCP.
type editorSignals struct {
	BPM            float64  `json:"bpm" form:"bpm"`
	EndBPM         float64  `json:"end_bpm" form:"end_bpm"`
	BeatsPerBar    int      `json:"beats_per_bar" form:"beats_per_bar"`
	Revision       int64    `json:"expected_revision" form:"expected_revision"`
	Action         string   `json:"action" form:"action"`
	TargetID       string   `json:"target_id" form:"target_id"`
	BeforeID       string   `json:"before_id" form:"before_id"`
	IDs            string   `json:"ids" form:"ids"`
	Ripple         *bool    `json:"ripple" form:"ripple"`
	Text           string   `json:"text" form:"text"`
	Title          string   `json:"title" form:"title"`
	StartUS        int64    `json:"start_us" form:"start_us"`
	EndUS          int64    `json:"end_us" form:"end_us"`
	DeltaUS        int64    `json:"delta_us" form:"delta_us"`
	StartSeconds   float64  `json:"start_seconds" form:"start_seconds"`
	EndSeconds     float64  `json:"end_seconds" form:"end_seconds"`
	SplitSeconds   float64  `json:"split_seconds" form:"split_seconds"`
	LayoutMode     string   `json:"layout_mode" form:"layout_mode"`
	LayoutSplit    string   `json:"layout_split" form:"layout_split"`
	Crop0X         float64  `json:"crop0_x" form:"crop0_x"`
	Crop0Y         float64  `json:"crop0_y" form:"crop0_y"`
	Crop0Width     float64  `json:"crop0_width" form:"crop0_width"`
	Crop0Height    float64  `json:"crop0_height" form:"crop0_height"`
	Crop1X         float64  `json:"crop1_x" form:"crop1_x"`
	Crop1Y         float64  `json:"crop1_y" form:"crop1_y"`
	Crop1Width     float64  `json:"crop1_width" form:"crop1_width"`
	Crop1Height    float64  `json:"crop1_height" form:"crop1_height"`
	Crop2X         float64  `json:"crop2_x" form:"crop2_x"`
	Crop2Y         float64  `json:"crop2_y" form:"crop2_y"`
	Crop2Width     float64  `json:"crop2_width" form:"crop2_width"`
	Crop2Height    float64  `json:"crop2_height" form:"crop2_height"`
	SourceType     string   `json:"source_type" form:"source_type"`
	SourceID       string   `json:"source_id" form:"source_id"`
	VideoID        string   `json:"video_id" form:"video_id"`
	SourceInUS     int64    `json:"source_in_us" form:"source_in_us"`
	DurationUS     int64    `json:"duration_us" form:"duration_us"`
	Language       string   `json:"language" form:"language"`
	CaptionStartUS int64    `json:"caption_start_us" form:"caption_start_us"`
	CaptionEndUS   int64    `json:"caption_end_us" form:"caption_end_us"`
	Width          int      `json:"width" form:"width"`
	Height         int      `json:"height" form:"height"`
	Kind           string   `json:"kind" form:"kind"`
	TrackID        string   `json:"track_id" form:"track_id"`
	Parameter      string   `json:"parameter" form:"parameter"`
	Automation     string   `json:"automation" form:"automation"`
	Mute           *bool    `json:"mute" form:"mute"`
	Solo           *bool    `json:"solo" form:"solo"`
	GainDB         *float64 `json:"gain_db" form:"gain_db"`
}

func editorHistoryRows(ctx context.Context, dbc *db.DatabaseConnection, owner, project pgtype.UUID) ([]stitch.Event, error) {
	return stitch.NewStore(dbc).History(ctx, owner, project, 0, 100)
}

func editorCensorConfig(ctx context.Context, document stitch.Document) string {
	runtimeDefault := censor.FromRuntime(ctx)
	options, err := stitch.ResolveProjectCensorSettings(document.Settings.Censor, nil, &runtimeDefault)
	if err != nil {
		return "null"
	}
	encoded, err := json.Marshal(options)
	if err != nil {
		return "null"
	}
	return string(encoded)
}

func editorReadOnly(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection, owner, project pgtype.UUID) bool {
	ctx := c.Request().Context()
	row, err := dbc.Queries(ctx).GetStitchProject(ctx, project)
	if err != nil || row == nil {
		return true
	}
	review, err := dbc.Queries(ctx).GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{ID: project, UserID: owner})
	if err != nil || review.ReviewStatus == stitch.ReviewReady {
		return true
	}
	admin := sm.GetAccessLevel(c.Request()) == auth.AccessAdmin
	granted := false
	if row.CreatedBy != owner && !admin {
		granted, _ = dbc.Queries(ctx).HasStitchEditorGrant(ctx, &db.HasStitchEditorGrantParams{ProjectID: project, UserID: owner})
	}
	return stitch.EditorReadOnly(owner, row.CreatedBy, granted, admin)
}

func editorPatch(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection, owner, project pgtype.UUID, snap stitch.Snapshot, localMutation ...bool) error {
	history, err := editorHistoryRows(c.Request().Context(), dbc, owner, project)
	if err != nil {
		// History uses ResolveOwner. A view-only viewer already passed ReadProject,
		// so that ErrNotFound is not a missing project and must not abort preview.
		if !errors.Is(err, stitch.ErrNotFound) || !editorReadOnly(c, sm, dbc, owner, project) {
			return err
		}
		history = nil
	}
	sources, sourceErr := discarditem.SourceIDs(c.Request().Context(), dbc, snap.Document)
	ownerScope, scopeErr := stitch.NewStore(dbc).ResolveOwner(c.Request().Context(), owner, project)
	if sourceErr == nil && scopeErr == nil {
		if records, listErr := discard.New(dbc.Pool).ListMany(c.Request().Context(), ownerScope.String(), sources); listErr == nil {
			ctx := templates.WithDiscardRecords(c.Request().Context(), records)
			c.SetRequest(c.Request().WithContext(ctx))
		}
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	readOnly := editorReadOnly(c, sm, dbc, owner, project)
	patches := []error{
		sse.PatchElementTempl(templates.StitchEffects(project.String(), snap.Revision, snap.Document, readOnly), datastar.WithSelectorID("stitch-effects")),
		sse.PatchElementTempl(templates.StitchEditorDocState(snap.Revision), datastar.WithSelectorID("stitch-doc-state")),
		sse.PatchElementTempl(templates.StitchWorkspaceTitle(snap.Document.Title), datastar.WithSelectorID("stitch-workspace-title")),
		sse.PatchElementTempl(templates.StitchEditorSegments(project.String(), snap.Revision, snap.Document, readOnly), datastar.WithSelectorID("stitch-segment-list")),
		sse.PatchElementTempl(templates.StitchEditorCaptions(project.String(), snap.Revision, snap.Document, readOnly), datastar.WithSelectorID("stitch-caption-list")),
		sse.PatchElementTempl(templates.StitchEditorLayers(project.String(), snap.Revision, snap.Document, readOnly), datastar.WithSelectorID("stitch-layer-list")),
		sse.PatchElementTempl(templates.StitchEditorCensorSummary(snap, editorCensorConfig(c.Request().Context(), snap.Document)), datastar.WithSelectorID("stitch-export-censor-summary")),
		sse.PatchElementTempl(templates.StitchEditorHistory(history), datastar.WithSelectorID("stitch-history-list")),
		sse.PatchElementTempl(templates.StitchEditorHistoryActions(project.String(), snap.Revision, readOnly), datastar.WithSelectorID("stitch-history-actions")),
	}
	for _, patchErr := range patches {
		if patchErr != nil {
			return patchErr
		}
	}
	selectedID := c.QueryParam("selected_id")
	if selectedID == "" {
		selectedID = c.Request().FormValue("target_id")
	}
	if selectedID != "" {
		if patchErr := sse.PatchElementTempl(templates.StitchEditorInspector(project.String(), snap.Revision, snap, selectedID, readOnly), datastar.WithSelectorID("stitch-inspector-content")); patchErr != nil {
			return patchErr
		}
	}
	if action := c.Request().FormValue("action"); action != "" {
		switch action {
		case "set_settings":
			if patchErr := sse.PatchElementTempl(templates.StitchSettingsFragment(project.String(), snap, audiobeds.List(), editorFontFamilies(), editorCensorConfig(c.Request().Context(), snap.Document), readOnly), datastar.WithSelectorID("stitch-settings-content")); patchErr != nil {
				return patchErr
			}
		case "update_caption_style":
			targetID := c.Request().FormValue("target_id")
			for _, caption := range snap.Document.Captions {
				if caption.ID == targetID {
					if patchErr := sse.PatchElementTempl(templates.StitchCaptionStyleForm(project.String(), snap.Revision, caption, editorFontFamilies(), readOnly), datastar.WithSelectorID("stitch-caption-style-container-"+targetID)); patchErr != nil {
						return patchErr
					}
					break
				}
			}
		case "upsert_overlay":
			targetID := c.Request().FormValue("target_id")
			if targetID == "" && len(snap.Document.Overlays) > 0 {
				targetID = snap.Document.Overlays[len(snap.Document.Overlays)-1].ID
			}
			if patchErr := sse.PatchElementTempl(templates.StitchOverlayEditor(project.String(), snap.Revision, snap.Document, targetID, readOnly, snap.Document.Width, snap.Document.Height), datastar.WithSelectorID("stitch-overlay-editor")); patchErr != nil {
				return patchErr
			}
		case "delete_overlay":
			if err := sse.PatchElements("", datastar.WithSelectorID("stitch-overlay-"+c.Request().FormValue("target_id")), datastar.WithModeRemove()); err != nil {
				return err
			}
		case "delete_caption":
			if err := sse.PatchElements("", datastar.WithSelectorID("stitch-caption-style-container-"+c.Request().FormValue("target_id")), datastar.WithModeRemove()); err != nil {
				return err
			}
		case "add_source":
			rows, err := dbc.Queries(c.Request().Context()).SearchSourcesForStitch(c.Request().Context(), &db.SearchSourcesForStitchParams{OwnerID: owner, SourceFilter: "all", Query: "", SortBy: "recent", Off: 0, Lim: 30})
			if err != nil {
				return err
			}
			if patchErr := sse.PatchElementTempl(templates.StitchEditorSources(project.String(), snap.Revision, rows, readOnly), datastar.WithSelectorID("stitch-source-list")); patchErr != nil {
				return patchErr
			}
		case "import_captions":
			if patchErr := sse.PatchElementTempl(templates.StitchEditorCaptionImport(project.String(), snap.Revision, snap.Document, readOnly), datastar.WithSelectorID("stitch-caption-import")); patchErr != nil {
				return patchErr
			}
		case "add_caption":
			if patchErr := sse.PatchElementTempl(templates.StitchEditorCaptionAdd(project.String(), snap.Revision, snap.Document, readOnly), datastar.WithSelectorID("stitch-add-caption")); patchErr != nil {
				return patchErr
			}
		case "set_canvas":
			if patchErr := sse.PatchElementTempl(templates.StitchEditorCanvas(project.String(), snap.Revision, snap.Document, readOnly), datastar.WithSelectorID("stitch-canvas-editor")); patchErr != nil {
				return patchErr
			}
		}
	}
	if c.Request().Method == http.MethodPost && (strings.HasSuffix(c.Request().URL.Path, "/commands") || strings.HasSuffix(c.Request().URL.Path, "/undo") || strings.HasSuffix(c.Request().URL.Path, "/redo")) {
		timeline, timelineErr := LiveTimeline(c.Request().Context(), dbc, owner, project, snap.Document)
		previewError, clearPreview := stitch.PreviewClientMessage(timelineErr)
		if clearPreview {
			timeline = stitch.Timeline{}
		}
		if patchErr := sse.PatchElementTempl(templates.StitchEditorTimeline(timeline), datastar.WithSelectorID("stitch-timeline")); patchErr != nil {
			return patchErr
		}
		if patchErr := sse.PatchElementTempl(templates.StitchLivePreview(snap.Revision, timeline, previewError, snap.Document.Width, snap.Document.Height), datastar.WithSelectorID("stitch-live-preview")); patchErr != nil {
			return patchErr
		}
	}
	// Advance only hidden revision fields on the originating tab. This keeps
	// unsaved form values intact while making subsequent commands current. Remote
	// project events leave existing form baselines untouched so drafts conflict.
	if len(localMutation) > 0 && localMutation[0] {
		return sse.PatchElementTempl(templates.StitchEditorRevisionField(snap.Revision), datastar.WithSelector("[data-editor-revision-field]"), datastar.WithModeReplace())
	}
	return nil
}

func editorInspector(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		snap, err := ReadProject(c, dbc, owner, project)
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		selectedID := strings.TrimSpace(c.QueryParam("selected_id"))
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchEditorInspector(project.String(), snap.Revision, snap, selectedID, editorReadOnly(c, sm, dbc, owner, project)), datastar.WithSelectorID("stitch-inspector-content"))
	}
}

func editorSettingsFragment(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		snap, err := ReadProject(c, dbc, owner, project)
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchSettingsFragment(project.String(), snap, audiobeds.List(), editorFontFamilies(), editorCensorConfig(c.Request().Context(), snap.Document), editorReadOnly(c, sm, dbc, owner, project)), datastar.WithSelectorID("stitch-settings-content"))
	}
}

func editorFontFamilies() []string {
	fonts := make([]string, 0)
	for _, face := range typefaces.Installed() {
		fonts = append(fonts, face.Family)
	}
	return fonts
}

func editorOverlayFragment(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		snap, err := ReadProject(c, dbc, owner, project)
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchOverlayEditor(project.String(), snap.Revision, snap.Document, c.QueryParam("selected_id"), editorReadOnly(c, sm, dbc, owner, project), snap.Document.Width, snap.Document.Height), datastar.WithSelectorID("stitch-overlay-editor"))
	}
}

func editorSourceBrowser(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		snap, err := ReadProject(c, dbc, owner, project)
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		var querySignals struct {
			Query string `json:"source_query"`
		}
		_ = datastar.ReadSignals(c.Request(), &querySignals)
		rows, err := dbc.Queries(c.Request().Context()).SearchSourcesForStitch(c.Request().Context(), &db.SearchSourcesForStitchParams{OwnerID: owner, SourceFilter: "all", Query: querySignals.Query, SortBy: "recent", Off: 0, Lim: 30})
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchEditorSources(project.String(), snap.Revision, rows, editorReadOnly(c, sm, dbc, owner, project)), datastar.WithSelectorID("stitch-source-list"))
	}
}

func editorUIError(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection, owner, project pgtype.UUID, cause error) error {
	message := cause.Error()
	var conflict *stitch.ConflictError
	if errors.As(cause, &conflict) {
		latest, readErr := ReadProject(c, dbc, owner, project)
		if readErr == nil {
			message = fmt.Sprintf("Revision conflict. The stale command was not applied. The editor has been refreshed to revision %d; review the latest state before editing further.", latest.Revision)
			if patchErr := editorConflictPatch(c, sm, dbc, owner, project, latest); patchErr != nil {
				return patchErr
			}
		} else {
			message = fmt.Sprintf("Revision conflict at revision %d. The stale command was not applied. The latest project state could not be loaded; reload the editor before continuing.", conflict.CurrentRevision)
		}
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchEditorError(project.String(), message), datastar.WithSelectorID("stitch-editor-error"))
}

func editorConflictPatch(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection, owner, project pgtype.UUID, snap stitch.Snapshot) error {
	request := c.Request().Clone(c.Request().Context())
	request.Method = http.MethodPost
	request.Body = http.NoBody
	request.ContentLength = 0
	request.Form = nil
	request.PostForm = nil
	request.URL = new(url.URL)
	*request.URL = *c.Request().URL
	request.URL.RawQuery = ""
	request.URL.Path = strings.TrimSuffix(request.URL.Path, "/")
	if index := strings.LastIndex(request.URL.Path, "/"); index >= 0 {
		request.URL.Path = request.URL.Path[:index] + "/commands"
	}
	selectedID := c.Request().URL.Query().Get("selected_id")
	if selectedID == "" {
		selectedID = c.Request().FormValue("target_id")
	}
	query := request.URL.Query()
	query.Set("selected_id", selectedID)
	request.URL.RawQuery = query.Encode()
	c.SetRequest(request)
	if err := editorPatch(c, sm, dbc, owner, project, snap, true); err != nil {
		return err
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	readOnly := editorReadOnly(c, sm, dbc, owner, project)
	for _, patchErr := range []error{
		sse.PatchElementTempl(templates.StitchSettingsFragment(project.String(), snap, audiobeds.List(), editorFontFamilies(), editorCensorConfig(c.Request().Context(), snap.Document), readOnly), datastar.WithSelectorID("stitch-settings-content")),
		sse.PatchElementTempl(templates.StitchEditorCanvas(project.String(), snap.Revision, snap.Document, readOnly), datastar.WithSelectorID("stitch-canvas-editor")),
		sse.PatchElementTempl(templates.StitchOverlayEditor(project.String(), snap.Revision, snap.Document, selectedID, readOnly, snap.Document.Width, snap.Document.Height), datastar.WithSelectorID("stitch-overlay-editor")),
	} {
		if patchErr != nil {
			return patchErr
		}
	}
	for _, caption := range snap.Document.Captions {
		if caption.ID == selectedID {
			return sse.PatchElementTempl(templates.StitchCaptionStyleForm(project.String(), snap.Revision, caption, editorFontFamilies(), readOnly), datastar.WithSelectorID("stitch-caption-style-container-"+selectedID))
		}
	}
	return nil
}

func editorOperation(signals editorSignals) (stitch.Operation, string, error) {
	switch strings.TrimSpace(signals.Action) {
	case "remove_segment":
		ids := make([]string, 0, 1)
		for _, id := range strings.Split(signals.IDs, ",") {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			return stitch.Operation{Type: "remove_segment", IDs: ids, Ripple: signals.Ripple}, "Remove segments", nil
		}
		return stitch.Operation{Type: "remove_segment", TargetID: signals.TargetID, Ripple: signals.Ripple}, "Remove segment", nil
	case "duplicate_segment":
		return stitch.Operation{Type: "duplicate_segment", TargetID: signals.TargetID}, "Duplicate segment", nil
	case "delete_caption":
		return stitch.Operation{Type: "delete_caption", TargetID: signals.TargetID}, "Remove caption", nil
	case "delete_overlay":
		return stitch.Operation{Type: "delete_overlay", TargetID: signals.TargetID}, "Remove layer", nil
	case "set_title":
		return stitch.Operation{Type: "set_title", Title: signals.Title}, "Change project title", nil
	case "set_canvas":
		return stitch.Operation{Type: "set_canvas", Width: signals.Width, Height: signals.Height}, "Change canvas", nil
	case "reorder_segments":
		return stitch.Operation{Type: "reorder_segments", TargetID: signals.TargetID, BeforeID: signals.BeforeID}, "Reorder segment", nil
	case "add_source":
		segmentType := signals.SourceType
		if segmentType == "clip" {
			segmentType = "clip"
		} else if segmentType == "stitch" {
			segmentType = "stitch"
		} else {
			segmentType = "video"
		}
		segment := &stitch.Segment{Type: segmentType, SourceInUS: signals.SourceInUS, DurationUS: signals.DurationUS}
		if signals.SourceType == "clip" {
			segment.ClipID, segment.VideoID = signals.SourceID, signals.VideoID
		} else if signals.SourceType == "stitch" {
			segment.ExportJobID = signals.SourceID
		} else {
			segment.VideoID = signals.VideoID
		}
		return stitch.Operation{Type: "insert_segment", Segment: segment}, "Add source", nil
	case "trim_segment":
		return stitch.Operation{Type: "trim_segment", TargetID: signals.TargetID, StartUS: int64(math.Round(signals.StartSeconds * 1e6)), EndUS: int64(math.Round(signals.EndSeconds * 1e6))}, "Trim segment", nil
	case "split_segment":
		delta := signals.DeltaUS
		if delta == 0 {
			delta = int64(math.Round(signals.SplitSeconds * 1e6))
		}
		return stitch.Operation{Type: "split_segment", TargetID: signals.TargetID, DeltaUS: delta}, "Split segment", nil
	case "set_audio_range":
		start, end, ok := editorRangeUS(signals)
		if !ok {
			return stitch.Operation{}, "", fmt.Errorf("sound range must be a finite time")
		}
		return stitch.Operation{Type: "set_audio_range", TargetID: signals.TargetID, StartUS: start, EndUS: end}, "Set sound range", nil
	case "lock_audio":
		return stitch.Operation{Type: "lock_audio", TargetID: signals.TargetID}, "Lock sound to picture", nil
	case "split_edit":
		return stitch.Operation{Type: "split_edit", TargetID: signals.TargetID, DeltaUS: editorSignedDelta(signals)}, "Split edit", nil
	case "split_edit_j":
		mag := editorSplitMagnitude(signals)
		if mag == 0 {
			mag = 250_000
		}
		return stitch.Operation{Type: "split_edit", TargetID: signals.TargetID, DeltaUS: -mag}, "J-cut", nil
	case "split_edit_l":
		mag := editorSplitMagnitude(signals)
		if mag == 0 {
			mag = 250_000
		}
		return stitch.Operation{Type: "split_edit", TargetID: signals.TargetID, DeltaUS: mag}, "L-cut", nil
	case "slip_segment":
		return stitch.Operation{Type: "slip_segment", TargetID: signals.TargetID, DeltaUS: editorSignedDelta(signals)}, "Slip segment", nil
	case "roll_edit":
		return stitch.Operation{Type: "roll_edit", TargetID: signals.TargetID, DeltaUS: editorSignedDelta(signals)}, "Roll edit", nil
	case "slide_segment":
		return stitch.Operation{Type: "slide_segment", TargetID: signals.TargetID, DeltaUS: editorSignedDelta(signals)}, "Slide segment", nil
	case "upsert_censor_mark":
		start, end, ok := editorRangeUS(signals)
		if !ok {
			return stitch.Operation{}, "", fmt.Errorf("bleep range must be a finite time")
		}
		label := strings.TrimSpace(signals.Text)
		if label == "" {
			label = strings.TrimSpace(signals.Title)
		}
		return stitch.Operation{Type: "upsert_censor_mark", TargetID: signals.TargetID, StartUS: start, EndUS: end, Label: label}, "Bleep range", nil
	case "delete_censor_mark":
		return stitch.Operation{Type: "delete_censor_mark", TargetID: signals.TargetID}, "Remove bleep", nil
	case "set_segment_layout":
		layout := &stitch.TeaserLayout{Mode: signals.LayoutMode, Split: signals.LayoutSplit, Crops: []stitch.TeaserCrop{{X: signals.Crop0X, Y: signals.Crop0Y, Width: signals.Crop0Width, Height: signals.Crop0Height}}}
		if signals.LayoutMode == stitch.TeaserLayoutTwoSpeakers || signals.LayoutMode == stitch.TeaserLayoutScreenHosts || signals.LayoutMode == stitch.TeaserLayoutPictureInPicture {
			layout.Crops = append(layout.Crops, stitch.TeaserCrop{X: signals.Crop1X, Y: signals.Crop1Y, Width: signals.Crop1Width, Height: signals.Crop1Height})
		}
		if signals.LayoutMode == stitch.TeaserLayoutScreenHosts {
			layout.Crops = append(layout.Crops, stitch.TeaserCrop{X: signals.Crop2X, Y: signals.Crop2Y, Width: signals.Crop2Width, Height: signals.Crop2Height})
		}
		return stitch.Operation{Type: "set_segment_layout", TargetID: signals.TargetID, Layout: layout}, "Update segment layout", nil
	case "update_segment":
		return stitch.Operation{Type: "update_segment", TargetID: signals.TargetID, Title: signals.Text}, "Update segment", nil
	case "delete_effect":
		return stitch.Operation{Type: "delete_effect", TargetID: signals.TargetID}, "Remove visual effect", nil
	case "set_cut_transition":
		op := stitch.Operation{Type: "set_cut_transition", TargetID: signals.TargetID}
		if signals.Kind != "" {
			duration := int64(math.Round(signals.EndSeconds * 1e6))
			op.Transition = &stitch.Transition{Kind: signals.Kind, DurationUS: duration}
			if signals.Kind == stitch.TransitionFadeBlack {
				op.Transition.OutUS, op.Transition.InUS = duration/2, duration-duration/2
			}
		}
		return op, "Set cut transition", nil
	case "update_caption":
		return stitch.Operation{Type: "upsert_caption", TargetID: signals.TargetID}, "Update caption", nil
	case "add_caption":
		return stitch.Operation{Type: "upsert_caption", Caption: &stitch.Caption{SegmentID: signals.TargetID, Text: signals.Text, Language: "en", StartUS: signals.CaptionStartUS, EndUS: signals.CaptionEndUS}}, "Add caption", nil
	case "add_track":
		return stitch.Operation{Type: "add_track", Kind: signals.Kind, Title: signals.Text}, "Add track", nil
	case "remove_track":
		return stitch.Operation{Type: "remove_track", TargetID: signals.TargetID}, "Remove track", nil
	case "set_track":
		return stitch.Operation{Type: "set_track", TargetID: signals.TargetID, Title: signals.Text, Mute: signals.Mute, Solo: signals.Solo, GainDB: signals.GainDB}, "Set track", nil
	case "add_track_clip":
		if strings.TrimSpace(signals.VideoID) == "" || signals.DurationUS <= 0 {
			return stitch.Operation{}, "", fmt.Errorf("track clip needs a video and a duration")
		}
		return stitch.Operation{Type: "add_track_clip", TrackID: signals.TrackID, Kind: signals.Kind, Clip: &stitch.TrackClip{VideoID: signals.VideoID, SourceInUS: signals.SourceInUS, StartUS: signals.StartUS, DurationUS: signals.DurationUS}}, "Place track clip", nil
	case "remove_track_clip":
		return stitch.Operation{Type: "remove_track_clip", TargetID: signals.TargetID}, "Remove track clip", nil
	case "set_beat_grid":
		start, end, ok := editorRangeUS(signals)
		if !ok {
			return stitch.Operation{}, "", fmt.Errorf("beat grid times must be finite")
		}
		return stitch.Operation{Type: "set_beat_grid", StartUS: start, EndUS: end, BPM: signals.BPM, EndBPM: signals.EndBPM, BeatsPerBar: signals.BeatsPerBar, Kind: signals.Kind}, "Edit beat grid", nil
	case "set_automation":
		var points []stitch.AutomationPoint
		if strings.TrimSpace(signals.Automation) != "" {
			if err := json.Unmarshal([]byte(signals.Automation), &points); err != nil {
				return stitch.Operation{}, "", fmt.Errorf("automation must be a point list")
			}
		}
		return stitch.Operation{Type: "set_automation", TargetID: signals.TargetID, Parameter: signals.Parameter, Points: points}, "Set automation", nil
	case "set_eq":
		if signals.GainDB == nil {
			return stitch.Operation{}, "", fmt.Errorf("gain_db required")
		}
		return stitch.Operation{Type: "set_eq", TargetID: signals.TargetID, Parameter: signals.Parameter, GainDB: signals.GainDB}, "Set equalizer", nil
	default:
		return stitch.Operation{}, "", fmt.Errorf("unsupported editor action %q", signals.Action)
	}
}

func editorOptionalBool(raw string) *bool {
	switch strings.TrimSpace(raw) {
	case "true", "1":
		value := true
		return &value
	case "false", "0":
		value := false
		return &value
	default:
		return nil
	}
}

func editorRangeUS(signals editorSignals) (int64, int64, bool) {
	if signals.EndSeconds > 0 || signals.StartSeconds > 0 {
		if !finiteSeconds(signals.StartSeconds) || !finiteSeconds(signals.EndSeconds) {
			return 0, 0, false
		}
		return int64(math.Round(signals.StartSeconds * 1e6)), int64(math.Round(signals.EndSeconds * 1e6)), true
	}
	return signals.StartUS, signals.EndUS, true
}

func finiteSeconds(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func editorSignedDelta(signals editorSignals) int64 {
	if signals.DeltaUS != 0 {
		return signals.DeltaUS
	}
	if !finiteSeconds(signals.SplitSeconds) {
		return 0
	}
	return int64(math.Round(signals.SplitSeconds * 1e6))
}

func editorSplitMagnitude(signals editorSignals) int64 {
	mag := editorSignedDelta(signals)
	if mag < 0 {
		return -mag
	}
	return mag
}

func editorAppendStart(document stitch.Document, segment *stitch.Segment) {
	if segment == nil {
		return
	}
	var appendAt int64
	for _, existing := range document.Segments {
		if end := existing.StartUS + existing.DurationUS; end > appendAt {
			appendAt = end
		}
	}
	segment.StartUS = appendAt
}

func editorFormOperation(c echo.Context, signals editorSignals, snapshot stitch.Snapshot) (stitch.Operation, string, error) {
	form := c.Request().PostForm
	floatValue := func(key string) (float64, error) { return strconv.ParseFloat(form.Get(key), 64) }
	boolValue := func(key string) (bool, error) { return strconv.ParseBool(form.Get(key)) }
	captionTime := func(usKey, secondsKey string, current int64) (int64, error) {
		if form.Has(usKey) {
			return strconv.ParseInt(form.Get(usKey), 10, 64)
		}
		if form.Has(secondsKey) {
			seconds, err := strconv.ParseFloat(form.Get(secondsKey), 64)
			if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || math.Abs(seconds) > float64(math.MaxInt64)/1_000_000 {
				return 0, fmt.Errorf("%s must be a finite time in seconds", secondsKey)
			}
			return int64(math.Round(seconds * 1_000_000)), nil
		}
		return current, nil
	}
	switch signals.Action {
	case "update_caption":
		for _, existing := range snapshot.Document.Captions {
			if existing.ID != signals.TargetID {
				continue
			}
			caption := existing
			caption.Text = signals.Text
			var err error
			if caption.StartUS, err = captionTime("caption_start_us", "caption_start_seconds", caption.StartUS); err != nil {
				return stitch.Operation{}, "", err
			}
			if caption.EndUS, err = captionTime("caption_end_us", "caption_end_seconds", caption.EndUS); err != nil {
				return stitch.Operation{}, "", err
			}
			return stitch.Operation{Type: "upsert_caption", Caption: &caption}, "Update caption", nil
		}
		return stitch.Operation{}, "", fmt.Errorf("caption missing")
	case "upsert_effect":
		frames, err := strconv.Atoi(form.Get("length_frames"))
		if err != nil || frames <= 0 || frames > 1920 || snapshot.Document.FPS <= 0 {
			return stitch.Operation{}, "", fmt.Errorf("choose a positive effect length in frames")
		}
		return stitch.Operation{Type: "upsert_effect", Kind: signals.Kind, StartUS: signals.StartUS, LengthFrames: frames, Parameter: signals.Parameter}, "Apply visual effect", nil
	case "add_reaction_inset":
		clip := &stitch.TrackClip{VideoID: signals.VideoID, SourceInUS: signals.SourceInUS, StartUS: signals.StartUS, DurationUS: signals.DurationUS}
		return stitch.Operation{Type: "add_reaction_inset", TrackID: signals.TrackID, Clip: clip}, "Add reaction inset", nil
	case "add_caption":
		if signals.TargetID == "" || strings.TrimSpace(signals.Text) == "" || signals.CaptionEndUS <= signals.CaptionStartUS {
			return stitch.Operation{}, "", fmt.Errorf("caption segment, text, and a positive time range are required")
		}
		caption := stitch.Caption{SegmentID: signals.TargetID, Text: strings.TrimSpace(signals.Text), Language: "en", StartUS: signals.CaptionStartUS, EndUS: signals.CaptionEndUS}
		if len(snapshot.Document.Captions) > 0 {
			caption.Style = snapshot.Document.Captions[0].Style
		}
		return stitch.Operation{Type: "upsert_caption", Caption: &caption}, "Add caption", nil
	case "set_settings":
		settings := snapshot.Document.Settings
		settings.Quality, settings.Format, settings.Background = form.Get("quality"), form.Get("format"), form.Get("background")
		settings.CaptionMode, settings.CaptionFont = form.Get("caption_mode"), form.Get("caption_font")
		var err error
		if settings.AudioGain, err = floatValue("audio_gain"); err != nil {
			return stitch.Operation{}, "", err
		}
		choice := strings.TrimSpace(form.Get("censor_choice"))
		if choice == "" {
			choice = "default"
		}
		if choice != "default" && choice != "off" && choice != "silence" && choice != "tone" && choice != "pitch" && choice != "clip" {
			return stitch.Operation{}, "", fmt.Errorf("censor mode must be server default, off, silence, tone, pitch, or clip")
		}
		if choice == "default" {
			settings.Censor = nil
		} else {
			options := &censor.Options{Mode: "silence", Mask: form.Get("censor_mask"), Extra: form.Get("censor_extra"), Allow: form.Get("censor_allow"), Clip: form.Get("censor_clip"), Enabled: choice != "off"}
			if choice != "off" {
				options.Mode = choice
			}
			if form.Has("censor_moderate") {
				if options.Moderate, err = boolValue("censor_moderate"); err != nil {
					return stitch.Operation{}, "", err
				}
			}
			if options.Mild, err = boolValue("censor_mild"); err != nil {
				return stitch.Operation{}, "", err
			}
			if options.PadMS, err = floatValue("censor_pad_ms"); err != nil {
				return stitch.Operation{}, "", err
			}
			if options.ToneHz, err = floatValue("censor_tone_hz"); err != nil {
				return stitch.Operation{}, "", err
			}
			if form.Has("censor_pitch") {
				if options.Pitch, err = floatValue("censor_pitch"); err != nil {
					return stitch.Operation{}, "", err
				}
			}
			options.Normalize()
			settings.Censor = options
		}
		if form.Has("look_preset") {
			look, err := stitch.PictureLookFromForm(form)
			if err != nil {
				return stitch.Operation{}, "", err
			}
			if look.IsZero() {
				settings.Picture = nil
			} else {
				settings.Picture = &look
			}
		}
		return stitch.Operation{Type: "set_settings", Settings: &settings}, "Update project settings", nil
	case "upsert_overlay":
		overlay, err := overlayFromForm(form, snapshot.Document.Width, snapshot.Document.Height)
		if err != nil {
			return stitch.Operation{}, "", err
		}
		return stitch.Operation{Type: "upsert_overlay", TargetID: overlay.ID, Overlay: &overlay}, "Save overlay", nil
	case "update_caption_style":
		for i := range snapshot.Document.Captions {
			caption := snapshot.Document.Captions[i]
			if caption.ID != signals.TargetID {
				continue
			}
			var err error
			if caption.StartUS, err = captionTime("caption_start_us", "caption_start_seconds", caption.StartUS); err != nil {
				return stitch.Operation{}, "", err
			}
			if caption.EndUS, err = captionTime("caption_end_us", "caption_end_seconds", caption.EndUS); err != nil {
				return stitch.Operation{}, "", err
			}
			style := caption.Style
			style.Font, style.Color, style.Background = form.Get("style_font"), form.Get("style_color"), form.Get("style_background")
			style.OutlineColor, style.HighlightColor = form.Get("style_outline_color"), form.Get("style_highlight_color")
			style.HighlightMode, style.HighlightBG, style.Animation = form.Get("style_highlight_mode"), form.Get("style_highlight_bg"), form.Get("style_animation")
			if style.FontSize, err = strconv.ParseFloat(form.Get("style_font_size"), 64); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.OutlineWidth, err = strconv.ParseFloat(form.Get("style_outline_width"), 64); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.X, err = strconv.ParseFloat(form.Get("style_x"), 64); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.Y, err = strconv.ParseFloat(form.Get("style_y"), 64); err != nil {
				return stitch.Operation{}, "", err
			}
			if form.Has("style_position_set") {
				if style.PositionSet, err = strconv.ParseBool(form.Get("style_position_set")); err != nil {
					return stitch.Operation{}, "", err
				}
			} else {
				style.PositionSet = form.Has("style_x") || form.Has("style_y")
			}
			if style.Bold, err = strconv.ParseBool(form.Get("style_bold")); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.Italic, err = strconv.ParseBool(form.Get("style_italic")); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.WordHighlight, err = strconv.ParseBool(form.Get("style_word_highlight")); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.SafeArea, err = strconv.ParseBool(form.Get("style_safe_area")); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.Uppercase, err = strconv.ParseBool(form.Get("style_uppercase")); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.MaxLines, err = strconv.Atoi(form.Get("style_max_lines")); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.MaxCharsPerLine, err = strconv.Atoi(form.Get("style_max_chars")); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.LetterSpacing, err = strconv.ParseFloat(form.Get("style_letter_spacing"), 64); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.LineHeight, err = strconv.ParseFloat(form.Get("style_line_height"), 64); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.ChunkWords, err = strconv.Atoi(form.Get("style_chunk_words")); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.Shadow.Blur, err = strconv.ParseFloat(form.Get("style_shadow_blur"), 64); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.Shadow.DX, err = strconv.ParseFloat(form.Get("style_shadow_dx"), 64); err != nil {
				return stitch.Operation{}, "", err
			}
			if style.Shadow.DY, err = strconv.ParseFloat(form.Get("style_shadow_dy"), 64); err != nil {
				return stitch.Operation{}, "", err
			}
			style.Shadow.Color = form.Get("style_shadow_color")
			caption.Style = style
			return stitch.Operation{Type: "upsert_caption", TargetID: caption.ID, Caption: &caption}, "Update caption style", nil
		}
		return stitch.Operation{}, "", fmt.Errorf("caption not found")
	default:
		return stitch.Operation{}, "", fmt.Errorf("unsupported editor form action %q", signals.Action)
	}
}

func editorReadSignals(c echo.Context, signals *editorSignals) error {
	if strings.HasPrefix(c.Request().Header.Get(echo.HeaderContentType), "application/x-www-form-urlencoded") || strings.HasPrefix(c.Request().Header.Get(echo.HeaderContentType), "multipart/form-data") {
		if err := c.Request().ParseForm(); err != nil {
			return err
		}
		form := c.Request().PostForm
		if strings.TrimSpace(form.Get("expected_revision")) == "" {
			return fmt.Errorf("expected revision is required")
		}
		parseInt := func(key string) (int64, error) {
			raw := form.Get(key)
			if raw == "" {
				return 0, nil
			}
			return strconv.ParseInt(raw, 10, 64)
		}
		parseFloat := func(key string) (float64, error) {
			raw := form.Get(key)
			if raw == "" {
				return 0, nil
			}
			return strconv.ParseFloat(raw, 64)
		}
		var err error
		if signals.Revision, err = parseInt("expected_revision"); err != nil {
			return err
		}
		if signals.DeltaUS, err = parseInt("delta_us"); err != nil {
			return err
		}
		if signals.StartUS, err = parseInt("start_us"); err != nil {
			return err
		}
		if signals.EndUS, err = parseInt("end_us"); err != nil {
			return err
		}
		if signals.SourceInUS, err = parseInt("source_in_us"); err != nil {
			return err
		}
		if signals.DurationUS, err = parseInt("duration_us"); err != nil {
			return err
		}
		if signals.CaptionStartUS, err = parseInt("caption_start_us"); err != nil {
			return err
		}
		if signals.CaptionEndUS, err = parseInt("caption_end_us"); err != nil {
			return err
		}
		if form.Get("action") == "set_beat_grid" {
			if signals.BPM, err = parseFloat("bpm"); err != nil {
				return err
			}
			if signals.EndBPM, err = parseFloat("end_bpm"); err != nil {
				return err
			}
			if raw := form.Get("beats_per_bar"); raw != "" {
				if signals.BeatsPerBar, err = strconv.Atoi(raw); err != nil {
					return err
				}
			}
		}
		if signals.StartSeconds, err = parseFloat("start_seconds"); err != nil {
			return err
		}
		if signals.EndSeconds, err = parseFloat("end_seconds"); err != nil {
			return err
		}
		if signals.SplitSeconds, err = parseFloat("split_seconds"); err != nil {
			return err
		}
		if signals.Crop0X, err = parseFloat("crop0_x"); err != nil {
			return err
		}
		if signals.Crop0Y, err = parseFloat("crop0_y"); err != nil {
			return err
		}
		if signals.Crop0Width, err = parseFloat("crop0_width"); err != nil {
			return err
		}
		if signals.Crop0Height, err = parseFloat("crop0_height"); err != nil {
			return err
		}
		if signals.Crop1X, err = parseFloat("crop1_x"); err != nil {
			return err
		}
		if signals.Crop1Y, err = parseFloat("crop1_y"); err != nil {
			return err
		}
		if signals.Crop1Width, err = parseFloat("crop1_width"); err != nil {
			return err
		}
		if signals.Crop1Height, err = parseFloat("crop1_height"); err != nil {
			return err
		}
		if signals.Crop2X, err = parseFloat("crop2_x"); err != nil {
			return err
		}
		if signals.Crop2Y, err = parseFloat("crop2_y"); err != nil {
			return err
		}
		if signals.Crop2Width, err = parseFloat("crop2_width"); err != nil {
			return err
		}
		if signals.Crop2Height, err = parseFloat("crop2_height"); err != nil {
			return err
		}
		signals.Action, signals.TargetID, signals.Text, signals.Title = form.Get("action"), form.Get("target_id"), form.Get("text"), form.Get("title")
		signals.BeforeID = form.Get("before_id")
		if signals.Width, err = strconv.Atoi(form.Get("width")); err != nil && form.Get("width") != "" {
			return err
		}
		if signals.Height, err = strconv.Atoi(form.Get("height")); err != nil && form.Get("height") != "" {
			return err
		}
		signals.SourceType, signals.SourceID, signals.VideoID = form.Get("source_type"), form.Get("source_id"), form.Get("video_id")
		signals.Language = form.Get("language")
		signals.LayoutMode, signals.LayoutSplit = form.Get("layout_mode"), form.Get("layout_split")
		signals.Kind = form.Get("kind")
		signals.TrackID = form.Get("track_id")
		signals.Parameter = form.Get("parameter")
		signals.Automation = form.Get("automation")
		signals.Mute = editorOptionalBool(form.Get("mute"))
		signals.Solo = editorOptionalBool(form.Get("solo"))
		if raw := strings.TrimSpace(form.Get("gain_db")); raw != "" {
			gain, gainErr := strconv.ParseFloat(raw, 64)
			if gainErr != nil {
				return gainErr
			}
			signals.GainDB = &gain
		}
		return nil
	}
	return datastar.ReadSignals(c.Request(), signals)
}

func editorUser(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection) (pgtype.UUID, string, error) {
	uid, username, err := common.RequireSessionUser(c, sm)
	if err != nil {
		return uid, username, err
	}
	user, err := dbc.Queries(c.Request().Context()).SelectUserByID(c.Request().Context(), uid)
	if err != nil || user == nil || !user.Enabled {
		return pgtype.UUID{}, "", echo.NewHTTPError(http.StatusUnauthorized, "account disabled")
	}
	return uid, username, nil
}
func editorID(c echo.Context) (pgtype.UUID, error) { return common.RequireUUIDParam(c, "id") }
func editorJSON(c echo.Context, v any) error {
	c.Request().Body = http.MaxBytesReader(c.Response().Writer, c.Request().Body, 2<<20)
	dec := json.NewDecoder(c.Request().Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid request body")
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return echo.NewHTTPError(http.StatusBadRequest, "request body must contain one JSON value")
	}
	return nil
}
func snapshotJSON(s stitch.Snapshot) editorResponse {
	return editorResponse{Snapshot: s, Resolved: stitch.Resolve(s.Document), ResolvedCaptions: stitch.ResolvedCaptions(s.Document)}
}
func editorError(c echo.Context, err error) error {
	var ce *stitch.ConflictError
	var databaseError *pgconn.PgError
	switch {
	case errors.As(err, &databaseError) && databaseError.ConstraintName == "stitch_review_locked":
		return c.JSON(http.StatusConflict, map[string]string{"error": "Project is in review. Return it to working before editing."})
	case errors.As(err, &databaseError) && databaseError.ConstraintName == "stitch_approved_locked":
		return c.JSON(http.StatusConflict, map[string]any{"state": "approved", "allowed_action": "request_changes", "retryable": false, "error": stitch.ApprovedLockMessage})
	case errors.As(err, &databaseError):
		c.Logger().Error(err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "The editor could not save this request. Please retry."})
	case errors.As(err, &ce):
		return c.JSON(http.StatusConflict, map[string]any{"error": "revision conflict", "current_revision": ce.CurrentRevision})
	case errors.Is(err, stitch.ErrNotFound):
		return c.JSON(http.StatusNotFound, map[string]string{"error": "project not found"})
	case errors.Is(err, stitch.ErrDisabled):
		return c.JSON(http.StatusConflict, map[string]string{"error": "editor is disabled"})
	case errors.Is(err, stitch.ErrIdempotency):
		return c.JSON(http.StatusConflict, map[string]string{"error": "operation key was reused"})
	default:
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
}

func editorDocument(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		snap, err := ReadProject(c, dbc, owner, project)
		if err != nil {
			return editorError(c, err)
		}
		return editorPatch(c, sm, dbc, owner, project, snap)
	}
}
func editorCommands(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, username, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		if editorReadOnly(c, sm, dbc, owner, project) {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("project is read only"))
		}
		var signals editorSignals
		if err := editorReadSignals(c, &signals); err != nil {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("invalid editor fields"))
		}
		if signals.Action == "import_captions" {
			if signals.Revision < 0 || signals.TargetID == "" || strings.TrimSpace(signals.Language) == "" {
				return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("revision, segment and language are required"))
			}
			key, keyErr := serverOperationKey(c.Request(), "")
			if keyErr != nil {
				return editorUIError(c, sm, dbc, owner, project, keyErr)
			}
			result, importErr := stitch.NewStore(dbc).ImportCaptions(c.Request().Context(), owner, project, signals.Revision, key, stitch.Actor{Kind: "user", ID: owner.String(), Name: username}, signals.TargetID, signals.Language)
			if importErr != nil {
				return editorUIError(c, sm, dbc, owner, project, importErr)
			}
			return editorPatch(c, sm, dbc, owner, project, result.Snapshot, true)
		}
		var current stitch.Snapshot
		var currentLoaded bool
		loadCurrent := func() error {
			if currentLoaded {
				return nil
			}
			current, err = ReadProject(c, dbc, owner, project)
			currentLoaded = err == nil
			return err
		}
		var op stitch.Operation
		var summary string
		if signals.Action == "upsert_effect" || signals.Action == "add_reaction_inset" || signals.Action == "set_settings" || signals.Action == "upsert_overlay" || signals.Action == "update_caption_style" || signals.Action == "add_caption" || signals.Action == "update_caption" {
			if err := loadCurrent(); err != nil {
				return editorUIError(c, sm, dbc, owner, project, err)
			}
			op, summary, err = editorFormOperation(c, signals, current)
			if err != nil {
				return editorUIError(c, sm, dbc, owner, project, err)
			}
		} else {
			op, summary, err = editorOperation(signals)
			if err != nil {
				return editorUIError(c, sm, dbc, owner, project, err)
			}
			if signals.Action == "add_source" {
				if err := loadCurrent(); err != nil {
					return editorUIError(c, sm, dbc, owner, project, err)
				}
				editorAppendStart(current.Document, op.Segment)
			}
		}
		if signals.Action == "add_caption" {
			if err := loadCurrent(); err != nil {
				return editorUIError(c, sm, dbc, owner, project, err)
			}
			caption := op.Caption
			caption.Language = "en"
			if len(current.Document.Captions) > 0 {
				caption.Style = current.Document.Captions[0].Style
			}
			op.Caption = caption
		}
		key, keyErr := serverOperationKey(c.Request(), "")
		if keyErr != nil {
			return editorUIError(c, sm, dbc, owner, project, keyErr)
		}
		if signals.Revision < 0 || summary == "" {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("expected revision and action are required"))
		}
		actor := stitch.Actor{Kind: "user", ID: owner.String(), Name: username}
		result, err := stitch.NewStore(dbc).Commit(c.Request().Context(), owner, project, signals.Revision, key, actor, summary, []stitch.Operation{op})
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		return editorPatch(c, sm, dbc, owner, project, result.Snapshot, true)
	}
}
func editorHistoryMove(sm *auth.SessionManager, dbc *db.DatabaseConnection, redo bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, username, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		if editorReadOnly(c, sm, dbc, owner, project) {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("project is read only"))
		}
		var signals editorSignals
		if err := editorReadSignals(c, &signals); err != nil {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("invalid editor fields"))
		}
		key, keyErr := serverOperationKey(c.Request(), "")
		if keyErr != nil {
			return editorUIError(c, sm, dbc, owner, project, keyErr)
		}
		if signals.Revision < 0 {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("expected revision is required"))
		}
		actor := stitch.Actor{Kind: "user", ID: owner.String(), Name: username}
		store := stitch.NewStore(dbc)
		var result stitch.Result
		if redo {
			result, err = store.Redo(c.Request().Context(), owner, project, signals.Revision, key, actor, "Redo edit")
		} else {
			result, err = store.Undo(c.Request().Context(), owner, project, signals.Revision, key, actor, "Undo edit")
		}
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		return editorPatch(c, sm, dbc, owner, project, result.Snapshot, true)
	}
}
func editorUndo(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return editorHistoryMove(sm, dbc, false)
}
func editorRedo(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return editorHistoryMove(sm, dbc, true)
}
func editorHistory(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		after := int64(0)
		if raw := c.QueryParam("after_revision"); raw != "" {
			if _, scanErr := fmt.Sscan(raw, &after); scanErr != nil || after < 0 {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid after_revision"})
			}
		}
		limit := 100
		if raw := c.QueryParam("limit"); raw != "" {
			if _, scanErr := fmt.Sscan(raw, &limit); scanErr != nil || limit < 1 || limit > 100 {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "limit must be 1-100"})
			}
		}
		rows, err := stitch.NewStore(dbc).History(c.Request().Context(), owner, project, after, limit)
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchEditorHistory(rows), datastar.WithSelectorID("stitch-history-list"))
	}
}

func editorRenderJobsHTML(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		jobs, err := stitch.NewStore(dbc).ListRenderJobs(c.Request().Context(), owner, project)
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		uploads, err := stitchRenderUploadViews(c.Request().Context(), dbc, jobs)
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchEditorExportJobs(project.String(), jobs, uploads), datastar.WithSelectorID("stitch-export-list"))
	}
}

func editorExportHTML(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		fail := func(cause error, expectedRevision int64, renewToken bool) error {
			return editorExportUIError(c, sm, dbc, owner, project, cause, expectedRevision, renewToken)
		}
		if editorReadOnly(c, sm, dbc, owner, project) {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("project is read only"))
		}
		if err := c.Request().ParseForm(); err != nil {
			return fail(err, 0, true)
		}
		form := c.Request().PostForm
		revision, err := strconv.ParseInt(form.Get("expected_revision"), 10, 64)
		if err != nil || revision < 0 {
			return fail(fmt.Errorf("expected revision is required"), 0, true)
		}
		options := stitch.RenderOptions{Format: form.Get("format"), Quality: form.Get("quality"), CaptionMode: form.Get("caption_mode"), Scope: form.Get("scope")}
		if options.Scope == "" {
			options.Scope = "all"
		}
		if form.Has("start_seconds") || form.Has("end_seconds") {
			start, startErr := strconv.ParseFloat(defaultFormValue(form.Get("start_seconds"), "0"), 64)
			end, endErr := strconv.ParseFloat(defaultFormValue(form.Get("end_seconds"), "0"), 64)
			if startErr != nil {
				return fail(startErr, revision, true)
			}
			if endErr != nil {
				return fail(endErr, revision, true)
			}
			options.StartUS, options.EndUS = int64(math.Round(start*1e6)), int64(math.Round(end*1e6))
		} else {
			if options.StartUS, err = strconv.ParseInt(defaultFormValue(form.Get("start_us"), "0"), 10, 64); err != nil {
				return fail(err, revision, true)
			}
			if options.EndUS, err = strconv.ParseInt(defaultFormValue(form.Get("end_us"), "0"), 10, 64); err != nil {
				return fail(err, revision, true)
			}
		}
		wordHighlight := strings.TrimSpace(form.Get("word_highlight"))
		if wordHighlight != "" {
			if options.WordHighlight, err = strconv.ParseBool(wordHighlight); err != nil {
				return fail(err, revision, true)
			}
			options.WordHighlightSet = true
		}
		// Keep the explicit legacy form override available to API callers. The
		// browser form omits these fields and always uses the saved project choice.
		if form.Get("censor_override") == "override" {
			enabled, parseErr := strconv.ParseBool(defaultFormValue(form.Get("censor_enabled"), "false"))
			if parseErr != nil {
				return fail(parseErr, revision, true)
			}
			if enabled {
				opt := &censor.Options{Enabled: true, Mode: form.Get("censor_mode"), Mask: form.Get("censor_mask"), Extra: form.Get("censor_extra"), Allow: form.Get("censor_allow"), Clip: form.Get("censor_clip")}
				if opt.Moderate, err = strconv.ParseBool(defaultFormValue(form.Get("censor_moderate"), "false")); err != nil {
					return fail(err, revision, true)
				}
				if opt.Mild, err = strconv.ParseBool(defaultFormValue(form.Get("censor_mild"), "false")); err != nil {
					return fail(err, revision, true)
				}
				if opt.PadMS, err = strconv.ParseFloat(defaultFormValue(form.Get("censor_pad_ms"), "50"), 64); err != nil {
					return fail(err, revision, true)
				}
				if opt.ToneHz, err = strconv.ParseFloat(defaultFormValue(form.Get("censor_tone_hz"), "1000"), 64); err != nil {
					return fail(err, revision, true)
				}
				opt.Normalize()
				options.Censor = opt
			} else {
				options.Censor = &censor.Options{Enabled: false, Mode: "silence", Mask: "asterisks"}
			}
		}
		key := strings.TrimSpace(form.Get("operation_key"))
		if key == "" || len(key) > 200 {
			return fail(fmt.Errorf("export operation key is required"), revision, true)
		}
		parsedKey, keyErr := uuid.Parse(key)
		if keyErr != nil {
			return fail(fmt.Errorf("invalid export operation key"), revision, true)
		}
		key = parsedKey.String()
		operationRevision := revision
		if raw := strings.TrimSpace(form.Get("operation_revision")); raw != "" {
			operationRevision, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || operationRevision < 0 {
				return fail(fmt.Errorf("invalid export operation revision"), revision, true)
			}
		}
		store := stitch.NewStore(dbc)
		queuedRevision, existingOperation, err := store.RenderJobRevisionByOperationKey(c.Request().Context(), owner, project, key)
		if err != nil {
			return fail(err, revision, false)
		}
		var job stitch.RenderJob
		settingsRevision := revision
		settingsSaved := false
		if existingOperation {
			// QueueExport resolves this same key against its immutable options
			// before consulting current project/runtime defaults. Do not replay
			// mutable settings commits on a retry of a completed enqueue.
			job, err = store.QueueExport(c.Request().Context(), owner, project, queuedRevision, key, options)
		} else {
			snap, readErr := store.Get(c.Request().Context(), owner, project)
			if readErr != nil {
				return fail(readErr, revision, false)
			}
			if err := requireStitchDocumentSources(c, dbc, snap.Document, map[string]bool{}, 0); err != nil {
				return fail(err, snap.Revision, false)
			}
			// Resolve defaults only for the settings commit. Keep the original
			// omissions in options for immutable-job retry comparison.
			settingsOptions := stitch.ResolveRenderOptions(options, snap.Document)
			settings := stitch.Settings{Format: settingsOptions.Format, Quality: settingsOptions.Quality, CaptionMode: settingsOptions.CaptionMode}
			if editorExportSettingsNeedCommit(snap.Revision, operationRevision, snap.Document.Settings, settings) {
				actor := stitch.Actor{Kind: "user", ID: owner.String()}
				keyHash := sha256.Sum256([]byte(key))
				settingsKey := "export-settings:" + hex.EncodeToString(keyHash[:])
				result, saveErr := store.Commit(c.Request().Context(), owner, project, operationRevision, settingsKey, actor, "Save export settings", []stitch.Operation{{Type: "set_render_settings", Settings: &settings}})
				if saveErr != nil {
					idempotencyMismatch := errors.Is(saveErr, stitch.ErrIdempotency)
					var conflict *stitch.ConflictError
					if idempotencyMismatch {
						saveErr = fmt.Errorf("these export settings differ from the settings saved by the earlier request; submit again to save and queue them")
					}
					return fail(saveErr, snap.Revision, idempotencyMismatch || errors.As(saveErr, &conflict))
				}
				revision = result.Snapshot.Revision
				settingsSaved = true
			}
			settingsRevision = revision
			job, err = store.QueueExport(c.Request().Context(), owner, project, revision, key, options)
		}
		if err != nil {
			if settingsSaved {
				latest, readErr := store.Get(c.Request().Context(), owner, project)
				if readErr == nil {
					if patchErr := editorExportStatePatch(c, sm, dbc, owner, project, latest); patchErr != nil {
						return patchErr
					}
				}
			}
			var queuedAfterError bool
			var lookupErr error
			if !existingOperation && !errors.Is(err, stitch.ErrIdempotency) {
				_, queuedAfterError, lookupErr = store.RenderJobRevisionByOperationKey(c.Request().Context(), owner, project, key)
			}
			renewToken := editorExportQueueFailureCanRenewToken(err, existingOperation, queuedAfterError, lookupErr)
			if errors.Is(err, stitch.ErrIdempotency) {
				return fail(fmt.Errorf("these options differ from the export already submitted with this retry token; that export is unchanged. Submit again to queue a new export"), settingsRevision, renewToken)
			}
			return fail(fmt.Errorf("export settings saved at revision %d; queue failed: %w", settingsRevision, err), settingsRevision, renewToken)
		}
		latest, err := store.Get(c.Request().Context(), owner, project)
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		if err := editorExportStatePatch(c, sm, dbc, owner, project, latest); err != nil {
			return err
		}
		jobs, err := store.ListRenderJobs(c.Request().Context(), owner, project)
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		uploads, err := stitchRenderUploadViews(c.Request().Context(), dbc, jobs)
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := sse.PatchElementTempl(templates.StitchEditorExportJobs(project.String(), jobs, uploads), datastar.WithSelectorID("stitch-export-list")); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.StitchEditorExportStatus("Export queued: "+job.ID.String()), datastar.WithSelectorID("stitch-export-status")); err != nil {
			return err
		}
		return sse.PatchElementTempl(templates.StitchExportOperationToken(uuid.NewString(), latest.Revision), datastar.WithSelectorID("stitch-export-operation-token"), datastar.WithModeReplace())
	}
}

func editorExportQueueFailureCanRenewToken(err error, operationAlreadyExisted, operationFound bool, lookupErr error) bool {
	if errors.Is(err, stitch.ErrIdempotency) {
		return true
	}
	return !operationAlreadyExisted && lookupErr == nil && !operationFound
}

// editorExportUIError renews the token only after a definite rejection that
// requires a new operation, or after lookup proves no job was queued. A lost
// transport response never reaches this helper, preserving replay of its key.
func editorExportUIError(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection, owner, project pgtype.UUID, cause error, expectedRevision int64, renewToken bool) error {
	if err := editorUIError(c, sm, dbc, owner, project, cause); err != nil {
		return err
	}
	if !renewToken {
		return nil
	}
	if latest, err := ReadProject(c, dbc, owner, project); err == nil {
		expectedRevision = latest.Revision
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if err := sse.PatchElementTempl(templates.StitchEditorRevisionField(expectedRevision), datastar.WithSelector("#stitch-export-form [data-editor-revision-field]"), datastar.WithModeReplace()); err != nil {
		return err
	}
	return sse.PatchElementTempl(templates.StitchExportOperationToken(uuid.NewString(), expectedRevision), datastar.WithSelectorID("stitch-export-operation-token"), datastar.WithModeReplace())
}

func editorExportStatePatch(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection, owner, project pgtype.UUID, snap stitch.Snapshot) error {
	if err := editorPatch(c, sm, dbc, owner, project, snap, true); err != nil {
		return err
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
		templates.StitchSettingsFragment(project.String(), snap, audiobeds.List(), editorFontFamilies(), editorCensorConfig(c.Request().Context(), snap.Document), editorReadOnly(c, sm, dbc, owner, project)),
		datastar.WithSelectorID("stitch-settings-content"),
	)
}

func editorExportSettingsNeedCommit(currentRevision, expectedRevision int64, current, selected stitch.Settings) bool {
	return currentRevision != expectedRevision || current.Format != selected.Format || current.Quality != selected.Quality || current.CaptionMode != selected.CaptionMode
}

func defaultFormValue(value, defaultValue string) string {
	if strings.TrimSpace(value) == "" {
		return defaultValue
	}
	return value
}

func editorEvents(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		wake, unsubscribe := events.Default.Subscribe("stitch_projects_changed", "stitch_jobs", "stitch_jobs_changed", "youtube_uploads_changed")
		defer unsubscribe()
		ctx := c.Request().Context()
		initial, err := ReadProject(c, dbc, owner, project)
		if err != nil {
			return editorError(c, err)
		}
		flusher, ok := c.Response().Writer.(http.Flusher)
		if !ok {
			return echo.NewHTTPError(http.StatusInternalServerError, "streaming unavailable")
		}
		c.Response().Header().Set(echo.HeaderContentType, "text/event-stream")
		c.Response().Header().Set(echo.HeaderCacheControl, "no-cache")
		c.Response().Header().Set("Connection", "keep-alive")
		c.Response().WriteHeader(http.StatusOK)
		lastRevision := int64(-1)
		lastJobs := ""
		lastUploads := ""
		patchUploads := func() error {
			rows, queryErr := dbc.Queries(ctx).ListYouTubeUploadsByProject(ctx, project)
			if queryErr != nil {
				return queryErr
			}
			uploads := make([]templates.YouTubeUploadView, 0, len(rows))
			for _, row := range rows {
				uploads = append(uploads, templates.YouTubeUploadFromDB(row))
			}
			raw, marshalErr := json.Marshal(uploads)
			if marshalErr != nil {
				return marshalErr
			}
			if string(raw) == lastUploads {
				return nil
			}
			if patchErr := datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchProjectUploads(uploads), datastar.WithSelectorID("stitch-project-youtube-uploads")); patchErr != nil {
				return patchErr
			}
			lastUploads = string(raw)
			return nil
		}
		patchJobs := func() error {
			jobs, jobsErr := stitch.NewStore(dbc).ListRenderJobs(ctx, owner, project)
			if jobsErr != nil {
				return jobsErr
			}
			uploads, uploadErr := stitchRenderUploadViews(ctx, dbc, jobs)
			if uploadErr != nil {
				return uploadErr
			}
			signature := stitchRenderJobsSignature(jobs, uploads)
			if signature == lastJobs {
				return nil
			}
			if err := datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchEditorExportJobs(project.String(), jobs, uploads), datastar.WithSelectorID("stitch-export-list")); err != nil {
				return err
			}
			lastJobs = signature
			return nil
		}
		write := func(snap stitch.Snapshot) error {
			if snap.Revision <= lastRevision {
				if patchErr := patchUploads(); patchErr != nil {
					return patchErr
				}
				return patchJobs()
			}
			if patchErr := editorPatch(c, sm, dbc, owner, project, snap); patchErr != nil {
				return patchErr
			}
			timeline, timelineErr := LiveTimeline(ctx, dbc, owner, project, snap.Document)
			previewError, clearPreview := stitch.PreviewClientMessage(timelineErr)
			if clearPreview {
				timeline = stitch.Timeline{}
			}
			if patchErr := datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchEditorTimeline(timeline), datastar.WithSelectorID("stitch-timeline")); patchErr != nil {
				return patchErr
			}
			if patchErr := datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchLivePreview(snap.Revision, timeline, previewError, snap.Document.Width, snap.Document.Height), datastar.WithSelectorID("stitch-live-preview")); patchErr != nil {
				return patchErr
			}
			lastRevision = snap.Revision
			if patchErr := patchUploads(); patchErr != nil {
				return patchErr
			}
			return patchJobs()
		}
		if err := write(initial); err != nil {
			return nil
		}
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				_, _ = fmt.Fprint(c.Response(), ": keep-alive\n\n")
				flusher.Flush()
			case <-wake:
				snap, err := ReadProject(c, dbc, owner, project)
				if err != nil {
					return nil
				}
				if err := write(snap); err != nil {
					return nil
				}
			}
		}
	}
}
