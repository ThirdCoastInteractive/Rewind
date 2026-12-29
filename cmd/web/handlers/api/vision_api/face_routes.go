package vision_api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

func registerFaceRoutes(e *echo.Echo, dbc *db.DatabaseConnection, guard echo.MiddlewareFunc) {
	e.GET("/api/face-index-selection/status", func(c echo.Context) error {
		id, err := vision.UUID(strings.TrimSpace(c.QueryParam("video_id")))
		if err != nil || !id.Valid {
			return echo.NewHTTPError(http.StatusBadRequest, "video_id is required")
		}
		ctx := c.Request().Context()
		if _, err = common.RequireVideo(c, dbc.Queries(ctx), id, plugin.ActionVideoRead); err != nil {
			return err
		}
		state, err := vision.ReadFaceScanState(ctx, dbc.Queries(ctx), id)
		if err != nil {
			slog.Warn("read face scan state", "video_id", id, "error", err)
		}
		var people []templates.FacePersonLink
		if state.Status == "succeeded" {
			if asset, assetErr := vision.Asset(ctx, dbc.Queries(ctx), id); assetErr == nil {
				fingerprint := frames.MediaFingerprint(asset)
				rows, rowsErr := dbc.Pool.Query(ctx, `
					SELECT id, name, face_id FROM (
						SELECT DISTINCT ON (p.id) p.id, p.name, f.id AS face_id
						FROM face_observations f
						JOIN face_index_sets s ON s.id=f.set_id
						JOIN people p ON p.id=f.person_id
						WHERE s.video_id=$1 AND s.asset_fingerprint=$2 AND s.active AND s.status='succeeded'
						AND f.eligible AND NOT f.dismissed AND p.merged_into IS NULL
						ORDER BY p.id, f.score DESC NULLS LAST, f.sample_ts, f.id
					) found
					ORDER BY name, id`, id, fingerprint)
				if rowsErr == nil {
					for rows.Next() {
						var person templates.FacePersonLink
						if rows.Scan(&person.ID, &person.Name, &person.FaceID) == nil {
							if strings.TrimSpace(person.Name) == "" {
								person.Name = "Unnamed person"
							}
							people = append(people, person)
						}
					}
					rows.Close()
				}
			}
		}
		if isDatastar(c) {
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.FaceSelectionStatusFragment(id.String(), state.Status, state.Progress, state.Message, people), datastar.WithSelectorID("face-index-status"))
		}
		return c.JSON(http.StatusOK, map[string]string{"video_id": id.String(), "status": state.Status, "message": state.Message, "progress": state.Progress})
	}, guard)

	e.POST("/api/people/:id/representative", func(c echo.Context) error {
		personID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		var in struct {
			FaceID string `json:"face_id" form:"face_id"`
		}
		if err = c.Bind(&in); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "face_id is required")
		}
		faceID, err := vision.UUID(strings.TrimSpace(in.FaceID))
		if err != nil || !faceID.Valid {
			return echo.NewHTTPError(http.StatusBadRequest, "valid face_id is required")
		}
		var videoID pgtype.UUID
		var assetFingerprint string
		err = dbc.Pool.QueryRow(c.Request().Context(), `
			SELECT s.video_id,s.asset_fingerprint
			FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id JOIN people p ON p.id=$1
			JOIN videos v ON v.id=s.video_id
			WHERE f.id=$2 AND f.person_id=p.id AND f.assignment IN ('manual','automatic')
			AND f.eligible AND NOT f.dismissed AND s.active AND p.merged_into IS NULL
			AND s.status='succeeded' AND v.deleted_at IS NULL`, personID, faceID,
		).Scan(&videoID, &assetFingerprint)
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "assigned face not found")
		}
		if _, err = common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite); err != nil {
			return err
		}
		asset, err := vision.Asset(c.Request().Context(), dbc.Queries(c.Request().Context()), videoID)
		if err != nil || assetFingerprint == "" || frames.MediaFingerprint(asset) != assetFingerprint {
			return echo.NewHTTPError(http.StatusConflict, "video changed since this face was indexed")
		}
		rows, err := dbc.Queries(c.Request().Context()).SetPersonRepresentative(c.Request().Context(), &db.SetPersonRepresentativeParams{PersonID: personID, FaceID: faceID})
		if err != nil {
			return err
		}
		if rows == 0 {
			return echo.NewHTTPError(http.StatusConflict, "face is no longer assigned to this person")
		}
		if strings.Contains(c.Request().Header.Get("Content-Type"), "application/json") {
			return c.JSON(http.StatusOK, map[string]string{"person_id": personID.String(), "face_id": faceID.String()})
		}
		return c.Redirect(http.StatusSeeOther, "/people/"+personID.String())
	}, guard)

	e.GET("/api/people/:id/representative", func(c echo.Context) error {
		personID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		var videoID, setID pgtype.UUID
		var fingerprint string
		var sampleIndex, faceIndex int32
		err = dbc.Pool.QueryRow(c.Request().Context(), `
			SELECT s.video_id,s.id,s.asset_fingerprint,f.sample_index,f.face_index
			FROM people p JOIN face_observations f ON f.id=p.representative_id
			JOIN face_index_sets s ON s.id=f.set_id JOIN videos v ON v.id=s.video_id
			WHERE p.id=$1 AND p.merged_into IS NULL AND NOT p.hidden AND f.person_id=p.id AND f.eligible AND NOT f.dismissed AND s.active AND s.status='succeeded' AND v.deleted_at IS NULL`, personID,
		).Scan(&videoID, &setID, &fingerprint, &sampleIndex, &faceIndex)
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "representative preview unavailable")
		}
		video, err := common.RequireVideoPreviewMetadata(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoRead)
		if err != nil {
			return err
		}
		videoPath := ""
		if video.VideoPath != nil {
			videoPath = *video.VideoPath
		}
		videoDuration := 0.0
		if video.DurationSeconds != nil {
			videoDuration = float64(*video.DurationSeconds)
		}
		asset, err := frames.Resolve(videoID.String(), videoPath, videoDuration)
		if err != nil || fingerprint == "" || frames.MediaFingerprint(asset) != fingerprint {
			return echo.NewHTTPError(http.StatusNotFound, "representative preview unavailable")
		}
		crop, err := frames.ReadFacePreview(asset, fingerprint, setID.String(), sampleIndex, faceIndex)
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "representative preview unavailable")
		}
		c.Response().Header().Set("Cache-Control", "private, max-age=60")
		return c.Blob(http.StatusOK, "image/jpeg", crop)
	}, guard)

	e.GET("/api/faces/:id/preview", func(c echo.Context) error {
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		var videoID, setID pgtype.UUID
		var ref, fingerprint string
		var boxJSON []byte
		var width, height int
		var at float64
		var sampleIndex, faceIndex int32
		err = func() error {
			v, err := sqlcQueries(dbc.Pool).FaceRoutesRegisterFaceRoutes4Args(c.Request().Context(), id)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&videoID, v.VideoID); err != nil {
				return err
			}
			if err = sqlcAssign(&setID, v.ID); err != nil {
				return err
			}
			if err = sqlcAssign(&ref, v.FrameRef); err != nil {
				return err
			}
			if err = sqlcAssign(&boxJSON, v.Box); err != nil {
				return err
			}
			if err = sqlcAssign(&width, v.Width); err != nil {
				return err
			}
			if err = sqlcAssign(&height, v.Height); err != nil {
				return err
			}
			if err = sqlcAssign(&at, v.SampleTs); err != nil {
				return err
			}
			if err = sqlcAssign(&fingerprint, v.AssetFingerprint); err != nil {
				return err
			}
			if err = sqlcAssign(&sampleIndex, v.SampleIndex); err != nil {
				return err
			}
			if err = sqlcAssign(&faceIndex, v.FaceIndex); err != nil {
				return err
			}
			return nil
		}()
		if err != nil {
			return err
		}
		asset, err := facePreviewAsset(c, dbc, videoID)
		if err != nil {
			return err
		}
		if fingerprint == "" || frames.MediaFingerprint(asset) != fingerprint {
			return echo.NewHTTPError(http.StatusConflict, "video changed since this detection was recorded")
		}
		// A prepared crop is stored against the media fingerprint. The frame
		// reference also carries a seek-sheet hash, which changes without the
		// video file changing and must not hide a crop that is already on disk.
		if crop, readErr := frames.ReadFacePreview(asset, fingerprint, setID.String(), sampleIndex, faceIndex); readErr == nil {
			c.Response().Header().Set("Cache-Control", "private, max-age=60")
			return c.Blob(http.StatusOK, "image/jpeg", crop)
		}
		refVideo, refTime, _, _, err := frames.ParseReference(ref)
		if err != nil || refVideo != videoID.String() || math.Abs(refTime-at) > .01 {
			return echo.NewHTTPError(http.StatusNotFound, "face preview unavailable")
		}
		frame, ok := frames.Default.CachedReference(ref)
		if !ok {
			return echo.NewHTTPError(http.StatusNotFound, "face preview is not in the prepared preview cache")
		}
		crop, err := cropFace(boxJSON, width, height, frame.JPEG)
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "face preview unavailable")
		}
		c.Response().Header().Set("Cache-Control", "private, max-age=60")
		return c.Blob(http.StatusOK, "image/jpeg", crop)
	}, guard)

	// Preview extraction is explicit and bounded to one frame. Page rendering and
	// the GET image route above are cache-only and never invoke FFmpeg.
	e.POST("/api/faces/:id/preview", func(c echo.Context) error {
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		var videoID, setID pgtype.UUID
		var ref, fingerprint string
		var boxJSON []byte
		var at float64
		var width, height int
		var sampleIndex, faceIndex int32
		err = func() error {
			v, err := sqlcQueries(dbc.Pool).FaceRoutesRegisterFaceRoutes4Args(ctx, id)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&videoID, v.VideoID); err != nil {
				return err
			}
			if err = sqlcAssign(&setID, v.ID); err != nil {
				return err
			}
			if err = sqlcAssign(&ref, v.FrameRef); err != nil {
				return err
			}
			if err = sqlcAssign(&boxJSON, v.Box); err != nil {
				return err
			}
			if err = sqlcAssign(&width, v.Width); err != nil {
				return err
			}
			if err = sqlcAssign(&height, v.Height); err != nil {
				return err
			}
			if err = sqlcAssign(&at, v.SampleTs); err != nil {
				return err
			}
			if err = sqlcAssign(&fingerprint, v.AssetFingerprint); err != nil {
				return err
			}
			if err = sqlcAssign(&sampleIndex, v.SampleIndex); err != nil {
				return err
			}
			if err = sqlcAssign(&faceIndex, v.FaceIndex); err != nil {
				return err
			}
			return nil
		}()
		if err != nil {
			return err
		}
		face := templates.UnassignedFaceReview{ID: id.String(), PreviewURL: "/api/faces/" + id.String() + "/preview", Timestamp: at}
		fail := func(message string) error {
			if !isDatastar(c) {
				return echo.NewHTTPError(http.StatusConflict, message)
			}
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.FacePreviewLoader(face, message, false), datastar.WithSelectorID("face-preview-"+id.String()))
		}
		asset, err := facePreviewAsset(c, dbc, videoID)
		if err != nil {
			return err
		}
		if fingerprint == "" || frames.MediaFingerprint(asset) != fingerprint {
			return fail("This video changed since detection. The saved face box may no longer match, so it was not applied.")
		}
		if _, readErr := frames.ReadFacePreview(asset, fingerprint, setID.String(), sampleIndex, faceIndex); readErr == nil {
			c.Response().Header().Set("Cache-Control", "no-store")
			if !isDatastar(c) {
				return c.Redirect(http.StatusSeeOther, "/people#face-review-title")
			}
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.FacePreviewLoader(face, "Preview loaded from the current video.", true), datastar.WithSelectorID("face-preview-"+id.String()))
		}
		refVideo, refTime, _, _, parseErr := frames.ParseReference(ref)
		if parseErr != nil || refVideo != videoID.String() || math.Abs(refTime-at) > .01 {
			return fail("Saved detection reference is invalid; this preview cannot be loaded.")
		}
		decoded, err := frames.Default.Get(ctx, asset, []float64{at}, "detail", 1280)
		if err != nil || len(decoded) != 1 || decoded[0].Error != "" {
			return fail("Could not load this frame. You can try again.")
		}
		if _, err = cropFace(boxJSON, width, height, decoded[0].JPEG); err != nil {
			return fail("The saved face box is invalid, so this preview could not be shown.")
		}
		_ = frames.StoreFacePreview(asset, fingerprint, setID.String(), sampleIndex, faceIndex, boxJSON, width, height, decoded[0].JPEG)
		frames.Default.CacheReference(ref, decoded[0])
		c.Response().Header().Set("Cache-Control", "no-store")
		if !isDatastar(c) {
			return c.Redirect(http.StatusSeeOther, "/people#face-review-title")
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.FacePreviewLoader(face, "Preview loaded from the current video.", true), datastar.WithSelectorID("face-preview-"+id.String()))
	}, guard)

	e.POST("/api/face-index-selection", func(c echo.Context) error {
		var in struct {
			VideoID string `json:"video_id" form:"video_id"`
			Enabled bool   `json:"enabled" form:"enabled"`
		}
		if err := c.Bind(&in); err != nil {
			return err
		}
		id, err := vision.UUID(in.VideoID)
		if err != nil || !id.Valid {
			return echo.NewHTTPError(http.StatusBadRequest, "video_id is required")
		}
		ctx := c.Request().Context()
		if _, err = common.RequireVideo(c, dbc.Queries(ctx), id, plugin.ActionVideoWrite); err != nil {
			return err
		}
		status := "disabled"
		message := ""
		if in.Enabled {
			selected := vision.SelectFaceIndex(ctx, dbc, id)
			status, message = selected.Status, selected.Message
		} else if err = dbc.Queries(ctx).SelectFaceVideo(ctx, &db.SelectFaceVideoParams{VideoID: id, Enabled: false}); err != nil {
			return err
		}
		if strings.Contains(c.Request().Header.Get("Content-Type"), "application/json") {
			return c.JSON(http.StatusOK, map[string]any{"video_id": id.String(), "enabled": in.Enabled, "status": status, "message": message})
		}
		destination := "/videos/" + id.String() + "?section=processing&face_scan_status=" + url.QueryEscape(status)
		if message != "" {
			destination += "&face_scan_message=" + url.QueryEscape(message)
		}
		return c.Redirect(http.StatusSeeOther, destination)
	}, guard)

	e.POST("/api/face-index-selection/bulk", func(c echo.Context) error {
		var in struct {
			VideoIDs         []string `json:"video_ids"`
			SelectedVideoIDs []string `json:"selectedVideoIds"`
		}
		if err := c.Bind(&in); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "video_ids is required")
		}
		if len(in.VideoIDs) == 0 {
			in.VideoIDs = in.SelectedVideoIDs
		}
		if len(in.VideoIDs) == 0 || len(in.VideoIDs) > 100 {
			return echo.NewHTTPError(http.StatusBadRequest, "select between 1 and 100 videos")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		results := make([]templates.FaceSelectionStatus, 0, len(in.VideoIDs))
		modelAvailable := true
		seen := map[string]bool{}
		for _, rawID := range in.VideoIDs {
			id, parseErr := vision.UUID(strings.TrimSpace(rawID))
			if parseErr != nil || !id.Valid {
				results = append(results, templates.FaceSelectionStatus{VideoID: rawID, Status: "rejected", Message: "invalid video id"})
				continue
			}
			key := id.String()
			if seen[key] {
				results = append(results, templates.FaceSelectionStatus{VideoID: key, Status: "rejected", Message: "duplicate video id"})
				continue
			}
			seen[key] = true
			video, accessErr := common.RequireVideo(c, q, id, plugin.ActionVideoWrite)
			if accessErr != nil || video == nil {
				results = append(results, templates.FaceSelectionStatus{VideoID: key, Status: "rejected", Message: "video is not writable"})
				continue
			}
			selected := vision.SelectFaceIndex(ctx, dbc, id)
			if selected.Message == "face model is unavailable" {
				modelAvailable = false
			}
			results = append(results, templates.FaceSelectionStatus{VideoID: key, Title: video.Title, Status: selected.Status, Message: selected.Message})
		}
		if isDatastar(c) {
			if err := datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.FaceSelectionResults(results), datastar.WithSelectorID("face-index-selection-results")); err != nil {
				return err
			}
			return nil
		}
		return c.JSON(http.StatusOK, map[string]any{"results": results, "model_available": modelAvailable})
	}, guard)

	e.POST("/api/faces/:id", func(c echo.Context) error {
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		observation, err := q.GetFaceObservation(ctx, id)
		if err != nil {
			return err
		}
		video, accessErr := common.RequireVideo(c, q, observation.VideoID, plugin.ActionVideoWrite)
		if accessErr != nil {
			return accessErr
		}
		asset, err := vision.Asset(ctx, q, observation.VideoID)
		if err != nil {
			return err
		}
		if observation.AssetFingerprint == "" || frames.MediaFingerprint(asset) != observation.AssetFingerprint {
			return faceCorrectionError(c, id.String(), "This video changed since detection. The saved face box is no longer safe to assign.", http.StatusConflict)
		}
		var in struct {
			PersonID string `json:"person_id" form:"person_id"`
			Dismiss  bool   `json:"dismiss" form:"dismiss"`
		}
		if err = c.Bind(&in); err != nil {
			return faceCorrectionError(c, id.String(), "Could not read the face decision. Please try again.", http.StatusBadRequest)
		}
		person, err := vision.UUID(in.PersonID)
		if err != nil {
			return faceCorrectionError(c, id.String(), "Choose a valid named person.", http.StatusBadRequest)
		}
		personName := ""
		if !in.Dismiss && strings.TrimSpace(in.PersonID) != "" {
			err = func() error {
				v, err := sqlcQueries(dbc.Pool).FaceRoutesRegisterFaceRoutes5Args(ctx, person, video.TenantID)
				if err != nil {
					return err
				}
				if err = sqlcAssign(&personName, v); err != nil {
					return err
				}
				return nil
			}()
			if err != nil {
				return faceCorrectionError(c, id.String(), "Choose a named person from the current directory.", http.StatusBadRequest)
			}
		}
		if err = vision.CorrectFace(ctx, dbc, id, person, in.Dismiss); err != nil {
			if !strings.Contains(c.Request().Header.Get("Content-Type"), "application/json") && isDatastar(c) {
				return faceCorrectionError(c, id.String(), "Could not save this face correction. Please try again.", http.StatusInternalServerError)
			}
			return err
		}
		if strings.Contains(c.Request().Header.Get("Content-Type"), "application/json") {
			return c.JSON(http.StatusOK, map[string]any{"face_id": id.String(), "person_id": in.PersonID, "dismissed": in.Dismiss})
		}
		message := "Face unassigned and removed from the unassigned list."
		if personName != "" {
			message = "Face assigned to " + personName + " and removed from the unassigned list."
		}
		if in.Dismiss {
			message = "Detection dismissed and removed from the unassigned list."
		}
		if !isDatastar(c) {
			return c.Redirect(http.StatusSeeOther, "/people#face-review-title")
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.FaceCorrectionResult(id.String(), message), datastar.WithSelectorID("face-card-"+id.String()), datastar.WithModeReplace())
	}, guard)
}

