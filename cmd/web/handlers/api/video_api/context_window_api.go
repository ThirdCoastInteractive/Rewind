package video_api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/topics"
	"thirdcoast.systems/rewind/pkg/archive"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type contextWindowInput struct {
	Start           float64         `json:"start"`
	End             float64         `json:"end"`
	Title           string          `json:"title"`
	Summary         string          `json:"summary"`
	Topics          []string        `json:"topics"`
	Entities        []string        `json:"entities"`
	SourceQuery     string          `json:"source_query"`
	Evidence        json.RawMessage `json:"evidence"`
	BoundaryQuality string          `json:"boundary_quality"`
}

// HandleContextWindowsList returns Context Windows intersecting an optional range.
func HandleContextWindowsList(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		video, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoRead)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		if c.QueryParam("render") == "1" {
			view, err := buildContextWindowView(ctx, dbc, video, videoID, c.QueryParam("start"), c.QueryParam("end"), c.QueryParam("q"))
			if err != nil {
				return err
			}
			return patchContextWindows(datastar.NewSSE(c.Response(), c.Request()), videoID.String(), view.Rows, view.TopicChips, view.Neighbors, view.SpeakerAttribution)
		}
		rows, err := dbc.Queries(ctx).ListContextWindowsForVideo(ctx, &db.ListContextWindowsForVideoParams{VideoID: videoID, StartTs: optionalFloat(c.QueryParam("start")), EndTs: optionalFloat(c.QueryParam("end"))})
		if err != nil {
			return err
		}
		if rows == nil {
			rows = []*db.ListContextWindowsForVideoRow{}
		}
		return c.JSON(200, rows)
	}
}

// HandleContextWindowCreate creates a user-authored Context Window.
func HandleContextWindowCreate(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		var in contextWindowInput
		if err := c.Bind(&in); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid context window")
		}
		video, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}
		if err := contextwindow.ValidateForVideo(in.Start, in.End, in.Title, video); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		quality := normalizeBoundaryQuality(in.BoundaryQuality)
		evidence := in.Evidence
		if len(evidence) == 0 {
			evidence = json.RawMessage(`[]`)
		}
		row, err := dbc.Queries(c.Request().Context()).CreateContextWindow(c.Request().Context(), &db.CreateContextWindowParams{
			VideoID: videoID, StartTs: in.Start, EndTs: in.End, Title: strings.TrimSpace(in.Title), Summary: strings.TrimSpace(in.Summary),
			Topics: in.Topics, Entities: in.Entities, Origin: "user", SourceQuery: strings.TrimSpace(in.SourceQuery),
			TranscriptCueEvidence: evidence, BoundaryQuality: quality, CreatedBy: userID,
		})
		if err != nil {
			return err
		}
		ts := topics.New(dbc)
		_ = ts.SeedWiki(c.Request().Context())
		_ = ts.BindWindow(c.Request().Context(), row.ID, row.Title, row.Topics, row.Entities)
		return c.JSON(http.StatusCreated, row)
	}
}

// HandleContextWindowUpdate updates a Context Window while preserving omitted metadata.
func HandleContextWindowUpdate(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(401)
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		window, err := dbc.Queries(ctx).GetContextWindow(ctx, id)
		if err != nil || window == nil {
			return echo.NewHTTPError(http.StatusNotFound, "context window not found")
		}
		if _, err := common.RequireVideo(c, dbc.Queries(ctx), window.VideoID, plugin.ActionVideoWrite); err != nil {
			return err
		}
		var in contextwindow.Patch
		if err := c.Bind(&in); err != nil {
			return echo.NewHTTPError(400, "invalid context window")
		}
		row, err := contextwindow.Edit(ctx, dbc, id, in)
		if err != nil {
			return echo.NewHTTPError(400, err.Error())
		}
		if row != nil {
			ts := topics.New(dbc)
			_ = ts.SeedWiki(c.Request().Context())
			_ = ts.BindWindow(c.Request().Context(), row.ID, row.Title, row.Topics, row.Entities)
		}
		return c.JSON(200, row)
	}
}

// HandleContextWindowDelete deletes one Context Window without touching its video.
func HandleContextWindowDelete(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		window, err := dbc.Queries(ctx).GetContextWindow(ctx, id)
		if err != nil || window == nil {
			return echo.NewHTTPError(http.StatusNotFound, "context window not found")
		}
		if _, err := common.RequireVideo(c, dbc.Queries(ctx), window.VideoID, plugin.ActionVideoWrite); err != nil {
			return err
		}
		if err := dbc.Queries(ctx).DeleteContextWindow(ctx, id); err != nil {
			return err
		}
		return c.NoContent(http.StatusNoContent)
	}
}

