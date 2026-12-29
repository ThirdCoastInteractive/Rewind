package stitch_api

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/audiobeds"
)

const maxCensorUploadBytes = 40 << 20

func editorCensorAudioUpload(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid project")
		}
		if editorReadOnly(c, sm, dbc, owner, project) {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("project is read only"))
		}
		header, err := c.FormFile("file")
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("choose an audio file to upload"))
		}
		if header.Size <= 0 || header.Size > maxCensorUploadBytes {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("audio file must be smaller than 40 MB"))
		}
		ext := strings.ToLower(filepath.Ext(header.Filename))
		switch ext {
		case ".ogg", ".oga", ".mp3", ".wav", ".flac", ".m4a", ".aac", ".opus":
		default:
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("unsupported audio file type"))
		}
		src, err := header.Open()
		if err != nil {
			return err
		}
		defer src.Close()
		root := audiobeds.Dir()
		if err = os.MkdirAll(root, 0o755); err != nil {
			return err
		}
		tmp, err := os.CreateTemp(root, ".stitch-censor-upload-*")
		if err != nil {
			return err
		}
		tmpPath := tmp.Name()
		defer os.Remove(tmpPath)
		written, copyErr := io.Copy(tmp, io.LimitReader(src, maxCensorUploadBytes+1))
		closeErr := tmp.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if written <= 0 || written > maxCensorUploadBytes {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("audio file must be smaller than 40 MB"))
		}
		id := "censor-" + uuid.NewString()
		if err = os.Rename(tmpPath, filepath.Join(root, id+ext)); err != nil {
			return err
		}
		snapshot, err := ReadProject(c, dbc, owner, project)
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
			templates.StitchSettingsFragment(project.String(), snapshot, audiobeds.List(), editorFontFamilies(), editorCensorConfig(c.Request().Context(), snapshot.Document), false),
			datastar.WithSelectorID("stitch-settings-content"),
		)
	}
}
