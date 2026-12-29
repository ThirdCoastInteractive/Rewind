package thumbnail_api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/feedback"
	"thirdcoast.systems/rewind/internal/mcp"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/thumbs"
	"thirdcoast.systems/rewind/internal/thumbview"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// Register installs authenticated Stitch thumbnail editor and mutation routes on a /stitch group.
func Register(g *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection, runtime thumbs.Runtime, exportsDir string) {
	h := &handler{sm: sm, db: dbc, svc: runtime.Service, runtime: runtime, exportsDir: exportsDir}
	g.GET("/projects/:id/thumbnail", h.page)
	g.POST("/projects/:id/thumbnails", h.create)
	g.POST("/projects/:id/thumbnail", h.setProjectThumbnail)
	g.GET("/projects/:id/thumbnail/suggest", h.suggest)
	g.POST("/thumbnails/:tid/layers", h.addLayer)
	g.PATCH("/thumbnails/:tid/layers/:index", h.editLayer)
	g.DELETE("/thumbnails/:tid/layers/:index", h.deleteLayer)
	g.POST("/thumbnails/:tid/style", h.style)
	g.POST("/thumbnails/:tid/layout", h.layout)
	g.POST("/thumbnails/:tid/safe-zone", h.safeZone)
	g.POST("/thumbnails/:tid/safe-zone/repair", h.repairSafeZone)
	g.POST("/thumbnails/:tid/render", h.render)
	g.POST("/thumbnails/:tid/import", h.importSpec)
	g.POST("/thumbnails/:tid/undo", h.historyAction(false))
	g.POST("/thumbnails/:tid/redo", h.historyAction(true))
	g.GET("/thumbnails/:tid/history", h.history)
	g.GET("/thumbnails/:tid/refresh", h.refresh)
	g.GET("/thumbnails/:tid/preview.jpg", h.preview)
	g.POST("/projects/:id/thumbnail/generate", h.generateImage)
	g.GET("/projects/:id/image-job", h.imageJob)
	g.POST("/projects/:id/image-job/cancel", h.cancelImageJob)
	g.GET("/thumbnails/:tid/renders/:filename", h.historicalAsset)
	g.GET("/thumbnails/:filename", h.asset)
}

type handler struct {
	sm         *auth.SessionManager
	db         *db.DatabaseConnection
	svc        *thumbs.Service
	runtime    thumbs.Runtime
	exportsDir string
	errMu      sync.Mutex
	editErrors map[string]cachedEditError
}

type cachedEditError struct {
	message string
	expires time.Time
}

type authResult struct {
	actor    thumbs.Actor
	username string
	bearer   bool
}

func (h *handler) authenticate(c echo.Context, write bool) (authResult, error) {
	header := c.Request().Header.Get("Authorization")
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(header)), "bearer ") {
		ctx := c.Request().Context()
		t, err := mcp.Authenticate(ctx, h.db, header)
		if err != nil {
			return authResult{}, echo.NewHTTPError(http.StatusUnauthorized, "invalid bearer token")
		}
		need := "mcp:read"
		if write {
			need = "mcp:write"
		}
		ok := false
		for _, scope := range t.Scopes {
			if scope == need {
				ok = true
			}
		}
		if !ok {
			return authResult{}, echo.NewHTTPError(http.StatusForbidden, "token requires "+need)
		}
		var tenant string
		if authn := plugin.Auth(); authn != nil {
			resolver, hasResolver := authn.(interface {
				WorkspaceForUser(context.Context, string) (string, error)
			})
			if hasResolver {
				tenant, err = resolver.WorkspaceForUser(ctx, t.UserID.String())
				if err != nil {
					return authResult{}, echo.NewHTTPError(http.StatusForbidden, "workspace unavailable")
				}
			}
		}
		if plugin.LiveIngest() != nil {
			if strings.TrimSpace(tenant) == "" {
				return authResult{}, echo.NewHTTPError(http.StatusForbidden, "workspace required")
			}
			ctx = plugin.WithTenantScope(ctx, tenant, true)
		}
		c.SetRequest(c.Request().WithContext(ctx))
		return authResult{actor: thumbs.Actor{UserID: t.UserID, ActorID: t.ID, Kind: "bot", Name: t.Name}, username: t.Name, bearer: true}, nil
	}
	uid, name, err := common.RequireSessionUser(c, h.sm)
	if err != nil {
		return authResult{}, err
	}
	if actor := common.ActorFrom(c); actor != nil && actor.TenantID != "" {
		c.SetRequest(c.Request().WithContext(plugin.WithTenantScope(c.Request().Context(), actor.TenantID, true)))
	}
	return authResult{actor: thumbs.Actor{UserID: uid, Kind: "human", Name: name}, username: name}, nil
}

func (h *handler) page(c echo.Context) error {
	a, err := h.authenticate(c, false)
	if err != nil {
		return err
	}
	project, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return err
	}
	var preferred pgtype.UUID
	if id := c.QueryParam("thumbnail_id"); id != "" {
		preferred, err = common.ParseUUID(id)
		if err != nil {
			return echo.NewHTTPError(400, "invalid thumbnail_id")
		}
	}
	current, err := h.svc.ForEditor(c.Request().Context(), a.actor, project, preferred)
	if err != nil {
		return mapError(err)
	}
	data, err := h.buildEditor(c, a.actor, project, current)
	if err != nil {
		return mapError(err)
	}
	if data.SizePreset == "short" && !data.ReadOnly && !data.PinnedCoverStub && data.RepairURL != "" {
		data.AutoNudge = true
	}
	if strings.EqualFold(c.Request().Header.Get("Datastar-Request"), "true") {
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.ThumbnailEditor(data), datastar.WithSelectorID("thumb-editor"))
	}
	return templates.ThumbnailEditorPage(a.username, data).Render(c.Request().Context(), c.Response().Writer)
}