func optionalFloat(raw string) *float64 {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var v float64
	if _, err := fmt.Sscan(raw, &v); err != nil {
		return nil
	}
	return &v
}

// HandleGenerateContextWindows queues context generation for the current transcript.
func HandleGenerateContextWindows(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if _, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite); err != nil {
			return err
		}
		if err := contextwindow.Enqueue(c.Request().Context(), dbc, videoID); err != nil {
			if c.QueryParam("render") == "1" {
				return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.VideoProcessingNotice(err.Error()))
			}
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		if c.QueryParam("render") == "1" {
			if err := datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.VideoProcessingNotice("Context requested. Status is under Generated data; the processing queue is on Jobs → Video processing.")); err != nil {
				return err
			}
			return HandleJobs(sm, dbc)(c)
		}
		return c.JSON(http.StatusAccepted, map[string]string{"status": "queued"})
	}
}

// A per-video control must have write access to the video owning the selected job.
func mlActionJobID(c echo.Context, dbc *db.DatabaseConnection) (pgtype.UUID, error) {
	id, err := common.RequireUUIDParam(c, "id")
	if err != nil || c.QueryParam("render") != "video" {
		return id, err
	}
	ctx := c.Request().Context()
	q := dbc.Queries(ctx)
	job, err := q.GetMLJob(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return id, echo.NewHTTPError(http.StatusNotFound, "job not found")
	}
	if err != nil {
		return id, err
	}
	_, err = common.RequireVideo(c, q, job.VideoID, plugin.ActionVideoWrite)
	return id, err
}

// HandleRetryMLJob requeues one ML job for operator retry.
func HandleRetryMLJob(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		id, err := mlActionJobID(c, dbc)
		if err != nil {
			return err
		}
		n, err := dbc.Queries(c.Request().Context()).RetryMLJob(c.Request().Context(), id)
		if err != nil {
			return err
		}
		if n == 0 {
			return echo.NewHTTPError(http.StatusConflict, "job is not retryable")
		}
		events.Default.Notify("jobs_ui")
		if c.QueryParam("render") == "video" {
			return c.NoContent(http.StatusNoContent)
		}
		if c.QueryParam("render") == "ml" {
			ctx := c.Request().Context()
			jobs, err := dbc.Queries(ctx).ListMLJobsForPage(ctx)
			if err != nil {
				return err
			}
			health, err := dbc.Queries(ctx).ListMLRuntimeHealth(ctx)
			if err != nil {
				return err
			}
			return patchMLJobs(c, dbc, jobs, health, nil, "Job queued for retry.")
		}
		if c.QueryParam("render") == "jobs" {
			return datastar.NewSSE(c.Response(), c.Request()).PatchSignals([]byte(`{"jobsNotice":"Processing job queued for retry."}`))
		}
		if c.QueryParam("render") == "1" {
			return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.VideoProcessingNotice("Job queued for retry. Runtime cooldowns still apply; status refreshes within 5 seconds."))
		}
		if strings.Contains(c.Request().Header.Get("Content-Type"), "application/json") {
			return c.JSON(http.StatusAccepted, map[string]string{"status": "queued"})
		}
		return c.Redirect(http.StatusSeeOther, "/jobs")
	}
}

// HandleMLRuntimeHealth returns every runtime as up or down, plus the last error.
func HandleMLRuntimeHealth(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		rows, err := dbc.Queries(c.Request().Context()).ListMLRuntimeHealth(c.Request().Context())
		if err != nil {
			return err
		}
		return c.JSON(http.StatusOK, archive.RuntimeHealthViewFrom(rows, time.Now()))
	}
}

// HandleMLJobs lists recent ML jobs for the operator coverage surface.
func HandleMLJobs(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		ctx := c.Request().Context()
		jobs, err := dbc.Queries(ctx).ListMLJobsForPage(ctx)
		if err != nil {
			return err
		}
		health, err := dbc.Queries(ctx).ListMLRuntimeHealth(ctx)
		if err != nil {
			return err
		}
		if datastarRender(c) {
			return patchMLJobs(c, dbc, jobs, health, nil, "")
		}
		return c.JSON(http.StatusOK, jobs)
	}
}

