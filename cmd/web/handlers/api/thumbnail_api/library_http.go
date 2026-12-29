package thumbnail_api

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/imagegen"
	"thirdcoast.systems/rewind/internal/library"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/thumbs"
	"thirdcoast.systems/rewind/internal/thumbview"
)

// RegisterLibrary installs the shared plate and clipart upload routes.
func RegisterLibrary(g *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection, runtime thumbs.Runtime, exportsDir string) {
	h := &handler{sm: sm, db: dbc, svc: runtime.Service, runtime: runtime, exportsDir: exportsDir}
	g.POST("/library/uploads", h.createLibraryUpload)
	g.POST("/library/uploads/:id", h.finalizeLibraryUpload)
	g.GET("/library/versions/:id", h.libraryVersionPNG)
	g.GET("/library/assets", h.libraryAssets)
	g.POST("/library/import", h.importLibrary)
}

func (h *handler) createLibraryUpload(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	store := h.libraryStore()
	if store == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "library is unavailable")
	}
	id, exp, remain, err := store.CreateUpload(c.Request().Context(), a.actor.UserID)
	if err != nil {
		return mapError(err)
	}
	sig := libraryUploadMAC(id.String(), exp.Unix())
	return c.JSON(http.StatusOK, map[string]any{
		"upload_id": id.String(), "expires": exp.Unix(), "remaining_bytes": remain,
		"put_url": "/api/library/uploads/" + id.String() + "?exp=" + strconv.FormatInt(exp.Unix(), 10) + "&sig=" + sig,
	})
}

func (h *handler) finalizeLibraryUpload(c echo.Context) error {
	id, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return err
	}
	body, err := io.ReadAll(io.LimitReader(c.Request().Body, library.MaxImportBytes+1))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "empty upload")
	}
	if int64(len(body)) > library.MaxImportBytes {
		return echo.NewHTTPError(http.StatusRequestEntityTooLarge, "upload exceeds the size cap")
	}
	owner, err := h.libraryWriter(c, id)
	if err != nil {
		return err
	}
	kind := c.QueryParam("kind")
	if kind == "" {
		kind = "clipart"
	}
	saved, err := h.libraryStore().FinalizeUpload(c.Request().Context(), id, body, kind, c.QueryParam("title"), owner)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(http.StatusOK, map[string]any{
		"asset_id": saved.AssetID.String(), "library_version_id": saved.ID.String(), "sha256": saved.SHA256,
	})
}

func (h *handler) libraryWriter(c echo.Context, upload pgtype.UUID) (pgtype.UUID, error) {
	if a, err := h.authenticate(c, true); err == nil {
		row, rowErr := h.libraryUpload(c, upload)
		if rowErr != nil {
			return pgtype.UUID{}, rowErr
		}
		if row.OwnerID.Valid && a.actor.UserID.Valid && row.OwnerID.Bytes != a.actor.UserID.Bytes {
			return pgtype.UUID{}, echo.NewHTTPError(http.StatusNotFound, "library asset not found")
		}
		if row.OwnerID.Valid {
			return row.OwnerID, nil
		}
		return a.actor.UserID, nil
	}
	exp, _ := strconv.ParseInt(c.QueryParam("exp"), 10, 64)
	if exp < time.Now().Unix() || !validLibraryUploadMAC(upload.String(), exp, c.QueryParam("sig")) {
		return pgtype.UUID{}, echo.NewHTTPError(http.StatusUnauthorized, "upload signature is invalid")
	}
	row, err := h.libraryUpload(c, upload)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return row.OwnerID, nil
}

func (h *handler) libraryUpload(c echo.Context, upload pgtype.UUID) (*db.LibraryUpload, error) {
	if h.db == nil {
		return nil, echo.NewHTTPError(http.StatusServiceUnavailable, "library is unavailable")
	}
	row, err := h.db.Queries(c.Request().Context()).GetLibraryUpload(c.Request().Context(), upload)
	if err != nil || row == nil {
		return nil, echo.NewHTTPError(http.StatusNotFound, "library asset not found")
	}
	return row, nil
}