func (h *handler) buildEditor(c echo.Context, actor thumbs.Actor, project pgtype.UUID, t *thumbs.Thumbnail) (thumbview.Editor, error) {
	ctx := c.Request().Context()
	store := stitch.NewStore(h.db)
	snap, err := store.ReadSnapshot(ctx, actor.UserID, project)
	if err != nil {
		return thumbview.Editor{}, err
	}
	name := snap.Document.Title
	if name == "" {
		name = "Stitch project"
	}
	data := thumbview.Editor{ProjectID: project.String(), Name: name, SizePreset: "yt", Layout: "split", Width: 1280, Height: 720, ScrubberMax: 3600, SafeZoneOn: c.QueryParam("safe_zone") != "0"}
	review, reviewErr := h.db.Queries(ctx).GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{ID: project, UserID: actor.UserID})
	if reviewErr != nil || review.ReviewStatus == stitch.ReviewReady {
		data.ReadOnly = true
	}
	data.CreateURL = fmt.Sprintf("/stitch/projects/%s/thumbnails", project)
	data.SetProjectURL = fmt.Sprintf("/stitch/projects/%s/thumbnail", project)
	data.SuggestURL = fmt.Sprintf("/stitch/projects/%s/thumbnail/suggest", project)
	styles, styleErr := h.svc.ListStyles(ctx, actor, project)
	if styleErr == nil {
		for _, s := range styles {
			var body map[string]any
			_ = json.Unmarshal(s.Body, &body)
			label := s.Key
			if x, ok := body["tag"].(string); ok && x != "" {
				label = x
			}
			data.Styles = append(data.Styles, thumbview.Style{Key: s.Key, Label: label, Fill: thumbnailStyleColor(body, "fill"), Fill2: thumbnailStyleColor(body, "fill2"), Accent: thumbnailStyleColor(body, "accent"), Box: thumbnailStyleColor(body, "highlight_box")})
		}
	}
	if t == nil {
		data.StyleURL = data.CreateURL
		data.LayoutURL = data.CreateURL
		return data, nil
	}
	data.ThumbnailID = t.ID.String()
	data.SuggestURL = fmt.Sprintf("/stitch/projects/%s/thumbnail/suggest?thumbnail_id=%s", project, t.ID)
	data.Rev = t.Rev
	data.ReadOnly = data.ReadOnly || actor.Kind == "bot" && t.LastEditorKind == "human"
	data.SizePreset = t.Size
	data.RenderURL = fmt.Sprintf("/stitch/thumbnails/%s/render", t.ID)
	data.AddLayerURL = fmt.Sprintf("/stitch/thumbnails/%s/layers", t.ID)
	data.StyleURL = fmt.Sprintf("/stitch/thumbnails/%s/style", t.ID)
	data.LayoutURL = fmt.Sprintf("/stitch/thumbnails/%s/layout", t.ID)
	data.SafeZoneURL = fmt.Sprintf("/stitch/thumbnails/%s/safe-zone", t.ID)
	data.RepairURL = fmt.Sprintf("/stitch/thumbnails/%s/safe-zone/repair", t.ID)
	data.HistoryURL = fmt.Sprintf("/stitch/thumbnails/%s/history", t.ID)
	data.UndoURL = fmt.Sprintf("/stitch/thumbnails/%s/undo", t.ID)
	data.RedoURL = fmt.Sprintf("/stitch/thumbnails/%s/redo", t.ID)
	data.ImportURL = fmt.Sprintf("/stitch/thumbnails/%s/import", t.ID)
	data.RetryURL = fmt.Sprintf("/feedback/retry?kind=thumbnail&target_id=%s&project_id=%s", t.ID, t.ProjectID)
	feedbackActor := feedback.Actor{UserID: actor.UserID, ActorID: actor.ActorID, Kind: actor.Kind, Name: actor.Name}
	for _, status := range []string{"open", "resolved"} {
		if requests, feedbackErr := feedback.NewService(h.db).List(ctx, feedbackActor, feedback.ListFilter{ProjectID: project, Kind: "thumbnail", Status: status}); feedbackErr == nil {
			for _, request := range requests {
				data.RetryRequests = append(data.RetryRequests, thumbview.Retry{ID: request.ID.String(), Status: request.Status, Resolution: request.Resolution, Note: request.Note, NewTargetID: request.NewTargetID.String(), TargetAuthorKind: request.TargetAuthorKind, TargetAuthorID: request.TargetAuthorID.String(), RequestedAt: request.RequestedAt.Format("2006-01-02 15:04")})
				if request.TargetID == t.ID && request.Status == "open" {
					data.RetryStatus = "Retry requested"
				}
			}
		}
	}
	data.StyleKey = ""
	var spec poster.Spec
	if err = json.Unmarshal(t.Spec, &spec); err != nil {
		return data, err
	}
	if len(spec.Size) == 2 {
		data.Width, data.Height = spec.Size[0], spec.Size[1]
	}
	if thumbs.IsEditorStub(t.Spec) {
		data.PinnedCoverStub = true
		assetID := ""
		if t.AssetID.Valid {
			assetID = t.AssetID.String()
		}
		if pin, ok := store.CoverPinForThumbnail(ctx, project, t.ID); ok {
			assetID = pin.String()
		}
		if assetID != "" {
			data.PinnedCoverURL = signedRenderAsset(t.ID.String(), assetID)
		}
	}
	data.Layout = spec.Layout
	data.StyleKey = spec.Style
	if resolvedStyle, styleErr := h.svc.ResolveSpecStyle(ctx, project, spec); styleErr == nil {
		spec.ResolvedStyle = &resolvedStyle
	}
	selected := -1
	if raw := c.QueryParam("selected"); raw != "" {
		if n, parseErr := strconv.Atoi(raw); parseErr == nil && n >= 0 && n < len(spec.Layers) {
			selected = n
		}
	}
	if selected < 0 {
		if n, parseErr := strconv.Atoi(c.Param("index")); parseErr == nil && n >= 0 && n < len(spec.Layers) {
			selected = n
		}
	}
	if selected < 0 && len(spec.Layers) > 0 {
		selected = 0
	}
	data.RefreshURL = fmt.Sprintf("/stitch/thumbnails/%s/refresh?selected=%d", t.ID, selected)
	for i, l := range spec.Layers {
		v := thumbview.Layer{Index: i, Type: l.Type, VideoID: l.Video, Time: l.T, Role: l.Role, Color: l.Color, FontSize: int(l.Size), MaxWidth: int(l.MaxW), Editable: !data.ReadOnly, Anchor: l.Anchor, Mask: l.Mask, Pop: l.Pop, HeadScale: l.HeadScale, BodyScale: l.BodyScale, Visible: l.Visible == nil || *l.Visible, Locked: l.Locked, Provenance: l.Provenance, LibraryVersionID: l.LibraryVersionID, ModelID: ""}
		if l.Type == "frame" && v.Provenance == "" {
			v.Provenance = "photo"
		}
		if l.LibraryVersionID != "" {
			v.ImageURL = "/api/library/versions/" + l.LibraryVersionID
		}
		if v.VideoID == "" {
			v.VideoID = spec.Video
		}
		if v.VideoID != "" {
			v.FrameURL = signedFrameStill(v.VideoID, l.T, 640)
		}
		if len(l.Box) == 4 {
			v.X, v.Y, v.Width, v.Height = l.Box[0], l.Box[1], l.Box[2], l.Box[3]
		}
		if len(l.Crop) == 4 {
			v.CropX, v.CropY, v.CropX1, v.CropY1 = l.Crop[0], l.Crop[1], l.Crop[2], l.Crop[3]
		} else if l.Type == "frame" {
			v.CropX, v.CropY, v.CropX1, v.CropY1 = 0, 0, 1920, 1080
		}
		if len(l.XY) == 2 {
			v.X, v.Y, v.XYX, v.XYY = l.XY[0], l.XY[1], l.XY[0], l.XY[1]
		}
		if l.Type == "text" {
			bounds := poster.TextBounds(spec, l)
			v.X, v.Y, v.Width, v.Height = float64(bounds.Min.X), float64(bounds.Min.Y), float64(bounds.Dx()), float64(bounds.Dy())
		}
		if l.Place != nil {
			v.PlaceAnchor = l.Place.Anchor
		}
		for _, w := range l.Words {
			txt, key := "", ""
			if w[0] != nil {
				txt = *w[0]
			}
			if w[1] != nil {
				key = *w[1]
			}
			v.Words = append(v.Words, thumbview.Word{Text: txt, ColorKey: key})
			v.Text += txt + " "
		}
		v.Text = strings.TrimSpace(v.Text)
		v.Selected = i == selected
		v.ColorKey = "fill"
		v.BorderColor = l.Border
		data.Layers = append(data.Layers, v)
	}
	for _, target := range []struct {
		key, label string
		w, h       int
	}{{"yt", "YouTube", 1280, 720}, {"long", "Long-form", 1920, 1080}, {"short", "Shorts", 1080, 1920}} {
		previewURL := fmt.Sprintf("/stitch/thumbnails/%s/preview.jpg?size=%s&w=480&rev=%d", t.ID, target.key, t.Rev)
		if actor.Kind == "bot" {
			previewURL = signedThumbnailPreview(t.ID.String(), target.key, 480, t.Rev)
		}
		data.Previews = append(data.Previews, thumbview.Preview{Size: target.key, Label: target.label, URL: previewURL, Width: target.w, Height: target.h, SafeStatus: "preview"})
	}
	data.GenerateURL = fmt.Sprintf("/stitch/projects/%s/thumbnail/generate", project)
	data.JobStreamURL = fmt.Sprintf("/stitch/projects/%s/image-job", project)
	for _, feed := range feedPreviews(t.Size, data.Width, data.Height) {
		previewURL := fmt.Sprintf("/stitch/thumbnails/%s/preview.jpg?size=%s&w=%d&rev=%d", t.ID, t.Size, feed.w, t.Rev)
		note := feedReadability(spec, feed.w, data.Width)
		if note == "" {
			note = "feed"
		}
		data.Previews = append(data.Previews, thumbview.Preview{Size: feed.key, Label: feed.label, URL: previewURL, Width: feed.w, Height: feed.h, SafeStatus: note})
	}
	if lib := h.svc.Library(); lib != nil {
		if rows, libErr := lib.Search(ctx, "", "", "", actor.UserID); libErr == nil {
			for _, row := range rows {
				if len(data.Library) >= 24 {
					break
				}
				seed := ""
				if row.Seed != nil {
					seed = strconv.FormatInt(*row.Seed, 10)
				}
				data.Library = append(data.Library, thumbview.LibraryTile{
					VersionID: row.ID.String(), Title: row.Title, Kind: row.Kind,
					URL: "/api/library/versions/" + row.ID.String(), ModelID: row.ModelID, Seed: seed,
				})
			}
			byVersion := map[string]thumbview.LibraryTile{}
			for _, tile := range data.Library {
				byVersion[tile.VersionID] = tile
			}
			for i := range data.Layers {
				tile, ok := byVersion[data.Layers[i].LibraryVersionID]
				if !ok {
					continue
				}
				data.Layers[i].ModelID = tile.ModelID
				data.Layers[i].Seed = tile.Seed
			}
		}
	}
	if records, historyErr := h.svc.RenderHistory(ctx, actor, t.ID); historyErr == nil {
		for _, record := range records {
			assetID := record.AssetID.String()
			data.Assets = append(data.Assets, thumbview.Asset{ID: t.ID.String(), RenderID: assetID, Name: fmt.Sprintf("%s · rev %d", t.Name, record.Revision), URL: signedRenderAsset(t.ID.String(), assetID), Status: "rendered", Width: record.Width, Height: record.Height, Bytes: record.Bytes, CanSet: t.AssetID.Valid && t.AssetID.String() == assetID})
		}
	}
	// Project-selected state belongs to the immutable asset association; obtain
	// it from the thumbnail service instead of conflating asset and thumbnail IDs.
	if owner, e := store.ResolveOwner(ctx, actor.UserID, project); e == nil {
		var selectedAsset pgtype.UUID
		if e = func() error {
			v, err := sqlcQueries(h.db).ThumbnailBuildEditorArgs(ctx, project, owner)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&selectedAsset, v); err != nil {
				return err
			}
			return nil
		}(); e == nil {
			for i := range data.Assets {
				data.Assets[i].IsProjectThumbnail = selectedAsset.Valid && selectedAsset == t.ID && t.AssetID.Valid && data.Assets[i].RenderID == t.AssetID.String()
			}
		}
	}
	for i := range data.Styles {
		data.Styles[i].Selected = data.Styles[i].Key == spec.Style
	}
	if t.Status == "error" && t.Error != "" {
		data.Errors = append(data.Errors, t.Error)
	}
	data.HistoryURL = fmt.Sprintf("/stitch/thumbnails/%s/history", t.ID)
	return data, nil
}

