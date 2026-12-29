package job_api

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
)

// HandleIndex sends an initial snapshot, then refreshes when download or ML jobs change.
func HandleIndex(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	snapshots := newJobsSnapshotHub(events.Default, func(ctx context.Context) (*jobsSnapshot, error) {
		return loadJobsSnapshot(ctx, dbc)
	})
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		last := map[string]string{}
		render := func(snapshot *jobsSnapshot) error {
			mlPaused, _ := snapshot.settings["ml.paused"].(bool)
			sweepOn, _ := snapshot.settings["ml.catchup"].(bool)
			renderCtx := snapshot.renderContext(c.Request().Context())
			for _, fragment := range []struct {
				key       string
				component templ.Component
			}{
				{"downloads", templates.JobsList(snapshot.jobs)},
				{"summary", templates.JobsSummary(snapshot.jobs)},
				{"ml", templates.MLJobsList(snapshot.ml, snapshot.health, "", sweepOn, snapshot.parkedCounts)},
			} {
				var buf bytes.Buffer
				if err := fragment.component.Render(renderCtx, &buf); err != nil {
					return err
				}
				if err := patchIfChanged(last, fragment.key, buf.String(), func(html string) error {
					return sse.PatchElements(html)
				}); err != nil {
					return err
				}
			}
			now := time.Now().UnixMilli()
			b, _ := json.Marshal(map[string]any{"jobsLastSync": now, "jobsHeartbeat": now, "mlPaused": mlPaused})
			return sse.PatchSignals(b)
		}
		if c.QueryParam("live") != "1" {
			snapshot, err := snapshots.Read(c.Request().Context())
			if err != nil {
				return err
			}
			return render(snapshot)
		}
		sub, unsubscribe, err := snapshots.Subscribe(c.Request().Context())
		if err != nil {
			return err
		}
		defer unsubscribe()
		heartbeat := time.NewTicker(jobStreamHeartbeat)
		defer heartbeat.Stop()
		initial := true
		for {
			select {
			case <-c.Request().Context().Done():
				return nil
			case result := <-sub:
				if result.err != nil {
					return result.err
				}
				if err := render(result.snapshot); err != nil {
					return err
				}
				initial = false
			case <-heartbeat.C:
				if initial || c.Request().Context().Err() != nil {
					continue
				}
				b, _ := json.Marshal(map[string]any{"jobsHeartbeat": time.Now().UnixMilli()})
				if err := sse.PatchSignals(b); err != nil {
					return errJobStreamClosed
				}
			}
		}
	}
}

func gpuMemoryUsedMB(ctx context.Context) (int, bool) {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probe, "nvidia-smi", "--query-gpu=memory.used", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return 0, false
	}
	for _, field := range strings.Fields(string(out)) {
		n, convErr := strconv.Atoi(strings.Trim(field, ","))
		if convErr == nil {
			return n, true
		}
	}
	return 0, false
}

func jobActionResponse(c echo.Context, payload map[string]any, notice string) error {
	if c.QueryParam("render") != "1" {
		return c.JSON(200, payload)
	}
	b, _ := json.Marshal(map[string]any{"jobsNotice": notice, "job_ids": []string{}})
	return datastar.NewSSE(c.Response(), c.Request()).PatchSignals(b)
}
