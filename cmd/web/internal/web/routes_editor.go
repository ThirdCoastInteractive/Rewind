package web

import (
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/audio_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/font_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/thumbnail_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/internal/thumbs"
)

// Keep the editor, media and thumbnail endpoints on the same export root.
func (s *Webserver) registerEditorRoutes(apiGroup *echo.Group, exportsDir string) {
	stitch_api.RegisterEditor(apiGroup, s.sessionManager, s.dbc)
	stitch_api.RegisterStitchShare(apiGroup, s.sessionManager, s.dbc)
	stitch_api.RegisterEditorMedia(apiGroup, s.sessionManager, s.dbc, exportsDir)
	thumbnailRuntime := thumbs.NewRuntime(s.dbc, exportsDir)
	stitchPages := s.Group("/stitch")
	thumbnail_api.Register(stitchPages, s.sessionManager, s.dbc, thumbnailRuntime, exportsDir)
	thumbnail_api.RegisterLibrary(apiGroup, s.sessionManager, s.dbc, thumbnailRuntime, exportsDir)
	thumbnail_api.RegisterAssets(stitchPages, s.sessionManager, s.dbc)
	thumbnail_api.RegisterFrames(s.Echo, s.sessionManager, s.dbc)
	thumbnail_api.RegisterFeedback(s.Echo, s.sessionManager, s.dbc, thumbnailRuntime, exportsDir)
	apiGroup.GET("/audio", audio_api.HandleList(s.sessionManager))
	apiGroup.GET("/audio/json", audio_api.HandleJSON(s.sessionManager))
	apiGroup.GET("/audio/:id/file", audio_api.HandleFile(s.sessionManager))
	apiGroup.POST("/audio", audio_api.HandleUpload(s.sessionManager))
	apiGroup.GET("/fonts", font_api.HandleList(s.sessionManager))
	apiGroup.GET("/fonts/json", font_api.HandleJSON(s.sessionManager))
	apiGroup.GET("/fonts/catalog", font_api.HandleCatalog(s.sessionManager))
	apiGroup.POST("/fonts", font_api.HandleInstall(s.sessionManager))
	apiGroup.POST("/fonts/upload", font_api.HandleUpload(s.sessionManager, s.dbc))
	apiGroup.DELETE("/fonts/:id", font_api.HandleRemove(s.sessionManager))

	apiGroup.GET("/stitch/sources/json", stitch_api.HandleStitchSourceBrowserJSON(s.sessionManager, s.dbc))
	apiGroup.Match([]string{"GET", "HEAD"}, "/stitch/:id/download", stitch_api.HandleStitchDownload(s.sessionManager, s.dbc))
	apiGroup.GET("/stitch/:id/captions", stitch_api.HandleStitchCaptions(s.sessionManager, s.dbc))
	apiGroup.GET("/stitch/:id/poster", content.HandleExportsPoster(s.sessionManager, s.dbc))
	apiGroup.Match([]string{"GET", "HEAD"}, "/stitch/:id/stream", stitch_api.HandleStitchStream(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/projects", stitch_api.HandleCreateProject(s.sessionManager, s.dbc))
	apiGroup.DELETE("/stitch/projects/:id", stitch_api.HandleDeleteProject(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/folders", stitch_api.HandleCreateFolder(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/folders/:id/delete", stitch_api.HandleDeleteFolder(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/projects/:id/folder", stitch_api.HandleMoveProject(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/projects/:id/archive", content.HandleArchiveStitchProject(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/projects/:id/unarchive", content.HandleUnarchiveStitchProject(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/projects/:id/ready-for-upload", content.HandleStitchReadyForUpload(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/projects/:id/review-note", content.HandleStitchReviewNote(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/review/selection", content.HandleStitchReviewSelection(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/projects/:id/review-marks", content.HandleStitchReviewMarks(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/projects/:id/review-return", content.HandleStitchReviewReturn(s.sessionManager, s.dbc))
	apiGroup.POST("/stitch/projects/:id/review-drop", content.HandleStitchReviewDrop(s.sessionManager, s.dbc))
	content.RegisterStitchProjectMetaRoutes(apiGroup, s.sessionManager, s.dbc)
}