func thumbnailStyleColor(body map[string]any, key string) string {
	value := body[key]
	if s, ok := value.(string); ok {
		return safeThumbColor(s)
	}
	if object, ok := value.(map[string]any); ok {
		for _, field := range []string{"top", "color"} {
			if s, ok := object[field].(string); ok {
				return safeThumbColor(s)
			}
		}
	}
	return "#777777"
}

func safeThumbColor(value string) string {
	if (len(value) != 7 && len(value) != 9) || value[0] != '#' {
		return "#777777"
	}
	for _, r := range value[1:] {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return "#777777"
		}
	}
	return value
}

func (h *handler) patch(c echo.Context, a authResult, t thumbs.Thumbnail) error {
	data, err := h.buildEditor(c, a.actor, t.ProjectID, &t)
	if err != nil {
		return mapError(err)
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.ThumbnailEditor(data), datastar.WithSelectorID("thumb-editor"))
}
func mapError(err error) error {
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) && dbErr.ConstraintName == "stitch_review_locked" {
		return echo.NewHTTPError(http.StatusConflict, "Project is in review. Return it to working before editing.")
	}
	if errors.As(err, &dbErr) && dbErr.ConstraintName == "stitch_approved_locked" {
		return echo.NewHTTPError(http.StatusConflict, stitch.ApprovedLockMessage)
	}
	var hold *thumbs.CoverHold
	if errors.As(err, &hold) {
		return echo.NewHTTPError(http.StatusConflict, hold.Error())
	}
	var stub *thumbs.EditorStubError
	if errors.As(err, &stub) {
		return echo.NewHTTPError(http.StatusConflict, stub.Error())
	}
	var conflict *thumbs.ConflictError
	if errors.As(err, &conflict) {
		return echo.NewHTTPError(http.StatusConflict, "thumbnail changed to revision "+strconv.Itoa(conflict.CurrentRev))
	}
	if errors.Is(err, thumbs.ErrNotFound) {
		return echo.NewHTTPError(http.StatusNotFound, "thumbnail or project not found")
	}
	return echo.NewHTTPError(http.StatusUnprocessableEntity, err.Error())
}

type revisionSignal struct {
	Rev  int    `json:"thumbRev"`
	Edit string `json:"thumbEditJSON"`
}

func readRevision(c echo.Context) (revisionSignal, error) {
	var sig struct {
		Rev  int    `json:"thumbRev"`
		Edit string `json:"thumbEditJSON"`
	}
	if err := datastar.ReadSignals(c.Request(), &sig); err != nil {
		return revisionSignal{}, err
	}
	if sig.Edit != "" {
		var edit struct {
			Rev int `json:"rev"`
		}
		if err := json.Unmarshal([]byte(sig.Edit), &edit); err != nil {
			return revisionSignal{}, err
		}
		if edit.Rev > 0 {
			sig.Rev = edit.Rev
		}
	}
	return revisionSignal{Rev: sig.Rev, Edit: sig.Edit}, nil
}
func expectedRev(rev int) *int {
	if rev <= 0 {
		return nil
	}
	return &rev
}

