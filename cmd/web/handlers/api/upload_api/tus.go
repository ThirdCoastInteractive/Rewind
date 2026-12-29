package upload_api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const (
	tusVersion        = "1.0.0"
	maxTusUploadBytes = 128 << 30
	maxTusChunkBytes  = 64 << 20
	tusStateName      = "state.json"
)

var (
	errTusNotFound   = errors.New("not found")
	errTusConflict   = errors.New("conflict")
	errTusBadRequest = errors.New("bad request")
	errTusTooLarge   = errors.New("too large")
	errTusIncomplete = errors.New("incomplete")

	tusLocksMu sync.Mutex
	tusLocks   = map[string]*sync.Mutex{}
)

// tusState is the on-disk resume record for one archive upload.
type tusState struct {
	ID       string `json:"id"`
	Owner    string `json:"owner"`
	Filename string `json:"filename"`
	Ext      string `json:"ext"`
	Title    string `json:"title"`
	Length   int64  `json:"length"`
	Offset   int64  `json:"offset"`
	Created  bool   `json:"created"`
}

// tusReady is written outside the spool directory once the video file is complete.
type tusReady struct {
	Owner    string `json:"owner"`
	Filename string `json:"filename"`
	Title    string `json:"title"`
	Ext      string `json:"ext"`
	Size     int64  `json:"size"`
}

// tusReceipt is the ingest job created for a finished upload.
type tusReceipt struct {
	Owner         string `json:"owner,omitempty"`
	IngestJobID   string `json:"ingest_job_id"`
	DownloadJobID string `json:"download_job_id"`
	Filename      string `json:"filename"`
	Size          int64  `json:"size"`
}

type tusFileBody struct {
	Filename string `json:"filename"`
}

// MountTus registers resumable archive uploads.
// Live serves POST /api/uploads itself and must not mount this.
func MountTus(e *echo.Echo, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	if e == nil || plugin.LiveIngest() != nil {
		return
	}
	api := e.Group("/api")
	api.POST("/uploads", handleTusStart(sm))
	api.POST("/uploads/:videoId/complete", handleTusComplete(sm, dbc))
	tus := api.Group("/tus")
	tus.Use(middleware.BodyLimit("64M"))
	tus.POST("/:id", handleTusCreate(sm))
	tus.HEAD("/:id", handleTusHead(sm))
	tus.PATCH("/:id", handleTusPatch(sm))
}

func handleTusStart(sm *auth.SessionManager) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, err := tusOwner(c, sm)
		if err != nil {
			return err
		}
		var body tusFileBody
		if err := c.Bind(&body); err != nil {
			return tusJSON(c, http.StatusBadRequest, "filename")
		}
		name, ext, title, ok := cleanUploadName(body.Filename)
		if !ok {
			return tusJSON(c, http.StatusBadRequest, "unsupported file type: "+strings.ToLower(filepath.Ext(body.Filename)))
		}
		id := uuid.NewString()
		dir := filepath.Join(spoolRoot, id)
		if err := os.MkdirAll(dir, 0755); err != nil {
			slog.Error("tus spool", "error", err)
			return tusJSON(c, http.StatusInternalServerError, "failed to create spool directory")
		}
		st := tusState{ID: id, Owner: owner, Filename: name, Ext: ext, Title: title}
		if err := saveState(dir, st); err != nil {
			_ = os.RemoveAll(dir)
			slog.Error("tus state", "error", err)
			return tusJSON(c, http.StatusInternalServerError, "failed to create upload")
		}
		slog.Info("tus upload started", "id", id, "filename", name)
		c.Response().Header().Set("Cache-Control", "no-store")
		return c.JSON(http.StatusOK, map[string]string{
			"uploadUrl": "/api/tus/" + id,
			"videoId":   id,
			"key":       id,
		})
	}
}