// facePreviewAsset resolves the archived file without loading the video's info or comments.
func facePreviewAsset(c echo.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) (frames.Asset, error) {
	meta, err := common.RequireVideoPreviewMetadata(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoRead)
	if err != nil {
		return frames.Asset{}, err
	}
	path := ""
	if meta.VideoPath != nil {
		path = *meta.VideoPath
	}
	duration := 0.0
	if meta.DurationSeconds != nil {
		duration = float64(*meta.DurationSeconds)
	}
	asset, err := frames.Resolve(uuid.UUID(videoID.Bytes).String(), path, duration)
	if err != nil {
		return frames.Asset{}, echo.NewHTTPError(http.StatusNotFound, "video not found")
	}
	return asset, nil
}

func isDatastar(c echo.Context) bool {
	return strings.EqualFold(c.Request().Header.Get("Datastar-Request"), "true")
}

func faceCorrectionError(c echo.Context, faceID, message string, status int) error {
	if !isDatastar(c) {
		return echo.NewHTTPError(status, message)
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.FaceCorrectionStatus(faceID, message, false), datastar.WithSelectorID("face-correction-status-"+faceID))
}

func cropFace(boxJSON []byte, width, height int, jpegBytes []byte) ([]byte, error) {
	var box map[string]float64
	if err := json.Unmarshal(boxJSON, &box); err != nil || width <= 0 || height <= 0 {
		return nil, fmt.Errorf("invalid face box")
	}
	x1, ok1 := box["x1"]
	y1, ok2 := box["y1"]
	x2, ok3 := box["x2"]
	y2, ok4 := box["y2"]
	if !ok1 || !ok2 || !ok3 || !ok4 || x1 < 0 || y1 < 0 || x2 <= x1 || y2 <= y1 || x2 > float64(width) || y2 > float64(height) {
		return nil, fmt.Errorf("invalid face box")
	}
	return frames.CropJPEG(jpegBytes, x1/float64(width), y1/float64(height), (x2-x1)/float64(width), (y2-y1)/float64(height))
}