func (h *handler) libraryVersionPNG(c echo.Context) error {
	if _, err := h.authenticate(c, false); err != nil {
		return err
	}
	var id pgtype.UUID
	if id.Scan(c.Param("id")) != nil {
		return echo.NewHTTPError(http.StatusNotFound, "library asset not found")
	}
	row, err := h.db.Queries(c.Request().Context()).GetLibraryVersion(c.Request().Context(), id)
	if err != nil || row == nil || strings.TrimSpace(row.Path) == "" {
		return echo.NewHTTPError(http.StatusNotFound, "library asset not found")
	}
	if err = pathInsideExports(h.exportsRoot(), row.Path); err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "library asset not found")
	}
	return c.File(row.Path)
}

func (h *handler) exportsRoot() string {
	if root := strings.TrimSpace(h.exportsDir); root != "" {
		return root
	}
	if root := strings.TrimSpace(os.Getenv("EXPORTS_DIR")); root != "" {
		return root
	}
	return "/exports"
}

func pathInsideExports(root, path string) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return os.ErrPermission
	}
	info, err := os.Lstat(absPath)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return os.ErrPermission
	}
	return nil
}

func (h *handler) libraryAssets(c echo.Context) error {
	a, err := h.authenticate(c, false)
	if err != nil {
		return err
	}
	store := h.libraryStore()
	if store == nil {
		return c.JSON(http.StatusOK, map[string]any{"assets": []any{}})
	}
	rows, err := store.Search(c.Request().Context(), c.QueryParam("kind"), c.QueryParam("show_key"), c.QueryParam("q"), a.actor.UserID)
	if err != nil {
		return mapError(err)
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"library_version_id": row.ID.String(), "title": row.Title, "kind": row.Kind, "model_id": row.ModelID,
		})
	}
	return c.JSON(http.StatusOK, map[string]any{"assets": out})
}

func (h *handler) importLibrary(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	var body struct {
		URL   string `json:"url"`
		Kind  string `json:"kind"`
		Title string `json:"title"`
		Path  string `json:"path"`
	}
	if err = json.NewDecoder(c.Request().Body).Decode(&body); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "import url is required")
	}
	if strings.TrimSpace(body.Path) != "" {
		return echo.NewHTTPError(http.StatusBadRequest, library.ErrUploadPath.Error())
	}
	raw, mime, err := library.ImportURL(c.Request().Context(), body.URL)
	if err != nil {
		return mapError(err)
	}
	if mime != "image/png" {
		return echo.NewHTTPError(http.StatusUnprocessableEntity, "import must be a png")
	}
	kind := body.Kind
	if kind == "" {
		kind = "clipart"
	}
	saved, err := h.libraryStore().Save(c.Request().Context(), library.SaveInput{
		Kind: kind, Title: body.Title, Owner: a.actor.UserID, PNG: raw, Source: "import", CreatedBy: a.actor.UserID,
	})
	if err != nil {
		return mapError(err)
	}
	return c.JSON(http.StatusOK, map[string]any{"asset_id": saved.AssetID.String(), "library_version_id": saved.ID.String()})
}

func (h *handler) generateImage(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	project, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return err
	}
	var sig struct {
		Prompt string `json:"thumbGenPrompt"`
		Mode   string `json:"thumbGenMode"`
		Seed   int64  `json:"thumbGenSeed"`
		Width  int    `json:"thumbGenWidth"`
		Height int    `json:"thumbGenHeight"`
		Video  string `json:"thumbGenVideo"`
	}
	_ = datastar.ReadSignals(c.Request(), &sig)
	if sig.Prompt == "" {
		sig.Prompt = c.QueryParam("prompt")
	}
	if sig.Mode == "" {
		sig.Mode = c.QueryParam("mode")
	}
	if sig.Mode == "" {
		sig.Mode = "background"
	}
	var video pgtype.UUID
	if strings.TrimSpace(sig.Video) != "" {
		if video.Scan(sig.Video) != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid video_id")
		}
	}
	row, err := imagegen.Enqueue(c.Request().Context(), h.db.Queries(c.Request().Context()), video, imagegen.Request{
		Prompt: sig.Prompt, Seed: sig.Seed, Width: sig.Width, Height: sig.Height, Mode: sig.Mode,
		OwnerID: a.actor.UserID.String(), ProjectID: project.String(),
	})
	if err != nil {
		return mapError(err)
	}
	return h.patchJob(c, imageJobView(project.String(), row))
}