func handleTusCreate(sm *auth.SessionManager) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, err := tusOwner(c, sm)
		if err != nil {
			return err
		}
		if !tusVersionOK(c) {
			return tusJSON(c, http.StatusPreconditionFailed, "unsupported tus version")
		}
		id, ok := parseUploadID(c.Param("id"))
		if !ok {
			return tusJSON(c, http.StatusBadRequest, "invalid upload")
		}
		length, err := strconv.ParseInt(c.Request().Header.Get("Upload-Length"), 10, 64)
		if err != nil || length <= 0 {
			return tusJSON(c, http.StatusBadRequest, "invalid upload length")
		}
		if length > maxTusUploadBytes {
			return tusJSON(c, http.StatusRequestEntityTooLarge, "file is larger than 128GB")
		}
		unlock := lockUpload(id)
		defer unlock()
		dir := filepath.Join(spoolRoot, id)
		st, err := loadState(dir)
		if err != nil || st.Owner != owner {
			return tusJSON(c, http.StatusNotFound, "not found")
		}
		if st.Created && st.Length != length {
			setTusHeaders(c, st.Offset, st.Length)
			return tusJSON(c, http.StatusConflict, "upload length changed")
		}
		existed := st.Created
		if !st.Created {
			release, err := storage.ReserveMedia(c.Request().Context(), uint64(length))
			if err != nil {
				return writeTusErr(c, err)
			}
			release(0)
			st.Created = true
			st.Length = length
			st.Offset = 0
			part := partPath(dir, id)
			f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0644)
			if err != nil {
				slog.Error("tus part", "error", err)
				return tusJSON(c, http.StatusInternalServerError, "failed to create upload")
			}
			if err := f.Truncate(0); err != nil {
				f.Close()
				return tusJSON(c, http.StatusInternalServerError, "failed to create upload")
			}
			f.Close()
			if err := saveState(dir, st); err != nil {
				return tusJSON(c, http.StatusInternalServerError, "failed to create upload")
			}
		}
		c.Response().Header().Set("Location", "/api/tus/"+id)
		setTusHeaders(c, st.Offset, st.Length)
		if existed {
			return c.NoContent(http.StatusOK)
		}
		return c.NoContent(http.StatusCreated)
	}
}

func handleTusHead(sm *auth.SessionManager) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, err := tusOwner(c, sm)
		if err != nil {
			return err
		}
		if !tusVersionOK(c) {
			return tusJSON(c, http.StatusPreconditionFailed, "unsupported tus version")
		}
		id, ok := parseUploadID(c.Param("id"))
		if !ok {
			return tusJSON(c, http.StatusBadRequest, "invalid upload")
		}
		unlock := lockUpload(id)
		defer unlock()
		offset, length, err := uploadSpan(id, owner)
		if err != nil {
			return writeTusErr(c, err)
		}
		setTusHeaders(c, offset, length)
		return c.NoContent(http.StatusOK)
	}
}

// uploadSpan reports the committed offset. A finished upload stays readable
// after its part file is gone so a dropped complete request can resume.
func uploadSpan(id, owner string) (offset, length int64, err error) {
	if ready, readErr := readReady(id); readErr == nil {
		if ready.Owner != owner {
			return 0, 0, errTusNotFound
		}
		return ready.Size, ready.Size, nil
	}
	if rec, readErr := readReceipt(id); readErr == nil {
		if rec.Owner != "" && rec.Owner != owner {
			return 0, 0, errTusNotFound
		}
		return rec.Size, rec.Size, nil
	}
	st, readErr := loadState(filepath.Join(spoolRoot, id))
	if readErr != nil || st.Owner != owner || !st.Created {
		return 0, 0, errTusNotFound
	}
	return st.Offset, st.Length, nil
}

func handleTusPatch(sm *auth.SessionManager) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, err := tusOwner(c, sm)
		if err != nil {
			return err
		}
		if !tusVersionOK(c) {
			return tusJSON(c, http.StatusPreconditionFailed, "unsupported tus version")
		}
		id, ok := parseUploadID(c.Param("id"))
		if !ok {
			return tusJSON(c, http.StatusBadRequest, "invalid upload")
		}
		sent, err := strconv.ParseInt(c.Request().Header.Get("Upload-Offset"), 10, 64)
		if err != nil || sent < 0 {
			return tusJSON(c, http.StatusBadRequest, "invalid upload offset")
		}
		unlock := lockUpload(id)
		defer unlock()
		dir := filepath.Join(spoolRoot, id)
		st, err := loadState(dir)
		if err != nil || st.Owner != owner || !st.Created {
			return tusJSON(c, http.StatusNotFound, "not found")
		}
		if sent != st.Offset {
			setTusHeaders(c, st.Offset, st.Length)
			return tusJSON(c, http.StatusConflict, "conflict")
		}
		next, err := writeChunk(c.Request().Context(), dir, &st, c.Request().Body, c.Request().ContentLength)
		if err != nil {
			if errors.Is(err, errTusConflict) {
				setTusHeaders(c, st.Offset, st.Length)
			}
			return writeTusErr(c, err)
		}
		setTusHeaders(c, next, st.Length)
		return c.NoContent(http.StatusNoContent)
	}
}

