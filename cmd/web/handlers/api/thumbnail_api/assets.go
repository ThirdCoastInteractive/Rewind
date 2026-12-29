package thumbnail_api

import (
	"errors"
	"io"
	"net/http"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/thumbassets"
)

type uploadedAsset struct {
	Kind string `json:"kind"`
	Pack string `json:"pack"`
	Key  string `json:"key"`
	Path string `json:"path"`
}

// RegisterAssets installs POST /thumbnail-assets on g.
// The web server mounts g at /stitch, so the route is POST /stitch/thumbnail-assets.
// The multipart form fields are kind, pack, key, and file.
// Authentication matches Register: a session user, or a bearer token with mcp:write.
func RegisterAssets(g *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	h := &handler{sm: sm, db: dbc}
	g.POST("/thumbnail-assets", h.postThumbnailAsset)
}

func (h *handler) postThumbnailAsset(c echo.Context) error {
	if _, err := h.authenticate(c, true); err != nil {
		return err
	}
	data, mime, err := readAssetUpload(c)
	if err != nil {
		return err
	}
	kind := c.FormValue("kind")
	pack := c.FormValue("pack")
	key := c.FormValue("key")
	path, err := thumbassets.SaveUpload(kind, pack, key, data, mime)
	if err != nil {
		if errors.Is(err, thumbassets.ErrRejected) {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "could not store thumbnail asset")
	}
	return c.JSON(http.StatusOK, uploadedAsset{Kind: kind, Pack: pack, Key: key, Path: path})
}

func readAssetUpload(c echo.Context) ([]byte, string, error) {
	fh, err := c.FormFile("file")
	if err != nil {
		return nil, "", echo.NewHTTPError(http.StatusBadRequest, "file is required")
	}
	if fh.Size > int64(thumbassets.MaxUploadBytes) {
		return nil, "", echo.NewHTTPError(http.StatusBadRequest, "file exceeds 2MiB")
	}
	src, err := fh.Open()
	if err != nil {
		return nil, "", echo.NewHTTPError(http.StatusBadRequest, "file is required")
	}
	defer src.Close()
	data, err := io.ReadAll(io.LimitReader(src, int64(thumbassets.MaxUploadBytes)+1))
	if err != nil {
		return nil, "", echo.NewHTTPError(http.StatusBadRequest, "file is unreadable")
	}
	mime := ""
	if fh.Header != nil {
		mime = fh.Header.Get("Content-Type")
	}
	return data, mime, nil
}