func readRev(c echo.Context) (*int, error) {
	sig, err := readRevision(c)
	if err != nil {
		return nil, echo.NewHTTPError(http.StatusBadRequest, "invalid revision signals")
	}
	return expectedRev(sig.Rev), nil
}
func (h *handler) patchError(c echo.Context, actor authResult, err error, id pgtype.UUID) error {
	t, getErr := h.svc.Get(c.Request().Context(), actor.actor, id)
	if getErr != nil {
		return mapError(err)
	}
	_ = t // authorization is checked before the bounded actor-scoped error is cached.
	h.rememberEditError(actor.actor, id, err.Error())
	var httpErr *echo.HTTPError
	if mapped := mapError(err); errors.As(mapped, &httpErr) {
		return c.NoContent(httpErr.Code)
	}
	return c.NoContent(http.StatusUnprocessableEntity)
}

func editErrorKey(actor thumbs.Actor, id pgtype.UUID) string {
	return actor.UserID.String() + ":" + actor.ActorID.String() + ":" + id.String()
}

func (h *handler) rememberEditError(actor thumbs.Actor, id pgtype.UUID, message string) {
	h.errMu.Lock()
	defer h.errMu.Unlock()
	now := time.Now()
	if h.editErrors == nil {
		h.editErrors = make(map[string]cachedEditError)
	}
	for key, value := range h.editErrors {
		if !value.expires.After(now) {
			delete(h.editErrors, key)
		}
	}
	if len(h.editErrors) >= 1000 {
		for key := range h.editErrors {
			delete(h.editErrors, key)
			break
		}
	}
	h.editErrors[editErrorKey(actor, id)] = cachedEditError{message: message, expires: now.Add(2 * time.Minute)}
}

func (h *handler) takeEditError(actor thumbs.Actor, id pgtype.UUID) string {
	h.errMu.Lock()
	defer h.errMu.Unlock()
	key := editErrorKey(actor, id)
	value, ok := h.editErrors[key]
	delete(h.editErrors, key)
	if !ok || !value.expires.After(time.Now()) {
		return ""
	}
	return value.message
}

func (h *handler) refresh(c echo.Context) error {
	a, err := h.authenticate(c, false)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	t, err := h.svc.Get(c.Request().Context(), a.actor, id)
	if err != nil {
		return mapError(err)
	}
	data, err := h.buildEditor(c, a.actor, t.ProjectID, &t)
	if err != nil {
		return mapError(err)
	}
	if message := h.takeEditError(a.actor, id); message != "" {
		data.Errors = []string{message}
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.ThumbnailEditor(data), datastar.WithSelectorID("thumb-editor"))
}
func (h *handler) create(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	project, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return err
	}
	sig, sigErr := readThumbnailSignals(c.Request())
	layer := strings.TrimSpace(c.QueryParam("layer"))
	if layer != "" && sigErr != nil {
		return sigErr
	}
	if layer != "" && layer != "frame" && layer != "text" && layer != "bar" {
		return echo.NewHTTPError(422, "unsupported layer type")
	}
	if sig.Size == "" {
		sig.Size = c.QueryParam("size")
		if sig.Size == "" {
			sig.Size = "yt"
		}
	}
	if sig.Layout == "" {
		sig.Layout = c.QueryParam("layout")
		if sig.Layout == "" {
			sig.Layout = "split"
		}
	}
	if sig.Style == "" {
		sig.Style = c.QueryParam("style")
	}
	if sig.Name == "" {
		sig.Name = "Thumbnail"
	}
	t, err := h.svc.Create(c.Request().Context(), a.actor, project, thumbs.CreateInput{Name: sig.Name, Size: sig.Size, Layout: sig.Layout, Style: sig.Style, Spec: sig.Spec})
	if err != nil {
		return mapError(err)
	}
	if layer == "" {
		return h.patch(c, a, t)
	}
	var spec poster.Spec
	if err = json.Unmarshal(t.Spec, &spec); err != nil || len(spec.Size) != 2 {
		return echo.NewHTTPError(422, "invalid stored thumbnail spec")
	}
	input, err := layerInputFor(layer, spec, sig.Time)
	if err != nil {
		return err
	}
	// Client thumbRev is for a thumbnail that was not loaded. Do not conflict-check the new row.
	t, _, err = h.svc.AddLayer(c.Request().Context(), a.actor, t.ID, nil, input)
	if err != nil {
		return mapError(err)
	}
	return h.patch(c, a, t)
}
func (h *handler) addLayer(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	sig, err := readThumbnailSignals(c.Request())
	if err != nil {
		return err
	}
	typ := c.QueryParam("type")
	if typ == "" {
		typ = "frame"
	}
	current, err := h.svc.Get(c.Request().Context(), a.actor, id)
	if err != nil {
		return mapError(err)
	}
	var spec poster.Spec
	if err = json.Unmarshal(current.Spec, &spec); err != nil || len(spec.Size) != 2 {
		return echo.NewHTTPError(422, "invalid stored thumbnail spec")
	}
	input, err := layerInputForVersion(typ, spec, sig.Time, c.QueryParam("library_version_id"))
	if err != nil {
		return err
	}
	t, _, err := h.svc.AddLayer(c.Request().Context(), a.actor, id, expectedRev(sig.Rev), input)
	if err != nil {
		return h.patchError(c, a, err, id)
	}
	return h.patch(c, a, t)
}

// editorSignals is the Datastar JSON body shared by thumbnail create and add-layer.
// Size, Layout, Style, Name, and Spec keep their default JSON names.
type editorSignals struct {
	Size, Layout, Style, Name string
	Spec                      json.RawMessage
	Rev                       int     `json:"thumbRev"`
	Time                      float64 `json:"thumbTime"`
}

// readThumbnailSignals unmarshals a Datastar POST body.
// A missing or empty body is revision 0 and time 0. Malformed JSON is a 400.
func readThumbnailSignals(r *http.Request) (editorSignals, error) {
	var sig editorSignals
	if r.Body == nil {
		return sig, nil
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return sig, echo.NewHTTPError(400, "invalid thumbnail signals")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return sig, nil
	}
	if err = json.Unmarshal(bytes.TrimSpace(body), &sig); err != nil {
		return sig, echo.NewHTTPError(400, "invalid thumbnail signals")
	}
	return sig, nil
}

// layerInputFor builds the same frame, text, and bar defaults used by add-layer.
func layerInputFor(typ string, spec poster.Spec, at float64) (thumbs.LayerInput, error) {
	return layerInputForVersion(typ, spec, at, "")
}