// HandleClearMLQueue cancels queued, waiting, and in-flight ML jobs.
func HandleClearMLQueue(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		if err := runtimecfg.RequireAdmin(c.Request().Context(), dbc, userID); err != nil {
			return echo.NewHTTPError(http.StatusForbidden, err.Error())
		}
		kind := strings.TrimSpace(c.QueryParam("kind"))
		n, err := dbc.Queries(c.Request().Context()).CancelClaimableMLJobs(c.Request().Context(), &db.CancelClaimableMLJobsParams{Kind: kind, MinPriority: 0})
		if err != nil {
			return err
		}
		notice := fmt.Sprintf("Cancelled %d jobs. Agents can enqueue what they need.", n)
		events.Default.Notify("jobs_ui")
		if !datastarRender(c) {
			return c.JSON(http.StatusOK, map[string]any{"status": "cancelled", "cancelled": n, "notice": notice})
		}
		ctx := c.Request().Context()
		jobs, err := dbc.Queries(ctx).ListMLJobsForPage(ctx)
		if err != nil {
			return err
		}
		health, err := dbc.Queries(ctx).ListMLRuntimeHealth(ctx)
		if err != nil {
			return err
		}
		counts, err := dbc.Queries(ctx).CountMLJobs(ctx)
		if err != nil {
			return err
		}
		return patchMLJobs(c, dbc, jobs, health, counts, notice)
	}
}

// HandleSetMLPause persists the operator's global ML queue pause setting.
func HandleSetMLPause(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		paused, err := parseMLPauseInput(c.Request(), datastarRender(c))
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid pause setting")
		}
		ctx := c.Request().Context()
		if err := runtimecfg.Save(ctx, dbc, userID, runtimecfg.Snapshot{"ml.paused": paused}); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		if paused {
			if _, err := dbc.Queries(ctx).PauseMLJobs(ctx); err != nil {
				return err
			}
		}
		message := "Processing resumed. Jobs paused earlier remain paused until you retry them."
		if paused {
			message = "Processing paused. Running work is stopping; queued jobs will resume when processing resumes. Previously paused jobs remain paused."
		}
		events.Default.Notify("jobs_ui")
		if !datastarRender(c) {
			return c.JSON(http.StatusOK, map[string]any{"paused": paused, "notice": message})
		}
		jobs, err := dbc.Queries(ctx).ListMLJobsForPage(ctx)
		if err != nil {
			return err
		}
		health, err := dbc.Queries(ctx).ListMLRuntimeHealth(ctx)
		if err != nil {
			return err
		}
		parkedCounts, err := dbc.Queries(ctx).ListParkedMLJobCounts(ctx)
		if err != nil {
			return err
		}
		renderCtx := mlListRenderContext(c, dbc)
		sweepOn := runtimecfg.Bool(renderCtx, "ml.catchup")
		if err := datastar.NewSSE(c.Response(), c.Request(), datastar.WithContext(renderCtx)).PatchElementTempl(templates.MLJobsList(jobs, health, "", sweepOn, parkedCounts), datastar.WithSelectorID("ml-jobs-list")); err != nil {
			return err
		}
		b, _ := json.Marshal(map[string]any{"mlPaused": paused, "jobsNotice": message, "jobsBusy": false})
		return datastar.NewSSE(c.Response(), c.Request()).PatchSignals(b)
	}
}

// HandlePauseMLJob pauses one claimable ML job and re-renders the list.
func HandlePauseMLJob(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		id, err := mlActionJobID(c, dbc)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		changed, err := dbc.Queries(ctx).PauseMLJob(ctx, id)
		if err != nil {
			return err
		}
		if changed == 0 {
			return echo.NewHTTPError(http.StatusConflict, "job action is no longer available")
		}
		events.Default.Notify("jobs_ui")
		if c.QueryParam("render") == "video" {
			return c.NoContent(http.StatusNoContent)
		}
		return renderMLJobs(c, dbc)
	}
}

// HandleResumeMLJob queues one paused ML job and re-renders the list.
func HandleResumeMLJob(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		id, err := mlActionJobID(c, dbc)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		changed, err := dbc.Queries(ctx).ResumeMLJob(ctx, id)
		if err != nil {
			return err
		}
		if changed == 0 {
			return echo.NewHTTPError(http.StatusConflict, "job action is no longer available")
		}
		events.Default.Notify("jobs_ui")
		if c.QueryParam("render") == "video" {
			return c.NoContent(http.StatusNoContent)
		}
		return renderMLJobs(c, dbc)
	}
}

// HandleCancelMLJob cancels one ML job and re-renders the list.
func HandleCancelMLJob(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		id, err := mlActionJobID(c, dbc)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		changed, err := dbc.Queries(ctx).CancelMLJob(ctx, id)
		if err != nil {
			return err
		}
		if changed == 0 {
			return echo.NewHTTPError(http.StatusConflict, "job action is no longer available")
		}
		events.Default.Notify("jobs_ui")
		if c.QueryParam("render") == "video" {
			return c.NoContent(http.StatusNoContent)
		}
		return renderMLJobs(c, dbc)
	}
}

