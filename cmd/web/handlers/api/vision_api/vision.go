// Package vision_api serves visual retrieval and frames.
package vision_api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Register installs authenticated visual tools and pages on the application router.
func Register(e *echo.Echo, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	guard := func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if _, _, err := common.RequireSessionUser(c, sm); err != nil {
				return echo.NewHTTPError(401, "authentication required")
			}
			return next(c)
		}
	}
	e.GET("/visual", func(c echo.Context) error {
		_, name, _ := common.RequireSessionUser(c, sm)
		ctx := c.Request().Context()
		var channels []*db.ListVisionChannelsRow
		var creators []*db.ListVisionCreatorsRow
		// Global index metadata is safe only for the shared OSS catalog.
		// Live keeps tenant-scoped video selection and access-checked results.
		pickerOnly := c.Request().Header.Get("X-Rewind-Fragment") == "scene-picker"
		if !pickerOnly && !common.LiveWorkspaceWrite() {
			var err error
			channels, err = dbc.Queries(ctx).ListVisionChannels(ctx)
			if err != nil {
				return err
			}
			creators, err = dbc.Queries(ctx).ListVisionCreators(ctx)
			if err != nil {
				return err
			}
		}
		options := templates.VisualPageOptions{Query: c.QueryParam("q"), Channel: c.QueryParam("channel_id"), Creator: c.QueryParam("creator_id"), Reference: c.QueryParam("reference_id"), VideoID: c.QueryParam("video_id"), VideoQuery: c.QueryParam("video_q"), Message: c.QueryParam("msg")}
		if c.QueryParam("err") != "" {
			options.Message = c.QueryParam("err")
		}
		if !common.DenyUnscopedLibrary(c) {
			search := strings.TrimSpace(options.VideoQuery)
			params := &db.ListVideosPaginatedParams{Query: &search, PageLimit: 30, SortOrder: "newest"}
			common.WithActorTenant(c, params)
			videos, listErr := dbc.Queries(ctx).ListVideosPaginated(ctx, params)
			if listErr != nil {
				return listErr
			}
			seen := map[string]bool{}
			actor := common.ActorFrom(c)
			guards := plugin.Guards()
			for _, video := range videos {
				// ListVideosPaginated already enforces the actor's tenant scope. Avoid
				// reloading each complete video row just to ask the action guard.
				if guards != nil && !guards.Allow(ctx, actor, plugin.ActionVideoWrite, video.ID.String()) {
					continue
				}
				options.Videos = append(options.Videos, templates.VisualVideoChoice{ID: video.ID.String(), Title: visualVideoLabel(video.Title, video.Uploader)})
				seen[video.ID.String()] = true
			}
			if options.VideoID != "" && !seen[options.VideoID] {
				if id, err := vision.UUID(options.VideoID); err == nil && id.Valid {
					if video, err := common.RequireVideo(c, dbc.Queries(ctx), id, plugin.ActionVideoWrite); err == nil {
						options.Videos = append([]templates.VisualVideoChoice{{ID: video.ID.String(), Title: visualVideoLabel(video.Title, video.Uploader)}}, options.Videos...)
					}
				}
			}
		}
		if pickerOnly {
			sse := datastar.NewSSE(c.Response(), c.Request())
			if err := sse.PatchElementTempl(templates.VisualPickerSearch(options), datastar.WithSelectorID("visual-picker-search")); err != nil {
				return err
			}
			if err := sse.PatchElementTempl(templates.VisualVideoPicker(options), datastar.WithSelectorID("visual-video-picker")); err != nil {
				return err
			}
			query := c.Request().URL.Query()
			query.Del("datastar")
			href := c.Request().URL.Path
			if encoded := query.Encode(); encoded != "" {
				href += "?" + encoded
			}
			path, _ := json.Marshal(href)
			return sse.ExecuteScript(fmt.Sprintf("window.RewindFragmentForms?.applied('scene-picker', %s)", path))
		}
		return templates.VisualPage(name, channels, creators, options).Render(ctx, c.Response())
	}, guard)
	e.GET("/api/visual/search", func(c echo.Context) error {
		owner, _, _ := common.RequireSessionUser(c, sm)
		in := vision.SearchInput{Text: c.QueryParam("q"), ReferenceID: c.QueryParam("reference_id"), FrameRef: c.QueryParam("frame_ref"), VideoID: c.QueryParam("video_id"), ChannelID: c.QueryParam("channel_id"), CreatorID: c.QueryParam("creator_id")}
		rows, err := vision.Search(c.Request().Context(), dbc, owner, in)
		if err == nil {
			allowed := rows[:0]
			for _, row := range rows {
				if _, accessErr := common.RequireVideo(c, dbc.Queries(c.Request().Context()), row.Hit.VideoID, plugin.ActionVideoRead); accessErr == nil {
					allowed = append(allowed, row)
				}
			}
			rows = allowed
		}
		if c.QueryParam("render") == "1" {
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			sse := datastar.NewSSE(c.Response(), c.Request())
			if err := sse.PatchElementTempl(templates.VisualResults(rows, msg)); err != nil {
				return err
			}
			return sse.PatchSignals([]byte(`{"visualBusy":false}`))
		}
		if err != nil {
			return echo.NewHTTPError(400, err.Error())
		}
		return c.JSON(200, rows)
	}, guard)
	e.POST("/api/visual-index", func(c echo.Context) error {
		var in vision.IndexRange
		if strings.Contains(c.Request().Header.Get("Content-Type"), "application/json") {
			if err := c.Bind(&in); err != nil {
				return err
			}
		} else {
			in.VideoID = c.FormValue("video_id")
			in.Dense = c.FormValue("dense") == "true"
			if v := c.FormValue("start"); v != "" {
				n, err := strconv.ParseFloat(v, 64)
				if err != nil {
					return visualIndexError(c, echo.NewHTTPError(400, "invalid start"))
				}
				in.Start = jsnum.F(n)
			}
			if v := c.FormValue("end"); v != "" {
				n, err := strconv.ParseFloat(v, 64)
				if err != nil {
					return visualIndexError(c, echo.NewHTTPError(400, "invalid end"))
				}
				in.End = jsnum.F(n)
			}
		}
		videoID, parseErr := vision.UUID(in.VideoID)
		if parseErr != nil || !videoID.Valid {
			return visualIndexError(c, echo.NewHTTPError(400, "Choose a video to index"))
		}
		if _, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite); err != nil {
			return visualIndexError(c, err)
		}
		id, err := vision.QueueRange(c.Request().Context(), dbc, in)
		if err != nil {
			return visualIndexError(c, echo.NewHTTPError(400, err.Error()))
		}
		if c.Request().Header.Get("X-Rewind-Fragment") == "scene-index" {
			return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.VisualIndexStatus("Scene indexing queued. Processing runs in the background."), datastar.WithSelectorID("visual-index-status"))
		}
		if strings.Contains(c.Request().Header.Get("Content-Type"), "application/json") {
			return c.JSON(202, map[string]any{"job_id": id.String()})
		}
		return c.Redirect(303, "/visual?section=indexing&video_id="+url.QueryEscape(in.VideoID)+"&msg="+url.QueryEscape("Scene indexing queued. Processing runs in the background."))
	}, guard)
	e.POST("/api/visual-references", func(c echo.Context) error {
		owner, _, _ := common.RequireSessionUser(c, sm)
		c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, 8<<20)
		f, err := c.FormFile("image")
		if err != nil {
			return visualReferenceError(c, echo.NewHTTPError(400, "Choose a JPEG, PNG, or WebP image up to 8 MB"))
		}
		file, err := f.Open()
		if err != nil {
			return visualReferenceError(c, err)
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, 8<<20))
		if err != nil {
			return visualReferenceError(c, err)
		}
		client := vision.FromEnv()
		model, err := vision.ModelReady(c.Request().Context(), dbc.Queries(c.Request().Context()), client, vision.CLIPModel)
		if err != nil {
			return visualReferenceError(c, err)
		}
		prediction, err := client.Predict(c.Request().Context(), "", raw)
		if err != nil {
			return visualReferenceError(c, err)
		}
		vector, err := vision.Normalize(prediction.CLIP)
		if err != nil {
			return visualReferenceError(c, err)
		}
		ref, err := dbc.Queries(c.Request().Context()).CreateVisualReference(c.Request().Context(), &db.CreateVisualReferenceParams{OwnerID: owner, ModelID: model.Fingerprint, Embedding: vector})
		if err != nil {
			return visualReferenceError(c, err)
		}
		if c.FormValue("redirect") == "1" {
			return c.Redirect(303, "/visual?section=reference&reference_id="+ref.ID.String())
		}
		return c.JSON(201, ref)
	}, guard)
	e.GET("/api/videos/:id/frame", func(c echo.Context) error {
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if _, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), id, plugin.ActionVideoRead); err != nil {
			return err
		}
		t, err := strconv.ParseFloat(c.QueryParam("t"), 64)
		if err != nil {
			return echo.NewHTTPError(400, "invalid timestamp")
		}
		asset, err := vision.Asset(c.Request().Context(), dbc.Queries(c.Request().Context()), id)
		if err != nil {
			return err
		}
		fs, err := frames.Default.Get(c.Request().Context(), asset, []float64{t}, c.QueryParam("quality"), 960)
		if err != nil {
			return echo.NewHTTPError(400, err.Error())
		}
		if fs[0].Error != "" {
			return echo.NewHTTPError(404, fs[0].Error)
		}
		c.Response().Header().Set("Cache-Control", "private, max-age=60")
		return c.Blob(200, "image/jpeg", fs[0].JPEG)
	}, guard)
	registerFaceRoutes(e, dbc, guard)
}