func handleTusComplete(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, err := tusOwner(c, sm)
		if err != nil {
			return err
		}
		id, ok := parseUploadID(c.Param("videoId"))
		if !ok {
			return tusJSON(c, http.StatusBadRequest, "invalid upload")
		}
		var body tusFileBody
		if err := c.Bind(&body); err != nil {
			return tusJSON(c, http.StatusBadRequest, "filename")
		}
		unlock := lockUpload(id)
		defer unlock()
		if rec, err := readReceipt(id); err == nil {
			c.Response().Header().Set("Cache-Control", "no-store")
			return c.JSON(http.StatusOK, receiptBody(rec))
		}
		ready, err := finishTusFiles(owner, id, body.Filename)
		if err != nil {
			return writeTusErr(c, err)
		}
		if dbc == nil {
			return tusJSON(c, http.StatusInternalServerError, "unavailable")
		}
		spoolDir := filepath.Join(spoolRoot, id)
		infoPath := filepath.Join(spoolDir, id+".info.json")
		srcURL := "upload://" + id + "/" + ready.Filename
		job, err := dbc.Queries(c.Request().Context()).EnqueueUploadIngestJob(c.Request().Context(), &db.EnqueueUploadIngestJobParams{
			URL:          srcURL,
			ArchivedBy:   ownerUUID(owner),
			SpoolDir:     &spoolDir,
			InfoJsonPath: &infoPath,
		})
		if err != nil {
			slog.Error("tus enqueue", "id", id, "error", err)
			return tusJSON(c, http.StatusInternalServerError, "failed to enqueue ingest job")
		}
		rec := tusReceipt{
			Owner:         owner,
			IngestJobID:   job.IngestJobID.String(),
			DownloadJobID: job.DownloadJobID.String(),
			Filename:      ready.Filename,
			Size:          ready.Size,
		}
		if err := writeReceipt(id, rec); err != nil {
			slog.Error("tus receipt", "id", id, "error", err)
		} else {
			_ = os.Remove(readyPath(id))
		}
		slog.Info("tus upload queued", "id", id, "download_job_id", rec.DownloadJobID, "size", rec.Size)
		c.Response().Header().Set("Cache-Control", "no-store")
		return c.JSON(http.StatusOK, receiptBody(rec))
	}
}

func finishTusFiles(owner, id, filename string) (tusReady, error) {
	if ready, err := readReady(id); err == nil {
		if ready.Owner != owner {
			return tusReady{}, errTusNotFound
		}
		if err := videoReady(id, ready); err != nil {
			return tusReady{}, err
		}
		return ready, nil
	}
	dir := filepath.Join(spoolRoot, id)
	st, err := loadState(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return tusReady{}, errTusNotFound
		}
		return tusReady{}, err
	}
	if st.Owner != owner {
		return tusReady{}, errTusNotFound
	}
	name, _, _, ok := cleanUploadName(filename)
	if !ok || name != st.Filename {
		return tusReady{}, errTusBadRequest
	}
	if !st.Created || st.Offset != st.Length {
		return tusReady{}, errTusIncomplete
	}
	ready := tusReady{Owner: owner, Filename: st.Filename, Title: st.Title, Ext: st.Ext, Size: st.Length}
	if err := materializeUpload(dir, id, ready); err != nil {
		return tusReady{}, err
	}
	if err := writeReady(id, ready); err != nil {
		return tusReady{}, err
	}
	if err := os.Remove(filepath.Join(dir, tusStateName)); err != nil && !os.IsNotExist(err) {
		return tusReady{}, err
	}
	return ready, nil
}

