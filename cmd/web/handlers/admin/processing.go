package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/a-h/templ"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"golang.org/x/sync/errgroup"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

type processingSnapshot struct {
	ml           []*db.ListRecentMLJobsRow
	health       []*db.MlRuntimeHealth
	parkedCounts map[string]int64
	ingest       []*db.ListActiveIngestActivityRow
	settings     runtimecfg.Snapshot
	gpuMB        int
	hasGPU       bool
}

func (s *processingSnapshot) renderContext(ctx context.Context) context.Context {
	ctx = runtimecfg.WithSnapshot(ctx, s.settings)
	if s.hasGPU {
		ctx = templates.WithMLGPUUsedMB(ctx, s.gpuMB)
	}
	return ctx
}

func loadProcessingSnapshot(ctx context.Context, dbc *db.DatabaseConnection) (*processingSnapshot, error) {
	g, loadCtx := errgroup.WithContext(ctx)
	g.SetLimit(3)
	snap := &processingSnapshot{}
	g.Go(func() error {
		var err error
		snap.ml, err = dbc.Queries(loadCtx).ListMLJobsForPage(loadCtx)
		return err
	})
	g.Go(func() error {
		var err error
		snap.health, err = dbc.Queries(loadCtx).ListMLRuntimeHealth(loadCtx)
		return err
	})
	g.Go(func() error {
		var err error
		snap.parkedCounts, err = dbc.Queries(loadCtx).ListParkedMLJobCounts(loadCtx)
		return err
	})
	g.Go(func() error {
		var err error
		snap.ingest, err = dbc.Queries(loadCtx).ListActiveIngestActivity(loadCtx, 50)
		return err
	})
	g.Go(func() error {
		var err error
		snap.settings, err = runtimecfg.Read(loadCtx, dbc)
		return err
	})
	g.Go(func() error {
		snap.gpuMB, snap.hasGPU = dbc.Queries(loadCtx).GPUUsedMB(loadCtx)
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return snap, nil
}

// HandleProcessingPage renders the full live ML & ingest processing console.
func HandleProcessingPage(sm *auth.SessionManager) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(403, "Administrator required")
		}
		_, username, err := sm.GetSession(c.Request())
		if err != nil {
			return c.Redirect(302, "/login")
		}
		ctx := c.Request().Context()
		return templates.ProcessingConsole(templates.ProcessingConsoleView{Username: username, Loading: true}).Render(ctx, c.Response())
	}
}

func HandleProcessingCoverage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(403, "Administrator required")
		}
		ctx := c.Request().Context()
		rows, err := dbc.Queries(ctx).CountArchiveCaptionStates(ctx)
		counts := make(map[string]int64, len(rows))
		summary := "Archive caption coverage is temporarily unavailable."
		if err == nil {
			for _, row := range rows {
				counts[row.State] = row.N
			}
			summary = fmt.Sprintf("Archive captions · %d ready · %d no speech · %d in the queue · %d remaining · %d paused or stopped · %d need attention",
				counts["ready"], counts["no_speech"], counts["pending"], counts["missing"]+counts["needs_recovery"], counts["held"]+counts["stopped"], counts["needs_attention"])
		}
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.ProcessingCoverage(summary, counts))
	}
}

// HandleProcessingLive streams live ML queue, runtime health, and ingest activity updates via SSE.
func HandleProcessingLive(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(403, "Administrator required")
		}
		if _, _, err := sm.GetSession(c.Request()); err != nil {
			return echo.NewHTTPError(401)
		}
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		last := map[string]string{}
		push := func() error {
			loadCtx, cancel := context.WithTimeout(c.Request().Context(), 5*time.Second)
			defer cancel()
			snap, err := loadProcessingSnapshot(loadCtx, dbc)
			if err != nil {
				return err
			}
			mlPaused, _ := snap.settings["ml.paused"].(bool)
			sweepOn, _ := snap.settings["ml.catchup"].(bool)
			renderCtx := snap.renderContext(c.Request().Context())
			for _, fragment := range []struct {
				key       string
				component templ.Component
			}{
				{"overview", templates.ProcessingOverview(snap.ml, snap.parkedCounts, snap.ingest)},
				{"ml", templates.MLJobsList(snap.ml, snap.health, "", sweepOn, snap.parkedCounts)},
				{"ingest", templates.ProcessingIngestList(snap.ingest)},
			} {
				var buf bytes.Buffer
				if err := fragment.component.Render(renderCtx, &buf); err != nil {
					return err
				}
				html := buf.String()
				if last[fragment.key] != html {
					last[fragment.key] = html
					if err := sse.PatchElements(html); err != nil {
						return err
					}
				}
			}
			now := time.Now().UnixMilli()
			b, _ := json.Marshal(map[string]any{"jobsLastSync": now, "jobsHeartbeat": now, "mlPaused": mlPaused})
			return sse.PatchSignals(b)
		}
		wake, stop := events.Default.Subscribe("download_jobs", "ml_jobs", "jobs_ui")
		defer stop()
		if err := push(); err != nil {
			return err
		}
		heartbeat := time.NewTicker(15 * time.Second)
		defer heartbeat.Stop()
		var debounce *time.Timer
		var debounceC <-chan time.Time
		defer func() {
			if debounce != nil {
				debounce.Stop()
			}
		}()
		for {
			select {
			case <-c.Request().Context().Done():
				return nil
			case <-wake:
				if debounceC == nil {
					debounce = time.NewTimer(250 * time.Millisecond)
					debounceC = debounce.C
				}
			case <-debounceC:
				debounceC = nil
				if err := push(); err != nil {
					return nil
				}
			case <-heartbeat.C:
				b, _ := json.Marshal(map[string]any{"jobsHeartbeat": time.Now().UnixMilli()})
				if err := sse.PatchSignals(b); err != nil {
					return nil
				}
			}
		}
	}
}
