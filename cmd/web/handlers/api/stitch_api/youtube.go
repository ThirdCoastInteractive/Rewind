package stitch_api

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

type youtubeRequest struct {
	Description string                   `json:"description"`
	Tags        []string                 `json:"tags"`
	Playlist    *string                  `json:"playlist,omitempty"`
	Chapters    *[]stitch.YouTubeChapter `json:"chapters,omitempty"`
}

func editorYouTube(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return err
		}
		var req youtubeRequest
		if err := editorJSON(c, &req); err != nil {
			return err
		}
		if req.Tags == nil {
			req.Tags = []string{}
		}
		store := stitch.NewStore(dbc)
		ctx := c.Request().Context()
		var snap stitch.Snapshot
		if req.Chapters == nil && req.Playlist == nil {
			snap, err = store.SetYouTube(ctx, owner, project, req.Description, req.Tags)
		} else {
			chapters := []stitch.YouTubeChapter{}
			playlist := ""
			if req.Chapters == nil || req.Playlist == nil {
				current, getErr := store.Get(ctx, owner, project)
				if getErr != nil {
					return editorError(c, getErr)
				}
				chapters = current.Chapters
				playlist = current.Playlist
			}
			if req.Chapters != nil {
				chapters = *req.Chapters
			}
			if req.Playlist != nil {
				playlist = *req.Playlist
			}
			snap, err = store.SetYouTubePackaging(ctx, owner, project, req.Description, req.Tags, chapters, playlist)
		}
		if err != nil {
			return editorError(c, err)
		}
		return c.JSON(http.StatusOK, snapshotJSON(snap))
	}
}