func materializeUpload(dir, id string, ready tusReady) error {
	video := videoPath(dir, id, ready.Ext)
	part := partPath(dir, id)
	info, err := os.Stat(video)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(part, video); err != nil {
			return err
		}
		info, err = os.Stat(video)
		if err != nil {
			return err
		}
	}
	if info.Size() != ready.Size {
		return errTusIncomplete
	}
	infoPath := filepath.Join(dir, id+".info.json")
	if _, err := os.Stat(infoPath); err == nil {
		return nil
	}
	payload := map[string]any{
		"id":           id,
		"title":        ready.Title,
		"extractor":    "local_upload",
		"webpage_url":  "upload://" + ready.Filename,
		"original_url": "upload://" + ready.Filename,
		"upload_date":  localUploadDate(ready.Filename, time.Now()),
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(infoPath, raw)
}

func videoReady(id string, ready tusReady) error {
	info, err := os.Stat(videoPath(filepath.Join(spoolRoot, id), id, ready.Ext))
	if err != nil {
		if os.IsNotExist(err) {
			return errTusNotFound
		}
		return err
	}
	if info.Size() != ready.Size {
		return errTusIncomplete
	}
	if _, err := os.Stat(filepath.Join(spoolRoot, id, id+".info.json")); err != nil {
		if os.IsNotExist(err) {
			return errTusNotFound
		}
		return err
	}
	return nil
}

func writeChunk(ctx context.Context, dir string, st *tusState, body io.Reader, claimed int64) (int64, error) {
	remaining := st.Length - st.Offset
	if remaining <= 0 {
		return st.Offset, errTusConflict
	}
	if claimed < 0 {
		claimed = 0
	}
	if claimed > maxTusChunkBytes {
		return st.Offset, errTusTooLarge
	}
	if claimed > remaining {
		return st.Offset, errTusBadRequest
	}
	limit := min(remaining, int64(maxTusChunkBytes))
	if claimed > 0 && claimed < limit {
		limit = claimed
	}
	release, err := storage.ReserveMedia(ctx, uint64(limit))
	if err != nil {
		return st.Offset, err
	}
	var n int64
	defer func() { release(uint64(n)) }()
	f, err := os.OpenFile(partPath(dir, st.ID), os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return st.Offset, err
	}
	defer f.Close()
	// A crashed patch can leave bytes past the committed offset. Drop them
	// before writing so a resume replaces the torn tail.
	if err := f.Truncate(st.Offset); err != nil {
		return st.Offset, err
	}
	if _, err := f.Seek(st.Offset, io.SeekStart); err != nil {
		return st.Offset, err
	}
	n, copyErr := io.Copy(f, io.LimitReader(body, limit))
	if n == 0 {
		if copyErr != nil {
			return st.Offset, copyErr
		}
		return st.Offset, errTusBadRequest
	}
	if err := f.Sync(); err != nil {
		return st.Offset, err
	}
	prev := st.Offset
	st.Offset += n
	if err := saveState(dir, *st); err != nil {
		st.Offset = prev
		return prev, err
	}
	if prev>>30 != st.Offset>>30 || st.Offset == st.Length {
		slog.Info("tus upload", "id", st.ID, "offset", st.Offset, "length", st.Length)
	}
	return st.Offset, nil
}

func cleanUploadName(filename string) (name, ext, title string, ok bool) {
	name = strings.TrimSpace(filename)
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	ext = strings.ToLower(filepath.Ext(name))
	if !allowedExts[ext] {
		return "", "", "", false
	}
	title = localUploadTitle(name)
	if title == "" || title == "." || title == ".." || strings.ContainsAny(title, "/\\\x00") {
		return "", "", "", false
	}
	return name, ext, title, true
}

func parseUploadID(raw string) (string, bool) {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	return id.String(), true
}

func tusOwner(c echo.Context, sm *auth.SessionManager) (string, error) {
	user, _, err := common.RequireSessionUser(c, sm)
	if err != nil {
		return "", err
	}
	if !user.Valid {
		return "", echo.NewHTTPError(http.StatusUnauthorized)
	}
	return uuid.UUID(user.Bytes).String(), nil
}