// layerInputForVersion builds a layer. Plate and clipart require a library version id.
func layerInputForVersion(typ string, spec poster.Spec, at float64, libraryVersion string) (thumbs.LayerInput, error) {
	if len(spec.Size) != 2 {
		return nil, echo.NewHTTPError(422, "invalid stored thumbnail spec")
	}
	w, height := float64(spec.Size[0]), float64(spec.Size[1])
	input := thumbs.LayerInput{"type": typ}
	switch typ {
	case "frame":
		video := spec.Video
		if video == "" && len(spec.Layers) > 0 {
			video = spec.Layers[0].Video
		}
		input["video"] = video
		input["t"] = at
		input["box"] = []float64{0, 0, w, height}
		input["crop"] = []float64{0, 0, 1920, 1080}
	case "text":
		input["words"] = [][]any{{"EDIT ME", nil}}
		textY := 80.0
		maxWidth := math.Min(900, w-80)
		if w == 1080 && height == 1920 {
			// Start inside the approved portrait safe zone. The old landscape
			// default (y=80) caused a newly added Shorts text layer to fail its
			// first render before the user could position it.
			textY = 200
			maxWidth = math.Min(830, w-80)
		}
		input["xy"] = []float64{w / 2, textY}
		input["anchor"] = "center"
		input["size"] = 120.0
		input["maxw"] = maxWidth
	case "bar":
		input["box"] = []float64{w/2 - 6, 0, 12, height}
	case "plate":
		if strings.TrimSpace(libraryVersion) == "" {
			return nil, echo.NewHTTPError(422, "library_version_id is required")
		}
		input["library_version_id"] = libraryVersion
		input["provenance"] = "generated"
		input["box"] = []float64{0, 0, w, height}
	case "clipart":
		if strings.TrimSpace(libraryVersion) == "" {
			return nil, echo.NewHTTPError(422, "library_version_id is required")
		}
		input["library_version_id"] = libraryVersion
		input["provenance"] = "generated"
		input["box"] = []float64{w * 0.55, height * 0.35, w * 0.35, height * 0.45}
	default:
		return nil, echo.NewHTTPError(422, "unsupported layer type")
	}
	return input, nil
}
func (h *handler) editLayer(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	index, err := strconv.Atoi(c.Param("index"))
	if err != nil || index < 0 {
		return echo.NewHTTPError(400, "invalid layer index")
	}
	var sig struct {
		Edit      string    `json:"thumbEditJSON"`
		Rev       int       `json:"thumbRev"`
		Action    string    `json:"action"`
		To        int       `json:"to"`
		Box       []float64 `json:"box"`
		XY        []float64 `json:"xy"`
		Crop      []float64 `json:"crop"`
		Size      *float64  `json:"size"`
		MaxW      *float64  `json:"maxw"`
		Words     any       `json:"words"`
		Time      *float64  `json:"t"`
		ColourKey string    `json:"colour_key"`
		Anchor    string    `json:"anchor"`
		Snap      bool      `json:"snap"`
		Move      string    `json:"move"`
	}
	if err = datastar.ReadSignals(c.Request(), &sig); err != nil {
		return echo.NewHTTPError(400, "invalid layer edit")
	}
	if err != nil {
		return echo.NewHTTPError(400, "invalid layer edit")
	}
	editJSON := sig.Edit
	if sig.ColourKey == "" {
		sig.ColourKey = c.QueryParam("colour_key")
	}
	patch := thumbs.LayerPatch{Action: sig.Action, To: &sig.To, Box: sig.Box, XY: sig.XY, Crop: sig.Crop, Words: sig.Words, Size: sig.Size, MaxW: sig.MaxW, Time: sig.Time, ColorKey: sig.ColourKey, Snap: sig.Snap}
	if editJSON != "" {
		// Edit JSON carries the complete atomic gesture patch. Datastar signals
		// decoded above still supply the expected revision if omitted from it.
		var edit struct {
			Rev int `json:"rev"`
			thumbs.LayerPatch
		}
		if err = json.Unmarshal([]byte(editJSON), &edit); err == nil {
			patch = edit.LayerPatch
		}
		if err == nil && edit.Rev > 0 {
			sig.Rev = edit.Rev
		}
		if err != nil {
			return echo.NewHTTPError(400, "invalid layer edit")
		}
	}
	if patch.Action != "reorder" {
		patch.To = nil
	}
	if sig.Move != "" {
		patch.Action = "reorder"
		to := index - 1
		if sig.Move == "down" {
			to = index + 1
		}
		patch.To = &to
	}
	if c.QueryParam("move") != "" {
		patch.Action = "reorder"
		to := index - 1
		if c.QueryParam("move") == "down" {
			to = index + 1
		}
		patch.To = &to
	}
	if anchor := c.QueryParam("anchor"); anchor != "" {
		if anchor == "clear" {
			patch.ClearPlacement = true
		} else {
			patch.Place = &poster.Placement{Anchor: anchor}
		}
	}
	t, err := h.svc.PatchLayer(c.Request().Context(), a.actor, id, expectedRev(sig.Rev), index, patch)
	if err != nil {
		return h.patchError(c, a, err, id)
	}
	return h.patch(c, a, t)
}
func (h *handler) deleteLayer(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	i, err := strconv.Atoi(c.Param("index"))
	if err != nil {
		return echo.NewHTTPError(400)
	}
	rev, err := readRev(c)
	if err != nil {
		return err
	}
	t, err := h.svc.DeleteLayer(c.Request().Context(), a.actor, id, rev, i)
	if err != nil {
		return h.patchError(c, a, err, id)
	}
	return h.patch(c, a, t)
}
func (h *handler) style(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	var signals struct {
		Rev      int    `json:"thumbRev"`
		Edit     string `json:"thumbEditJSON"`
		Key      string `json:"thumbStyleKey"`
		Inherits string `json:"thumbStyleInherits"`
	}
	if err = datastar.ReadSignals(c.Request(), &signals); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid style signals")
	}
	if signals.Edit != "" {
		var edit struct {
			Rev int `json:"rev"`
		}
		if json.Unmarshal([]byte(signals.Edit), &edit) == nil && edit.Rev > 0 {
			signals.Rev = edit.Rev
		}
	}
	rev := expectedRev(signals.Rev)
	if c.QueryParam("save") == "1" {
		current, getErr := h.svc.Get(c.Request().Context(), a.actor, id)
		if getErr != nil {
			return mapError(getErr)
		}
		var spec poster.Spec
		if json.Unmarshal(current.Spec, &spec) != nil {
			return echo.NewHTTPError(http.StatusUnprocessableEntity, "invalid thumbnail style")
		}
		body, resolveErr := h.svc.ResolveProjectStyle(c.Request().Context(), current.ProjectID, spec.Style)
		if resolveErr != nil {
			return mapError(resolveErr)
		}
		raw, marshalErr := json.Marshal(body)
		if marshalErr != nil {
			return marshalErr
		}
		if _, err = h.svc.SaveStyle(c.Request().Context(), a.actor, current.ProjectID, signals.Key, signals.Inherits, raw); err != nil {
			return mapError(err)
		}
		return h.patch(c, a, current)
	}
	style := c.QueryParam("style")
	if c.QueryParam("reset") == "1" {
		style = "default"
	}
	t, err := h.svc.SetStyle(c.Request().Context(), a.actor, id, rev, style, nil)
	if err != nil {
		return h.patchError(c, a, err, id)
	}
	return h.patch(c, a, t)
}
func (h *handler) layout(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	rev, err := readRev(c)
	if err != nil {
		return err
	}
	t, err := h.svc.SetLayout(c.Request().Context(), a.actor, id, rev, c.QueryParam("layout"))
	if err != nil {
		return h.patchError(c, a, err, id)
	}
	return h.patch(c, a, t)
}
func (h *handler) safeZone(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	t, e := h.svc.Get(c.Request().Context(), a.actor, id)
	if e != nil {
		return mapError(e)
	}
	data, e := h.buildEditor(c, a.actor, t.ProjectID, &t)
	if e != nil {
		return mapError(e)
	}
	data.SafeZoneOn = c.QueryParam("enabled") != "0"
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.ThumbnailEditor(data), datastar.WithSelectorID("thumb-editor"))
}