// HandleSetMLSweep toggles archive catchup and re-renders the list.
func HandleSetMLSweep(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		ctx := c.Request().Context()
		next := !runtimecfg.Bool(ctx, "ml.catchup")
		if err := runtimecfg.Save(ctx, dbc, userID, runtimecfg.Snapshot{"ml.catchup": next}); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		snap := runtimecfg.Current()
		snap["ml.catchup"] = next
		c.SetRequest(c.Request().WithContext(runtimecfg.WithSnapshot(ctx, snap)))
		events.Default.Notify("jobs_ui")
		return renderMLJobs(c, dbc)
	}
}

func renderMLJobs(c echo.Context, dbc *db.DatabaseConnection) error {
	ctx := c.Request().Context()
	jobs, err := dbc.Queries(ctx).ListMLJobsForPage(ctx)
	if err != nil {
		return err
	}
	health, err := dbc.Queries(ctx).ListMLRuntimeHealth(ctx)
	if err != nil {
		return err
	}
	if !datastarRender(c) {
		return c.JSON(http.StatusOK, map[string]any{"ok": true})
	}
	return patchMLJobs(c, dbc, jobs, health, nil, "")
}

func datastarRender(c echo.Context) bool {
	return c.QueryParam("render") == "1" || strings.Contains(c.Request().Header.Get("Accept"), "text/event-stream")
}

func patchMLJobs(c echo.Context, dbc *db.DatabaseConnection, jobs []*db.ListRecentMLJobsRow, health []*db.MlRuntimeHealth, _ []*db.CountMLJobsRow, notice string) error {
	renderCtx := mlListRenderContext(c, dbc)
	sweepOn := runtimecfg.Bool(renderCtx, "ml.catchup")
	parkedCounts, err := dbc.Queries(renderCtx).ListParkedMLJobCounts(renderCtx)
	if err != nil {
		return err
	}
	sse := datastar.NewSSE(c.Response(), c.Request(), datastar.WithContext(renderCtx))
	if err := sse.PatchElementTempl(templates.MLJobsList(jobs, health, notice, sweepOn, parkedCounts), datastar.WithSelectorID("ml-jobs-list")); err != nil {
		return err
	}
	return sse.PatchSignals([]byte(`{"clearingMl":false}`))
}

func mlListRenderContext(c echo.Context, dbc *db.DatabaseConnection) context.Context {
	ctx := c.Request().Context()
	if mb, ok := gpuMemoryUsedMB(ctx); !ok && dbc != nil {
		mb, ok = dbc.Queries(ctx).GPUUsedMB(ctx)
		if ok {
			ctx = templates.WithMLGPUUsedMB(ctx, mb)
		}
	} else if ok {
		ctx = templates.WithMLGPUUsedMB(ctx, mb)
	}
	return ctx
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

// HandleSetMLJobPriority reorders one claimable ML job.
func HandleSetMLJobPriority(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		id, err := mlActionJobID(c, dbc)
		if err != nil {
			return err
		}
		var in struct {
			Priority int32 `json:"priority"`
		}
		if err := c.Bind(&in); err != nil || in.Priority < 1 || in.Priority > 1000 {
			return echo.NewHTTPError(http.StatusBadRequest, "priority must be between 1 and 1000")
		}
		n, err := dbc.Queries(c.Request().Context()).SetMLJobPriority(c.Request().Context(), &db.SetMLJobPriorityParams{ID: id, Priority: in.Priority})
		if err != nil {
			return err
		}
		if n == 0 {
			return echo.NewHTTPError(http.StatusConflict, "job is not reorderable")
		}
		events.Default.Notify("jobs_ui")
		if c.QueryParam("render") == "video" {
			return c.NoContent(http.StatusNoContent)
		}
		return c.JSON(http.StatusOK, map[string]any{"status": "queued", "priority": in.Priority})
	}
}

func normalizeBoundaryQuality(value string) string {
	switch value {
	case "waveform", "manual":
		return value
	default:
		return "cue"
	}
}

type contextWindowView struct {
	Rows               []*db.ListContextWindowsForVideoRow
	TopicChips         map[string][]templates.TopicChip
	Neighbors          []templates.TopicNeighbor
	SpeakerAttribution components.SpeakerAttribution
	SpeakerNames       map[string][]string
}

