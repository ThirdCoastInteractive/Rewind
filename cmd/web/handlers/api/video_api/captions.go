// package video_api provides video-related API handlers.
package video_api

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"
	xtlang "golang.org/x/text/language"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/fileserver"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleCaptions serves the video captions.
func HandleCaptions(sm *auth.SessionManager, dbc *db.DatabaseConnection, fs *fileserver.FileServer) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := sm.GetSession(c.Request()); err != nil {
			return c.String(401, "unauthorized")
		}

		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if _, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoUUID, plugin.ActionVideoRead); err != nil {
			return err
		}
		videoID := videoUUID.String()
		transcript, transcriptErr := dbc.Queries(c.Request().Context()).GetVideoTranscript(c.Request().Context(), videoUUID)
		if transcriptErr == nil {
			body, lang, cuesErr := storedTranscriptVTT(transcript)
			if cuesErr != nil {
				return echo.NewHTTPError(500, "could not read stored transcript")
			}
			if len(body) == 0 {
				return c.String(404, "captions not available")
			}
			if lang != "" {
				c.Response().Header().Set("Content-Language", lang)
			}
			c.Response().Header().Set("Cache-Control", "private, no-store")
			return c.Blob(200, "text/vtt; charset=utf-8", body)
		}
		if !errors.Is(transcriptErr, pgx.ErrNoRows) {
			return echo.NewHTTPError(500, "could not load stored transcript")
		}
		// Explicit audio repairs are authoritative; retain original sidecars as
		// archive evidence instead of serving their corrupted cues again.
		cache := "private, max-age=86400, stale-while-revalidate=3600"
		dir, dirErr := fileserver.GetVideoDirForID(c.Request().Context(), videoID)
		for _, name := range []string{videoID + ".captions.en.vtt", videoID + ".captions.und.vtt"} {
			if dirErr == nil && captions.FileIsSilenceOnly(filepath.Join(dir, name)) {
				continue
			}
			if err := fs.ServeKey(c, plugin.VideoKey(videoID, name), "text/vtt", cache, fileserver.ETagStrongSHA256); err == nil {
				return nil
			}
		}
		if b := plugin.Blobs(); b != nil {
			names, _ := b.List(c.Request().Context(), videoID+"/")
			for _, key := range names {
				base := strings.ToLower(filepath.Base(key))
				if !strings.HasPrefix(base, strings.ToLower(videoID)+".captions.") || !strings.HasSuffix(base, ".vtt") || strings.HasSuffix(base, ".src.vtt") {
					continue
				}
				if dirErr == nil && captions.FileIsSilenceOnly(filepath.Join(dir, filepath.Base(key))) {
					continue
				}
				if err := fs.ServeKey(c, key, "text/vtt", cache, fileserver.ETagStrongSHA256); err == nil {
					return nil
				}
			}
		}
		return c.String(404, "captions not available")
	}
}

func storedTranscriptVTT(transcript *db.VideoTranscript) ([]byte, string, error) {
	if transcript == nil {
		return nil, "", nil
	}
	cues, err := captions.CuesFromStoredTranscript(transcript.Cues, transcript.Raw)
	if err != nil {
		return nil, "", err
	}
	if captions.SilenceOnly(cues) {
		return nil, "", nil
	}
	var body strings.Builder
	if err := captions.WriteVTT(&body, cues); err != nil {
		return nil, "", err
	}
	return []byte(body.String()), xtlang.Tag(transcript.Lang).String(), nil
}