func (h *handler) repairSafeZone(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	sig, err := readRevision(c)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid thumbnail signals")
	}
	auto := c.QueryParam("auto") == "1"
	t, err := h.svc.RepairSafeZone(c.Request().Context(), a.actor, id, expectedRev(sig.Rev))
	if err != nil {
		if auto {
			return h.patchAutoNudgeError(c, a, id, err)
		}
		return h.patchError(c, a, err, id)
	}
	return h.patch(c, a, t)
}

// patchAutoNudgeError shows the nudge problem on the editor. An HTTP error would
// refresh the page, put the auto-nudge trigger back, and post again.
func (h *handler) patchAutoNudgeError(c echo.Context, a authResult, id pgtype.UUID, nudgeErr error) error {
	t, err := h.svc.Get(c.Request().Context(), a.actor, id)
	if err != nil {
		return mapError(err)
	}
	data, err := h.buildEditor(c, a.actor, t.ProjectID, &t)
	if err != nil {
		return mapError(err)
	}
	data.Errors = append(data.Errors, nudgeErr.Error())
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.ThumbnailEditor(data), datastar.WithSelectorID("thumb-editor"))
}
func (h *handler) render(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	var sig struct {
		Force bool `json:"force"`
		Rev   int  `json:"thumbRev"`
	}
	if err = datastar.ReadSignals(c.Request(), &sig); err != nil {
		return echo.NewHTTPError(400, "invalid render signals")
	}
	force := sig.Force || c.QueryParam("force") == "true"
	rev := expectedRev(sig.Rev)
	t, _, err := h.svc.Render(c.Request().Context(), a.actor, id, rev, force)
	if err != nil {
		return h.patchError(c, a, err, id)
	}
	return h.patch(c, a, t)
}
func (h *handler) setProjectThumbnail(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	project, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return err
	}
	// Older editor HTML posted ＋ Frame / Text / Bar at this page as ?type=.
	// That is an add-layer, not "set the project thumbnail".
	if typ := c.QueryParam("type"); c.QueryParam("thumbnail_id") == "" && (typ == "frame" || typ == "text" || typ == "bar") {
		return h.addLayerOnCurrent(c, a, project, typ)
	}
	var sig struct {
		ThumbnailID string `json:"thumbnail_id"`
		Variant     string `json:"variant"`
		Title       string `json:"title"`
	}
	_ = datastar.ReadSignals(c.Request(), &sig)
	if sig.ThumbnailID == "" {
		sig.ThumbnailID = c.QueryParam("thumbnail_id")
	}
	variantName := c.QueryParam("variant")
	if variantName == "" {
		variantName = sig.Variant
	}
	variant, err := stitch.NormalizeVariant(variantName)
	if err != nil {
		return echo.NewHTTPError(400, err.Error())
	}
	clearing := c.QueryParam("clear") == "1" || c.QueryParam("clear") == "true"
	title := strings.TrimSpace(c.QueryParam("title"))
	if title == "" {
		title = strings.TrimSpace(sig.Title)
	}
	var titlePtr *string
	if title != "" {
		titlePtr = &title
	}
	ctx := c.Request().Context()
	store := stitch.NewStore(h.db)
	if clearing {
		empty := ""
		if variant == stitch.VariantA {
			owner, ownerErr := store.ResolveOwner(ctx, a.actor.UserID, project)
			if ownerErr != nil {
				return mapError(ownerErr)
			}
			beforeReview := stitch.ReviewStatus(ctx, h.db.Queries(ctx), owner, project)
			if _, err = h.db.Queries(ctx).SetProjectThumbnail(ctx, &db.SetProjectThumbnailParams{ID: project, OwnerID: owner}); err != nil {
				return mapError(err)
			}
			stitch.NoteReviewDrift(ctx, h.db.Queries(ctx), project, owner, beforeReview)
		}
		if _, err = store.SaveProjectVariant(ctx, a.actor.UserID, project, variant, nil, &empty); err != nil {
			return mapError(err)
		}
		return h.patchProject(c, a, project, pgtype.UUID{})
	}
	id, err := common.ParseUUID(sig.ThumbnailID)
	if err != nil {
		return echo.NewHTTPError(400, "thumbnail_id is required")
	}
	if variant == stitch.VariantA {
		if _, err = h.svc.SetProjectThumbnail(ctx, a.actor, project, id); err != nil {
			return mapError(err)
		}
	} else if _, err = store.ResolveOwner(ctx, a.actor.UserID, project); err != nil {
		return mapError(err)
	}
	asset, err := renderedVariantAsset(ctx, h.db, project, id)
	if err != nil {
		return mapError(err)
	}
	if _, err = store.SaveProjectVariant(ctx, a.actor.UserID, project, variant, titlePtr, &asset); err != nil {
		return mapError(err)
	}
	return h.patchProject(c, a, project, id)
}

// renderedVariantAsset is the rendered asset stored on a variant.
// The live column stores the thumbnail row id. The variant stores the asset id.
func renderedVariantAsset(ctx context.Context, dbc *db.DatabaseConnection, project, thumbnail pgtype.UUID) (string, error) {
	if dbc == nil || dbc.Pool == nil {
		return "", thumbs.ErrNotFound
	}
	row, err := dbc.Queries(ctx).GetStitchThumbnail(ctx, thumbnail)
	if err != nil {
		return "", err
	}
	if row == nil || !row.ProjectID.Valid || row.ProjectID != project {
		return "", thumbs.ErrNotFound
	}
	if row.Status != "rendered" {
		return "", errors.New("thumbnail must be rendered before selection")
	}
	if row.AssetID.Valid {
		return row.AssetID.String(), nil
	}
	return row.ID.String(), nil
}

func (h *handler) patchProject(c echo.Context, a authResult, project, prefer pgtype.UUID) error {
	current, err := h.svc.ForEditor(c.Request().Context(), a.actor, project, prefer)
	if err != nil {
		return mapError(err)
	}
	data, err := h.buildEditor(c, a.actor, project, current)
	if err != nil {
		return mapError(err)
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.ThumbnailEditor(data), datastar.WithSelectorID("thumb-editor"))
}

// addLayerOnCurrent adds a layer to the project's current thumbnail.
// When the project has none yet, it creates one and adds the layer.
func (h *handler) addLayerOnCurrent(c echo.Context, a authResult, project pgtype.UUID, typ string) error {
	sig, err := readThumbnailSignals(c.Request())
	if err != nil {
		return err
	}
	items, err := h.svc.List(c.Request().Context(), a.actor, project, "")
	if err != nil {
		return mapError(err)
	}
	var current thumbs.Thumbnail
	if len(items) == 0 {
		size := sig.Size
		if size == "" {
			size = "yt"
		}
		layout := sig.Layout
		if layout == "" {
			layout = "split"
		}
		name := sig.Name
		if name == "" {
			name = "Thumbnail"
		}
		current, err = h.svc.Create(c.Request().Context(), a.actor, project, thumbs.CreateInput{Name: name, Size: size, Layout: layout, Style: sig.Style, Spec: sig.Spec})
		if err != nil {
			return mapError(err)
		}
	} else {
		current = items[0]
	}
	var spec poster.Spec
	if err = json.Unmarshal(current.Spec, &spec); err != nil || len(spec.Size) != 2 {
		return echo.NewHTTPError(422, "invalid stored thumbnail spec")
	}
	input, err := layerInputFor(typ, spec, sig.Time)
	if err != nil {
		return err
	}
	rev := expectedRev(sig.Rev)
	if len(items) == 0 {
		rev = nil
	}
	t, _, err := h.svc.AddLayer(c.Request().Context(), a.actor, current.ID, rev, input)
	if err != nil {
		return h.patchError(c, a, err, current.ID)
	}
	return h.patch(c, a, t)
}