func visualVideoLabel(title, uploader string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "Untitled video"
	}
	if uploader = strings.TrimSpace(uploader); uploader != "" {
		return title + " · " + uploader
	}
	return title
}

func visualIndexError(c echo.Context, err error) error {
	if c.Request().Header.Get("X-Rewind-Fragment") == "scene-index" {
		message := fmt.Sprint(err)
		if httpErr, ok := err.(*echo.HTTPError); ok {
			message = fmt.Sprint(httpErr.Message)
		}
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.VisualIndexStatus(message), datastar.WithSelectorID("visual-index-status"))
	}

	if strings.Contains(c.Request().Header.Get("Content-Type"), "application/json") {
		return err
	}
	message := fmt.Sprint(err)
	if httpErr, ok := err.(*echo.HTTPError); ok {
		message = fmt.Sprint(httpErr.Message)
	}
	return c.Redirect(303, "/visual?section=indexing&video_id="+url.QueryEscape(c.FormValue("video_id"))+"&err="+url.QueryEscape(message))
}

func visualReferenceError(c echo.Context, err error) error {
	if c.FormValue("redirect") != "1" && !strings.Contains(c.Request().Header.Get("Accept"), "text/html") {
		return err
	}
	message := fmt.Sprint(err)
	if httpErr, ok := err.(*echo.HTTPError); ok {
		message = fmt.Sprint(httpErr.Message)
	}
	return c.Redirect(303, "/visual?section=reference&err="+url.QueryEscape(message))
}