func ownerUUID(owner string) pgtype.UUID {
	var u pgtype.UUID
	_ = u.Scan(owner)
	return u
}

func tusVersionOK(c echo.Context) bool {
	return c.Request().Header.Get("Tus-Resumable") == tusVersion
}

func setTusHeaders(c echo.Context, offset, length int64) {
	h := c.Response().Header()
	h.Set("Tus-Resumable", tusVersion)
	h.Set("Upload-Offset", strconv.FormatInt(offset, 10))
	if length > 0 {
		h.Set("Upload-Length", strconv.FormatInt(length, 10))
	}
	h.Set("Cache-Control", "no-store")
}

func tusJSON(c echo.Context, code int, msg string) error {
	return c.JSON(code, map[string]string{"error": msg})
}

func writeTusErr(c echo.Context, err error) error {
	switch {
	case errors.Is(err, storage.ErrDiskLow):
		return tusJSON(c, http.StatusInsufficientStorage, err.Error())
	case errors.Is(err, errTusNotFound):
		return tusJSON(c, http.StatusNotFound, "not found")
	case errors.Is(err, errTusConflict):
		return tusJSON(c, http.StatusConflict, "conflict")
	case errors.Is(err, errTusTooLarge):
		return tusJSON(c, http.StatusRequestEntityTooLarge, "chunk is too large")
	case errors.Is(err, errTusIncomplete):
		return tusJSON(c, http.StatusConflict, "upload is incomplete")
	case errors.Is(err, errTusBadRequest):
		return tusJSON(c, http.StatusBadRequest, "invalid upload")
	default:
		slog.Error("tus upload", "error", err)
		return tusJSON(c, http.StatusInternalServerError, "upload failed")
	}
}

func receiptBody(rec tusReceipt) map[string]any {
	return map[string]any{
		"ingest_job_id":   rec.IngestJobID,
		"download_job_id": rec.DownloadJobID,
		"filename":        rec.Filename,
		"size":            rec.Size,
	}
}

func lockUpload(id string) func() {
	tusLocksMu.Lock()
	m := tusLocks[id]
	if m == nil {
		m = &sync.Mutex{}
		tusLocks[id] = m
	}
	tusLocksMu.Unlock()
	m.Lock()
	return m.Unlock
}

func loadState(dir string) (tusState, error) {
	raw, err := os.ReadFile(filepath.Join(dir, tusStateName))
	if err != nil {
		return tusState{}, err
	}
	var st tusState
	if err := json.Unmarshal(raw, &st); err != nil {
		return tusState{}, err
	}
	return st, nil
}

func saveState(dir string, st tusState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, tusStateName), raw)
}

func partPath(dir, id string) string {
	return filepath.Join(dir, id+".part")
}

func videoPath(dir, id, ext string) string {
	return filepath.Join(dir, id+ext)
}

func readyPath(id string) string {
	return filepath.Join(spoolRoot, id+".ready.json")
}

func receiptPath(id string) string {
	return filepath.Join(spoolRoot, id+".done.json")
}

func readReady(id string) (tusReady, error) {
	raw, err := os.ReadFile(readyPath(id))
	if err != nil {
		return tusReady{}, err
	}
	var ready tusReady
	if err := json.Unmarshal(raw, &ready); err != nil {
		return tusReady{}, err
	}
	return ready, nil
}

func writeReady(id string, ready tusReady) error {
	raw, err := json.Marshal(ready)
	if err != nil {
		return err
	}
	return writeAtomic(readyPath(id), raw)
}

func readReceipt(id string) (tusReceipt, error) {
	raw, err := os.ReadFile(receiptPath(id))
	if err != nil {
		return tusReceipt{}, err
	}
	var rec tusReceipt
	if err := json.Unmarshal(raw, &rec); err != nil {
		return tusReceipt{}, err
	}
	if rec.DownloadJobID == "" || rec.IngestJobID == "" {
		return tusReceipt{}, errTusNotFound
	}
	return rec, nil
}

func writeReceipt(id string, rec tusReceipt) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return writeAtomic(receiptPath(id), raw)
}

func writeAtomic(dest string, raw []byte) error {
	tmp := dest + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}