func (h *handler) importSpec(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	current, err := h.svc.Get(c.Request().Context(), a.actor, id)
	if err != nil {
		return mapError(err)
	}
	var sig struct {
		Spec          string            `json:"thumbSpec"`
		Sources       map[string]string `json:"thumbSources"`
		ConvertLegacy bool              `json:"thumbConvertLegacy"`
		Size          string            `json:"size"`
		Layout        string            `json:"layout"`
		Style         string            `json:"style"`
	}
	if err = datastar.ReadSignals(c.Request(), &sig); err != nil {
		return echo.NewHTTPError(400, "invalid import signals")
	}
	if sig.Spec == "" {
		sig.Spec = c.FormValue("spec")
	}
	in := thumbs.CreateInput{Name: current.Name, Size: sig.Size, Layout: sig.Layout, Style: sig.Style, Spec: json.RawMessage(sig.Spec), ConvertLegacy: sig.ConvertLegacy}
	if in.Size == "" {
		in.Size = current.Size
	}
	if in.Layout == "" {
		in.Layout = "split"
		var currentSpec poster.Spec
		if json.Unmarshal(current.Spec, &currentSpec) == nil && currentSpec.Layout != "" {
			in.Layout = currentSpec.Layout
		}
	}
	t, err := h.svc.ImportSpecSources(c.Request().Context(), a.actor, current.ProjectID, in, sig.Sources)
	if err != nil {
		return h.patchError(c, a, err, id)
	}
	return h.patch(c, a, t)
}
func (h *handler) history(c echo.Context) error {
	a, err := h.authenticate(c, false)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	t, err := h.svc.Get(c.Request().Context(), a.actor, id)
	if err != nil {
		return mapError(err)
	}
	history, err := h.svc.History(c.Request().Context(), a.actor, id, 50)
	if err != nil {
		return mapError(err)
	}
	data, err := h.buildEditor(c, a.actor, t.ProjectID, &t)
	if err != nil {
		return mapError(err)
	}
	for _, x := range history {
		data.History = append(data.History, thumbview.History{Rev: x.Rev, At: x.At.Format("2006-01-02 15:04"), Author: x.Author.Name, Kind: x.Author.Kind, Summary: x.Summary})
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.ThumbnailEditor(data), datastar.WithSelectorID("thumb-editor"))
}
func (h *handler) historyAction(redo bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		a, err := h.authenticate(c, true)
		if err != nil {
			return err
		}
		id, err := common.RequireUUIDParam(c, "tid")
		if err != nil {
			return err
		}
		t0, err := h.svc.Get(c.Request().Context(), a.actor, id)
		if err != nil {
			return mapError(err)
		}
		var t thumbs.Thumbnail
		if redo {
			t, err = h.svc.Redo(c.Request().Context(), a.actor, id, t0.Rev)
		} else {
			t, err = h.svc.Undo(c.Request().Context(), a.actor, id, t0.Rev)
		}
		if err != nil {
			return h.patchError(c, a, err, id)
		}
		return h.patch(c, a, t)
	}
}
func (h *handler) asset(c echo.Context) error {
	a, err := h.authenticate(c, false)
	if err != nil {
		return err
	}
	filename := c.Param("filename")
	if !strings.HasSuffix(filename, ".jpg") {
		return echo.NewHTTPError(404)
	}
	id, err := common.ParseUUID(strings.TrimSuffix(filename, ".jpg"))
	if err != nil {
		return echo.NewHTTPError(404)
	}
	t, err := h.svc.Get(c.Request().Context(), a.actor, id)
	if err != nil {
		return mapError(err)
	}
	if !t.AssetID.Valid {
		return echo.NewHTTPError(404, "thumbnail has not been rendered")
	}
	store := stitch.NewStore(h.db)
	owner, e := store.ResolveOwner(c.Request().Context(), a.actor.UserID, t.ProjectID)
	if e != nil {
		return mapError(thumbs.ErrNotFound)
	}
	asset, e := store.GetAsset(c.Request().Context(), owner, t.ProjectID, t.AssetID)
	if e != nil {
		return mapError(thumbs.ErrNotFound)
	}
	c.Response().Header().Set("Content-Type", "image/jpeg")
	c.Response().Header().Set("Cache-Control", "private, max-age=300")
	return c.File(filepath.Clean(asset.Path))
}

func (h *handler) historicalAsset(c echo.Context) error {
	// Signed MCP render URLs are scoped to an immutable thumbnail/render pair.
	// Still verify the database association before serving the referenced asset.
	if c.QueryParam("exp") != "" || c.QueryParam("sig") != "" {
		tid := c.Param("tid")
		filename := c.Param("filename")
		if !strings.HasSuffix(filename, ".jpg") {
			return echo.NewHTTPError(http.StatusNotFound)
		}
		assetID := strings.TrimSuffix(filename, ".jpg")
		if !mcp.ValidThumbnailAssetSignature(tid, assetID, c.QueryParam("exp"), c.QueryParam("sig"), time.Now()) {
			return echo.NewHTTPError(http.StatusUnauthorized, "invalid render capability")
		}
		var path, mime string
		err := h.db.QueryRow(c.Request().Context(), `
			SELECT a.path, a.mime
			FROM stitch_thumbnails t
			JOIN stitch_thumbnail_renders r ON r.thumbnail_id=t.id
			JOIN stitch_assets a ON a.id=r.asset_id AND a.project_id=t.project_id
			WHERE t.id=$1::uuid AND a.id=$2::uuid AND a.mime IN ('image/jpeg', 'image/png')`, tid, assetID).Scan(&path, &mime)
		if err != nil || !filepath.IsAbs(path) {
			return echo.NewHTTPError(http.StatusNotFound, "render asset not found")
		}
		if mime == "" {
			mime = "image/jpeg"
		}
		c.Response().Header().Set("Content-Type", mime)
		c.Response().Header().Set("Cache-Control", "private, max-age=300")
		return c.File(filepath.Clean(path))
	}
	a, err := h.authenticate(c, false)
	if err != nil {
		return err
	}
	tid, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	filename := c.Param("filename")
	if !strings.HasSuffix(filename, ".jpg") {
		return echo.NewHTTPError(http.StatusNotFound)
	}
	assetID, err := common.ParseUUID(strings.TrimSuffix(filename, ".jpg"))
	if err != nil {
		return echo.NewHTTPError(http.StatusNotFound)
	}
	t, err := h.svc.Get(c.Request().Context(), a.actor, tid)
	if err != nil {
		return mapError(err)
	}
	records, err := h.svc.RenderHistory(c.Request().Context(), a.actor, tid)
	if err != nil {
		return mapError(err)
	}
	associated := false
	for _, record := range records {
		if record.AssetID == assetID {
			associated = true
			break
		}
	}
	if !associated {
		return echo.NewHTTPError(http.StatusNotFound, "render asset not found")
	}
	owner, err := stitch.NewStore(h.db).ResolveOwner(c.Request().Context(), a.actor.UserID, t.ProjectID)
	if err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "project not found")
	}
	asset, err := stitch.NewStore(h.db).GetAsset(c.Request().Context(), owner, t.ProjectID, assetID)
	if err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "render asset not found")
	}
	c.Response().Header().Set("Content-Type", "image/jpeg")
	c.Response().Header().Set("Cache-Control", "private, max-age=300")
	return c.File(filepath.Clean(asset.Path))
}

