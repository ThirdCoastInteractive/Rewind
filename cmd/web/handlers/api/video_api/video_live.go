package video_api

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/livedvr"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Channels already listened by the process-wide hub. jobs_ui covers checkpoint
// and download-row edits that do not notify ml_jobs. Subscribing does not open
// another LISTEN.
var (
	videoLiveContextChannels  = []string{"context_windows_changed"}
	videoLiveJobChannels      = []string{"ml_jobs", "jobs_ui", "download_jobs"}
	videoLivePlayableChannels = []string{"video_playable"}
	videoJobsRefreshInterval  = time.Second
)

// HandleVideoLive subscribes one watch page to the shared hub and patches
// signals. The page refetches the existing context and job elements only while
// they are visible, so a hidden document does not poll.
func HandleVideoLive(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		contextWake, jobsWake, playableWake, stop := subscribeVideoLive(events.Default)
		defer stop()
		if _, err = common.RequireVideo(c, dbc.Queries(ctx), videoUUID, plugin.ActionVideoRead); err != nil {
			return err
		}
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		var contextTick, jobsTick int64
		refreshContext := func() error {
			contextTick = nextLiveTick(contextTick)
			return patchLiveTick(sse, "contextLiveTick", contextTick)
		}
		refreshJobs := func() error {
			jobsTick = nextLiveTick(jobsTick)
			return patchLiveTick(sse, "videoJobsTick", jobsTick)
		}
		var lastPlayable string
		refreshPlayable := func() error {
			row, queryErr := common.RequireVideo(c, dbc.Queries(ctx), videoUUID, plugin.ActionVideoRead)
			if queryErr != nil || row == nil {
				return queryErr
			}
			playable := float64(0)
			if row.PlayableThrough != nil {
				playable = *row.PlayableThrough
			}
			duration := int32(0)
			if row.DurationSeconds != nil {
				duration = *row.DurationSeconds
			}
			dvr := row.VideoPath != nil && livedvr.IsPreview(videoUUID.String(), *row.VideoPath)
			key := fmt.Sprintf("%t:%.3f:%d:%t", row.IngestOpen, playable, duration, dvr)
			if key == lastPlayable {
				return nil
			}
			lastPlayable = key
			if err := sse.PatchElementTempl(templates.VideoPlayableState(c.Param("id"), playable, int(duration), row.IngestOpen, dvr), datastar.WithSelectorID("video-playable-state")); err != nil {
				return err
			}
			displayDuration := float64(duration)
			if row.IngestOpen || duration <= 0 {
				displayDuration = playable
			}
			return sse.PatchElementTempl(templates.VideoMetadataDuration(displayDuration, float64(duration)), datastar.WithSelectorID("video-metadata-duration"))
		}
		heartbeat := time.NewTicker(15 * time.Second)
		defer heartbeat.Stop()
		return runVideoLiveWithPlayableDebounced(ctx, contextWake, jobsWake, playableWake, heartbeat.C, videoJobsRefreshInterval, refreshContext, refreshJobs, refreshPlayable, func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return common.WriteSSEKeepalive(c)
		})
	}
}

func subscribeVideoLive(h *events.Hub) (<-chan struct{}, <-chan struct{}, <-chan struct{}, func()) {
	contextWake, stopContext := h.Subscribe(videoLiveContextChannels...)
	jobsWake, stopJobs := h.Subscribe(videoLiveJobChannels...)
	playableWake, stopPlayable := h.Subscribe(videoLivePlayableChannels...)
	return contextWake, jobsWake, playableWake, func() { stopContext(); stopJobs(); stopPlayable() }
}

func nextLiveTick(previous int64) int64 {
	next := time.Now().UnixMilli()
	if next <= previous {
		return previous + 1
	}
	return next
}

func patchLiveTick(sse *datastar.ServerSentEventGenerator, name string, tick int64) error {
	body, err := json.Marshal(map[string]int64{name: tick})
	if err != nil {
		return err
	}
	return sse.PatchSignals(body)
}

// runVideoLive sends the initial ticks, then refreshes only the side the hub woke.
func runVideoLive(ctx context.Context, contextWake, jobsWake <-chan struct{}, heartbeat <-chan time.Time, refreshContext, refreshJobs, keepalive func() error) error {
	return runVideoLiveWithPlayable(ctx, contextWake, jobsWake, nil, heartbeat, refreshContext, refreshJobs, func() error { return nil }, keepalive)
}

func runVideoLiveWithPlayable(ctx context.Context, contextWake, jobsWake, playableWake <-chan struct{}, heartbeat <-chan time.Time, refreshContext, refreshJobs, refreshPlayable, keepalive func() error) error {
	return runVideoLiveWithPlayableDebounced(ctx, contextWake, jobsWake, playableWake, heartbeat, videoJobsRefreshInterval, refreshContext, refreshJobs, refreshPlayable, keepalive)
}

func runVideoLiveWithPlayableDebounced(ctx context.Context, contextWake, jobsWake, playableWake <-chan struct{}, heartbeat <-chan time.Time, jobsDebounce time.Duration, refreshContext, refreshJobs, refreshPlayable, keepalive func() error) error {
	if err := refreshContext(); err != nil {
		return ignoreLiveDone(ctx, err)
	}
	if err := refreshJobs(); err != nil {
		return ignoreLiveDone(ctx, err)
	}
	if err := refreshPlayable(); err != nil {
		return ignoreLiveDone(ctx, err)
	}
	var jobsTimer *time.Timer
	var jobsTimerC <-chan time.Time
	defer func() {
		if jobsTimer != nil {
			jobsTimer.Stop()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-contextWake:
			if err := refreshContext(); err != nil {
				return ignoreLiveDone(ctx, err)
			}
		case <-jobsWake:
			if jobsTimerC == nil {
				if jobsDebounce <= 0 {
					if err := refreshJobs(); err != nil {
						return ignoreLiveDone(ctx, err)
					}
					continue
				}
				if jobsTimer == nil {
					jobsTimer = time.NewTimer(jobsDebounce)
				} else {
					jobsTimer.Reset(jobsDebounce)
				}
				jobsTimerC = jobsTimer.C
			}
		case <-jobsTimerC:
			jobsTimerC = nil
			if err := refreshJobs(); err != nil {
				return ignoreLiveDone(ctx, err)
			}
		case <-playableWake:
			if err := refreshPlayable(); err != nil {
				return ignoreLiveDone(ctx, err)
			}
		case <-heartbeat:
			if err := keepalive(); err != nil {
				return nil
			}
		}
	}
}

func ignoreLiveDone(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}
