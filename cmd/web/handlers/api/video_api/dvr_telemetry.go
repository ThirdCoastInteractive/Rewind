package video_api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/labstack/echo/v4"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// A new random identifier per player attachment joins separate HTTP traces.
// Never send raw headers, URLs, or browser error text to the exporter.
var playbackIDPattern = regexp.MustCompile("^[a-f0-9]{32}$")

type playbackEvent struct {
	ID       string `json:"id"`
	Engine   string `json:"engine"`
	Event    string `json:"event"`
	Elapsed  int64  `json:"elapsed_ms"`
	Position int64  `json:"position_ms"`
	Target   int64  `json:"target_ms"`
	Duration int64  `json:"duration_ms"`
	Buffered int64  `json:"buffered_ms"`
}

func (e playbackEvent) valid() bool {
	if !playbackIDPattern.MatchString(e.ID) || (e.Engine != "mse" && e.Engine != "native") {
		return false
	}
	for _, n := range []int64{e.Elapsed, e.Position, e.Target, e.Duration, e.Buffered} {
		if n < 0 || n > (30*24*time.Hour).Milliseconds() {
			return false
		}
	}
	switch e.Event {
	case "start", "ready", "waiting", "playing", "seeking", "seeked", "network_error", "media_error":
		return true
	}
	return false
}

func HandlePlaybackEvent(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		var e playbackEvent
		body, err := io.ReadAll(http.MaxBytesReader(c.Response(), c.Request().Body, 1024))
		if err != nil || json.Unmarshal(body, &e) != nil || !e.valid() {
			return c.NoContent(http.StatusBadRequest)
		}
		ctx := c.Request().Context()
		if _, err := common.RequireVideo(c, dbc.Queries(ctx), id, plugin.ActionVideoRead); err != nil {
			return err
		}
		_, end := observability.Start(ctx, "dvr.client",
			attribute.String("video.id", id.String()), attribute.String("playback.id", e.ID),
			attribute.String("playback.engine", e.Engine), attribute.String("playback.event", e.Event),
			attribute.Int64("playback.elapsed_ms", e.Elapsed), attribute.Int64("playback.position_ms", e.Position),
			attribute.Int64("playback.duration_ms", e.Duration), attribute.Int64("playback.target_ms", e.Target),
			attribute.Int64("playback.buffered_ms", e.Buffered))
		end(nil)
		return c.NoContent(http.StatusNoContent)
	}
}

func serveDVR(c echo.Context, path string) (err error) {
	name, mime := "dvr.playlist", "application/vnd.apple.mpegurl"
	media := c.QueryParam("dvr") == "1"
	if media {
		name, mime = "dvr.range", "video/mp2t"
	} else {
		path += ".m3u8"
	}
	req, res := c.Request(), c.Response()
	ctx, end := observability.Start(req.Context(), name, attribute.String("video.id", c.Param("id")))
	span := trace.SpanFromContext(ctx)
	defer func() {
		span.SetAttributes(attribute.Int("http.response.status_code", res.Status), attribute.Int64("http.response.body.size", res.Size))
		var first, last, total int64
		if _, parseErr := fmt.Sscanf(res.Header().Get("Content-Range"), "bytes %d-%d/%d", &first, &last, &total); parseErr == nil {
			span.SetAttributes(attribute.Int64("dvr.first_byte", first), attribute.Int64("dvr.last_byte", last), attribute.Int64("dvr.file_bytes", total))
		}
		end(err)
	}()
	id := req.Header.Get("X-Rewind-Playback")
	native := id == ""
	if native {
		id = c.QueryParam("playback")
	}
	if !playbackIDPattern.MatchString(id) {
		id = ""
	}
	if id != "" {
		span.SetAttributes(attribute.String("playback.id", id))
	}
	if ms, e := strconv.ParseUint(req.Header.Get("X-Rewind-Target-Ms"), 10, 32); e == nil {
		span.SetAttributes(attribute.Int64("playback.target_ms", int64(ms)))
	}
	file, openErr := os.Open(path)
	if openErr != nil {
		return c.NoContent(http.StatusNotFound)
	}
	defer file.Close()
	res.Header().Set("Content-Type", mime)
	res.Header().Set("Cache-Control", "private, no-store")
	var content io.ReadSeeker = file
	if !media && native && id != "" {
		// Native HLS clients cannot set request headers on fragment requests.
		playlist, readErr := io.ReadAll(file)
		if readErr != nil {
			return readErr
		}
		content = bytes.NewReader(bytes.ReplaceAll(playlist, []byte("stream?dvr=1\n"), []byte("stream?dvr=1&playback="+id+"\n")))
	}
	http.ServeContent(res, req, path, time.Time{}, content)
	return nil
}
