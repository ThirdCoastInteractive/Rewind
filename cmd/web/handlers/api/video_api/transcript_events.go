package video_api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const transcriptProgressHeartbeat = 20 * time.Second

// HandleTranscriptProgress streams Datastar snapshots after transcript notifications.
// A finished transcript is one patch and a close. Panics are logged so they cannot reset the HTTP/2 stream.
func HandleTranscriptProgress(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) (err error) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("transcript progress stream panicked", "panic", rec, "stack", string(debug.Stack()))
				err = nil
			}
		}()
		if _, _, sessionErr := sm.GetSession(c.Request()); sessionErr != nil {
			return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
		}
		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		video, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoUUID, plugin.ActionVideoRead)
		if err != nil {
			return err
		}
		transcriptNotifies.start(dbc)
		wake, unsubscribe := transcriptNotifies.subscribe(video.ID.String())
		defer unsubscribe()
		// NewSSE flushes headers on the inner writer. Mark the echo response
		// committed so a later error cannot write a second status.
		sse := datastar.NewSSE(c.Response(), c.Request())
		c.Response().Committed = true
		ctx, cancel := context.WithCancel(c.Request().Context())
		defer cancel()
		var previous *db.GetLiveAnalysisProgressRow
		send := func() (bool, error) {
			if ctx.Err() != nil {
				return false, nil
			}
			if video.IngestOpen {
				next, err := dbc.Queries(ctx).GetLiveAnalysisProgress(ctx, video.ID)
				if err != nil {
					return false, err
				}
				if liveRevision(previous) != liveRevision(next) {
					if err := sse.PatchElements(liveRevElement(previous, next), datastar.WithSelectorID("transcript-index-rev")); err != nil {
						return false, err
					}
				}
				if next.IngestOpen {
					if previous == nil || liveProgress(previous) != liveProgress(next) {
						if err := sse.PatchElementTempl(templates.TranscriptProgress(liveProgress(next))); err != nil {
							return false, err
						}
					}
					previous = next
					return true, nil
				}
				video, err = common.RequireVideo(c, dbc.Queries(ctx), videoUUID, plugin.ActionVideoRead)
				if err != nil {
					return false, err
				}
			}
			progress := loadLiveTranscriptProgress(ctx, dbc, video)
			if ctx.Err() != nil {
				return false, nil
			}
			if patchErr := sse.PatchElementTempl(templates.TranscriptProgress(progress)); patchErr != nil {
				if ctx.Err() != nil {
					return false, nil
				}
				return false, patchErr
			}
			return progress.Active, nil
		}
		ping := func() error {
			if ctx.Err() != nil {
				return nil
			}
			// Speaker and context commits can arrive between transcript writes.
			// Also detect closure during silence or after a missed notification.
			if video.IngestOpen {
				active, err := send()
				if err != nil {
					return err
				}
				if !active {
					cancel()
					return nil
				}
			}
			return writeTranscriptProgressPing(c.Response())
		}
		if streamErr := streamTranscriptProgress(ctx, wake, send, ping); streamErr != nil && !c.Response().Committed {
			return streamErr
		}
		return nil
	}
}

func writeTranscriptProgressPing(w http.ResponseWriter) error {
	if w == nil {
		return nil
	}
	if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
		return err
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	return nil
}

// streamTranscriptProgress sends one snapshot, then stops when the transcript is idle.
// While it is active, wake delivers transcript notifications and ping keeps the stream from going idle.
// send reports whether the transcript is still active. ping may be nil.
func streamTranscriptProgress(ctx context.Context, wake <-chan struct{}, send func() (bool, error), ping func() error) error {
	if ctx.Err() != nil {
		return nil
	}
	active, err := send()
	if err != nil || !active || ctx.Err() != nil {
		return err
	}
	heartbeat := time.NewTicker(transcriptProgressHeartbeat)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-heartbeat.C:
			if ctx.Err() != nil {
				return nil
			}
			if ping == nil {
				continue
			}
			if err := ping(); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return nil
			}
		case <-wake:
			if ctx.Err() != nil {
				return nil
			}
			active, err = send()
			if err != nil || !active || ctx.Err() != nil {
				return err
			}
		}
	}
}

// newestTranscribeCheckpoint is the checkpoint of the newest transcribe job.
// ListMLJobsForVideo returns newest created_at first.
func newestTranscribeCheckpoint(jobs []*db.MlJob) []byte {
	for _, job := range jobs {
		if job != nil && job.Kind == "transcribe" {
			return job.Checkpoint
		}
	}
	return nil
}

// transcriptNotifyHub is one LISTEN on video_transcripts for every open progress stream.
type transcriptNotifyHub struct {
	mu        sync.Mutex
	next      int
	listeners map[int]transcriptSub
	once      sync.Once
}

type transcriptSub struct {
	videoID string
	wake    chan struct{}
}

var transcriptNotifies = &transcriptNotifyHub{listeners: map[int]transcriptSub{}}

func (h *transcriptNotifyHub) start(dbc *db.DatabaseConnection) {
	if dbc == nil {
		return
	}
	// The jobs page receives checkpoint changes through migration 00073's ml_jobs_ui_notify trigger.
	h.once.Do(func() {
		go db.RunListenLoop(context.Background(), dbc, []string{"video_transcripts"}, func(n *pgconn.Notification) {
			if n == nil {
				return
			}
			h.wake(n.Payload, false)
		}, func() { h.wake("", true) })
	})
}

func (h *transcriptNotifyHub) subscribe(videoID string) (<-chan struct{}, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.next++
	id := h.next
	ch := make(chan struct{}, 1)
	if h.listeners == nil {
		h.listeners = map[int]transcriptSub{}
	}
	h.listeners[id] = transcriptSub{videoID: videoID, wake: ch}
	return ch, func() {
		h.mu.Lock()
		delete(h.listeners, id)
		h.mu.Unlock()
	}
}

func (h *transcriptNotifyHub) wake(videoID string, all bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, sub := range h.listeners {
		if !all && sub.videoID != videoID {
			continue
		}
		select {
		case sub.wake <- struct{}{}:
		default:
		}
	}
}