func buildContextWindowView(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, videoID pgtype.UUID, startRaw, endRaw, query string) (contextWindowView, error) {
	rows, err := dbc.Queries(ctx).ListContextWindowsForVideo(ctx, &db.ListContextWindowsForVideoParams{VideoID: videoID, StartTs: optionalFloat(startRaw), EndTs: optionalFloat(endRaw)})
	if err != nil {
		return contextWindowView{}, err
	}
	if rows == nil {
		rows = []*db.ListContextWindowsForVideoRow{}
	}
	state, verified, status, _ := verifiedTranscriptIdentity(ctx, dbc, video, "")
	names := map[string][]string{}
	if verified {
		names = contextSpeakerNames(rows, state)
	}
	rows = filterWatchContextWindows(rows, query, names)
	topicChips, neighbors := watchTopicExtras(ctx, dbc, videoID, rows)
	attribution := components.SpeakerAttribution{Status: status, ByWindow: map[string][]components.SpeakerBadge{}}
	if verified {
		attribution.ByWindow = contextSpeakerBadges(rows, state, speakerStateColors(ctx, dbc, state))
	}
	return contextWindowView{Rows: rows, TopicChips: topicChips, Neighbors: neighbors, SpeakerAttribution: attribution, SpeakerNames: names}, nil
}

// filterWatchContextWindows matches every search word within the current video's metadata.
func filterWatchContextWindows(rows []*db.ListContextWindowsForVideoRow, query string, linkedSpeakerNames ...map[string][]string) []*db.ListContextWindowsForVideoRow {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return rows
	}
	matchesText := func(row *db.ListContextWindowsForVideoRow) bool {
		if row == nil {
			return false
		}
		textParts := []string{row.Title, row.Summary, row.Hook, strings.Join(row.Topics, " "), strings.Join(row.Entities, " ")}
		if len(linkedSpeakerNames) > 0 && row.ID.Valid {
			textParts = append(textParts, strings.Join(linkedSpeakerNames[0][row.ID.String()], " "))
		}
		text := strings.ToLower(strings.Join(textParts, " "))
		for _, term := range terms {
			if !strings.Contains(text, term) {
				return false
			}
		}
		return true
	}
	keep := make([]bool, len(rows))
	for i, row := range rows {
		if !matchesText(row) {
			continue
		}
		keep[i] = true
		if row.Kind == "short" && row.ParentID.Valid {
			for j, parent := range rows {
				if parent != nil && parent.ID.Valid && parent.ID.Bytes == row.ParentID.Bytes {
					keep[j] = true
				}
			}
			continue
		}
		if !row.ID.Valid {
			continue
		}
		for j, sh := range rows {
			if sh != nil && sh.Kind == "short" && sh.ParentID.Valid && sh.ParentID.Bytes == row.ID.Bytes {
				keep[j] = true
			}
		}
	}
	matches := make([]*db.ListContextWindowsForVideoRow, 0, len(rows))
	for i, row := range rows {
		if row != nil && keep[i] {
			matches = append(matches, row)
		}
	}
	return matches
}

func watchTopicExtras(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, rows []*db.ListContextWindowsForVideoRow) (map[string][]templates.TopicChip, []templates.TopicNeighbor) {
	chips := map[string][]templates.TopicChip{}
	if dbc == nil {
		return chips, nil
	}
	q := dbc.Queries(ctx)
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, r := range rows {
		if r != nil && r.Kind != "short" {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) > 0 {
		binds, err := q.ListWindowTopicBinds(ctx, ids)
		if err == nil {
			for _, b := range binds {
				if b == nil {
					continue
				}
				key := b.WindowID.String()
				chips[key] = append(chips[key], templates.TopicChip{Slug: b.Slug, Title: b.Title})
			}
		}
	}
	var neighbors []templates.TopicNeighbor
	ns, err := q.ListTopicNeighborsForVideo(ctx, &db.ListTopicNeighborsForVideoParams{VideoID: videoID, PageLimit: 8})
	if err == nil {
		seen := map[string]bool{}
		for _, n := range ns {
			if n == nil {
				continue
			}
			vid := n.VideoID.String()
			if seen[vid] {
				continue
			}
			seen[vid] = true
			neighbors = append(neighbors, templates.TopicNeighbor{
				VideoID: vid, Title: n.Title, VideoTitle: n.VideoTitle, Uploader: n.Uploader,
				Start: n.StartTs, TopicTitle: n.TopicTitle,
				WebPath: fmt.Sprintf("/videos/%s?t=%.3f", vid, n.StartTs),
			})
		}
	}
	return chips, neighbors
}