func signedFrameStill(videoID string, at float64, width int) string {
	// Keep unchanged stills at the same URL across consecutive editor saves.
	if signed, err := mcp.SignFrameURL(videoID, at, width, time.Now().Truncate(time.Minute)); err == nil {
		return signed
	}
	return fmt.Sprintf("/frames/%s?t=%.3f&w=%d&fmt=jpg", videoID, at, width)
}

func signedThumbnailPreview(id, size string, width, rev int) string {
	if signed, err := mcp.SignThumbnailPreviewURL(id, size, width, rev, time.Now()); err == nil {
		return signed
	}
	if size == "" {
		return "/stitch/thumbnails/" + id + "/preview.jpg"
	}
	return fmt.Sprintf("/stitch/thumbnails/%s/preview.jpg?size=%s&w=%d&rev=%d", id, size, width, rev)
}

func signedRenderAsset(thumbnailID, assetID string) string {
	if signed, err := mcp.SignThumbnailAssetURL(thumbnailID, assetID, time.Now().Truncate(time.Minute)); err == nil {
		return signed
	}
	return "/stitch/thumbnails/" + thumbnailID + "/renders/" + assetID + ".jpg"
}

func (h *handler) signedPreview(c echo.Context) error {
	tid := strings.TrimSpace(c.Param("tid"))
	if !mcp.ValidThumbnailPreviewSignature(tid, c.QueryParam("size"), c.QueryParam("w"), c.QueryParam("rev"), c.QueryParam("exp"), c.QueryParam("sig"), time.Now()) {
		return echo.NewHTTPError(http.StatusUnauthorized, "invalid preview capability")
	}
	id, err := common.ParseUUID(tid)
	if err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "thumbnail not found")
	}
	ctx := c.Request().Context()
	row, err := h.db.Queries(ctx).GetStitchThumbnail(ctx, id)
	if err != nil || row == nil {
		return echo.NewHTTPError(http.StatusNotFound, "thumbnail not found")
	}
	if revText := strings.TrimSpace(c.QueryParam("rev")); revText != "" {
		rev, convErr := strconv.Atoi(revText)
		if convErr != nil || rev <= 0 {
			return echo.NewHTTPError(http.StatusUnauthorized, "invalid preview capability")
		}
		if int(row.Rev) != rev {
			return echo.NewHTTPError(http.StatusConflict, "thumbnail revision changed")
		}
	}
	if h.runtime.Renderer == nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "thumbnail renderer is unavailable")
	}
	artifact, err := h.runtime.Renderer.Render(h.previewSourceContext(ctx, row.Spec), row.ProjectID, json.RawMessage(row.Spec), false)
	if err != nil {
		return mapError(err)
	}
	c.Response().Header().Set("Cache-Control", "private, no-store")
	return c.Blob(http.StatusOK, "image/jpeg", artifact.JPEG)
}

func (h *handler) previewSourceContext(ctx context.Context, spec []byte) context.Context {
	var parsed struct {
		Video  string `json:"video"`
		Layers []struct {
			Type  string `json:"type"`
			Video string `json:"video"`
		} `json:"layers"`
	}
	if json.Unmarshal(spec, &parsed) != nil {
		return ctx
	}
	video := strings.TrimSpace(parsed.Video)
	for _, layer := range parsed.Layers {
		if layer.Type == "frame" && strings.TrimSpace(layer.Video) != "" {
			video = strings.TrimSpace(layer.Video)
			break
		}
	}
	if video == "" {
		return ctx
	}
	id, err := common.ParseUUID(video)
	if err != nil {
		return ctx
	}
	row, err := h.db.Queries(ctx).GetVideoByID(ctx, id)
	if err != nil || row == nil || !row.TenantID.Valid {
		return ctx
	}
	return plugin.WithTenantScope(ctx, row.TenantID.String(), true)
}

func (h *handler) preview(c echo.Context) error {
	if c.QueryParam("exp") != "" || c.QueryParam("sig") != "" {
		return h.signedPreview(c)
	}
	a, err := h.authenticate(c, false)
	if err != nil {
		return err
	}
	id, err := common.RequireUUIDParam(c, "tid")
	if err != nil {
		return err
	}
	var artifact thumbs.RenderArtifact
	if size := c.QueryParam("size"); size != "" {
		width, parseErr := strconv.Atoi(c.QueryParam("w"))
		if parseErr != nil || width < 1 || width > 640 {
			width = 480
		}
		rev, _ := strconv.Atoi(c.QueryParam("rev"))
		artifact, err = h.runtime.PreviewVariant(c.Request().Context(), a.actor, id, size, width, rev)
	} else {
		artifact, err = h.runtime.Preview(c.Request().Context(), a.actor, id, c.QueryParam("force") == "true")
	}
	if err != nil {
		return mapError(err)
	}
	c.Response().Header().Set("Cache-Control", "private, no-store")
	return c.Blob(http.StatusOK, "image/jpeg", artifact.JPEG)
}

func (h *handler) suggest(c echo.Context) error {
	a, err := h.authenticate(c, false)
	if err != nil {
		return err
	}
	project, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return err
	}
	items, err := h.runtime.SuggestProjectFrames(c.Request().Context(), a.actor, project, 8)
	if err != nil {
		return echo.NewHTTPError(http.StatusUnprocessableEntity, err.Error())
	}
	thumbsList, err := h.svc.List(c.Request().Context(), a.actor, project, "")
	if err != nil {
		return mapError(err)
	}
	if len(thumbsList) == 0 {
		return echo.NewHTTPError(http.StatusConflict, "create a thumbnail before loading frame suggestions")
	}
	selected := &thumbsList[0]
	if requested := c.QueryParam("thumbnail_id"); requested != "" {
		id, parseErr := common.ParseUUID(requested)
		if parseErr != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid thumbnail_id")
		}
		found := false
		for i := range thumbsList {
			if thumbsList[i].ID == id {
				selected = &thumbsList[i]
				found = true
				break
			}
		}
		if !found {
			return echo.NewHTTPError(http.StatusNotFound, "thumbnail not found")
		}
	}
	data, err := h.buildEditor(c, a.actor, project, selected)
	if err != nil {
		return mapError(err)
	}
	data.Suggestions = nil
	for _, item := range items {
		data.Suggestions = append(data.Suggestions, thumbview.Suggestion{Time: item.SourceTime, VideoID: item.VideoID, Tag: "moment", Score: fmt.Sprintf("%.2f", item.Score), FrameURL: signedFrameStill(item.VideoID, item.SourceTime, 320)})
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.ThumbnailEditor(data), datastar.WithSelectorID("thumb-editor"))
}

func (h *handler) unavailable(message string) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, err := h.authenticate(c, false); err != nil {
			return err
		}
		return echo.NewHTTPError(http.StatusNotImplemented, message)
	}
}