func (h *handler) imageJob(c echo.Context) error {
	if _, err := h.authenticate(c, false); err != nil {
		return err
	}
	project, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return err
	}
	var row *db.MlJob
	if raw := c.QueryParam("job"); raw != "" {
		var id pgtype.UUID
		if id.Scan(raw) == nil && h.db != nil {
			row, _ = h.db.Queries(c.Request().Context()).GetMLJob(c.Request().Context(), id)
		}
	}
	if row == nil && h.db != nil {
		row, _ = h.db.Queries(c.Request().Context()).LatestImageGenJob(c.Request().Context(), project.String())
	}
	if row != nil && checkpointString(row.Checkpoint, "project_id") != "" && checkpointString(row.Checkpoint, "project_id") != project.String() {
		row = nil
	}
	return h.patchJob(c, imageJobView(project.String(), row))
}

func (h *handler) cancelImageJob(c echo.Context) error {
	if _, err := h.authenticate(c, true); err != nil {
		return err
	}
	project, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return err
	}
	var id pgtype.UUID
	if id.Scan(c.QueryParam("job")) != nil && h.db != nil {
		if row, qerr := h.db.Queries(c.Request().Context()).LatestImageGenJob(c.Request().Context(), project.String()); qerr == nil && row != nil {
			id = row.ID
		}
	}
	if id.Valid && h.db != nil {
		_, _ = h.db.Queries(c.Request().Context()).CancelMLJob(c.Request().Context(), id)
	}
	return h.imageJob(c)
}

func (h *handler) patchJob(c echo.Context, job thumbview.ImageJob) error {
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.ThumbnailJob(job), datastar.WithSelectorID("thumb-job"))
}

func (h *handler) libraryStore() *library.Store {
	if h.svc != nil && h.svc.Library() != nil {
		return h.svc.Library()
	}
	if h.db == nil {
		return nil
	}
	return library.New(h.db, h.exportsDir)
}

func imageJobView(project string, row *db.MlJob) thumbview.ImageJob {
	job := thumbview.ImageJob{Status: "idle", CancelURL: "/stitch/projects/" + project + "/image-job/cancel"}
	if row == nil {
		return job
	}
	job.ID = row.ID.String()
	job.Status = row.Status
	job.Error = row.LastError
	job.Step, job.Steps = checkpointPair(row.Checkpoint)
	job.CancelURL += "?job=" + job.ID
	return job
}

func checkpointPair(raw []byte) (int, int) {
	var body struct {
		Step  int `json:"step"`
		Steps int `json:"steps"`
	}
	_ = json.Unmarshal(raw, &body)
	return body.Step, body.Steps
}

func checkpointString(raw []byte, key string) string {
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	text, _ := body[key].(string)
	return text
}

func libraryUploadMAC(id string, exp int64) string {
	mac := hmac.New(sha256.New, []byte(strings.TrimSpace(os.Getenv("SESSION_SECRET"))))
	_, _ = mac.Write([]byte("POST\n/api/library/uploads/" + id + "\n" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func validLibraryUploadMAC(id string, exp int64, got string) bool {
	want := libraryUploadMAC(id, exp)
	if len(got) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

type feedSize struct {
	key, label string
	w, h       int
}

func feedPreviews(size string, width, height int) []feedSize {
	if width < 1 {
		width = 1280
	}
	if height < 1 {
		height = 720
	}
	items := []feedSize{{key: "feed", label: "Feed", w: 320}, {key: "mobile", label: "Mobile", w: 168}}
	if size == "short" {
		items[1].w = 94
		items[1].label = "Mobile"
	}
	for i := range items {
		items[i].h = height * items[i].w / width
	}
	return items
}

func feedReadability(spec poster.Spec, previewW, targetW int) string {
	if previewW < 1 || targetW < 1 {
		return ""
	}
	scale := float64(previewW) / float64(targetW)
	var notes []string
	for _, layer := range spec.Layers {
		if layer.Type == "text" && layer.Size*scale > 0 && layer.Size*scale < 18 {
			notes = append(notes, "text may be unreadable at feed size")
			break
		}
	}
	for _, layer := range spec.Layers {
		if layer.Type == "frame" && len(layer.Box) == 4 && layer.Box[2]*scale < 24 {
			notes = append(notes, "a face box may collapse at feed size")
			break
		}
	}
	return strings.Join(notes, "; ")
}
