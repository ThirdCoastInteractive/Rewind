package video_api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/textcls"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// RegisterWordRepair mounts video and administrator repair actions on their
// respective route groups. The archive check never schedules work.
func RegisterWordRepair(adminGroup *echo.Group, apiGroup *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	if apiGroup != nil {
		apiGroup.POST("/videos/:id/word-align", HandleWordAlign(sm, dbc))
		apiGroup.POST("/videos/:id/transcript-redo", HandleTranscriptRedo(sm, dbc))
		apiGroup.POST("/videos/:id/transcript-rollback", HandleTranscriptRollback(sm, dbc))
		apiGroup.GET("/videos/:id/transcript-quality", HandleTranscriptQuality(sm, dbc))
	}
	if adminGroup != nil {
		adminGroup.POST("/transcription-backfill/align", HandleAlignMissing(sm, dbc))
	}
}

type wordRangeSignals struct {
	From         string `json:"wordFrom"`
	To           string `json:"wordTo"`
	Instructions string `json:"wordInstructions"`
}

type alignMissingSignals struct {
	VideoID string `json:"video_id"`
	All     bool   `json:"all_missing"`
	Confirm bool   `json:"align_confirm"`
}

// HandleWordAlign queues missing word times for this video.
func HandleWordAlign(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		video, ok, err := wordRepairVideo(c, sm, dbc)
		if err != nil || !ok {
			return err
		}
		ctx := c.Request().Context()
		result, err := transcription.QueueWordTimingBackfill(ctx, dbc, transcription.BackfillTarget{VideoID: video.ID})
		if err != nil {
			return finishWordRepair(c, sm, dbc, video.ID, "Could not queue word-time repair.", err, "", "")
		}
		return finishWordRepair(c, sm, dbc, video.ID, videoAlignNotice(result)+pausedSuffix(ctx, alignQueued(result)), nil, "", "")
	}
}

// HandleTranscriptRedo previews a range replacement, then queues redo_transcript_range.
// confirm=1 is the write. The first post does not queue.
func HandleTranscriptRedo(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		video, ok, err := wordRepairVideo(c, sm, dbc)
		if err != nil || !ok {
			return err
		}
		var signals wordRangeSignals
		if err = datastar.ReadSignals(c.Request(), &signals); err != nil {
			return finishWordRepair(c, sm, dbc, video.ID, "Unable to read the range.", err, "", "")
		}
		start, end, msg := redoRangePlan(signals.From, signals.To, signals.Instructions, video)
		if msg != "" {
			return finishWordRepair(c, sm, dbc, video.ID, msg, errors.New(msg), "", "")
		}
		ctx := c.Request().Context()
		r := transcription.RepairRange{Start: start, End: end, Instructions: signals.Instructions}
		plan, err := r.Prepare(ctx, dbc.Queries(ctx), video.ID)
		if err != nil {
			return finishWordRepair(c, sm, dbc, video.ID, rangeRepairError(err), err, "", "")
		}
		token := r.Confirmation(video.ID, plan.TranscriptHash)
		if strings.TrimSpace(c.QueryParam("confirm")) != "1" {
			notice := redoPreviewMessage(start, end, signals.Instructions)
			if c.QueryParam("render") != "1" {
				return c.JSON(http.StatusAccepted, map[string]string{"message": notice, "preview": token})
			}
			return finishWordRepair(c, sm, dbc, video.ID, notice, nil, templates.WordRedoConfirmPost(video.ID.String(), token), "Replace this range")
		}
		if c.QueryParam("preview") != token {
			return finishWordRepair(c, sm, dbc, video.ID, rangeRepairError(transcription.ErrTranscriptChanged), transcription.ErrTranscriptChanged, "", "")
		}
		job, err := transcription.QueueRangeRepair(ctx, dbc, plan)
		if err != nil {
			return finishWordRepair(c, sm, dbc, video.ID, rangeRepairError(err), err, "", "")
		}
		notice := "Range replacement queued. Saved cue text outside this range stays. Job " + job.ID.String() + "." + pausedSuffix(ctx, true)
		return finishWordRepair(c, sm, dbc, video.ID, notice, nil, "", "")
	}
}

// HandleTranscriptRollback previews the newest snapshot, then restores it.
// The first post does not write. confirm=1 is the restore.
func HandleTranscriptRollback(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		video, ok, err := wordRepairVideo(c, sm, dbc)
		if err != nil || !ok {
			return err
		}
		ctx := c.Request().Context()
		if strings.TrimSpace(c.QueryParam("confirm")) != "1" {
			plan, err := transcription.PreviewTranscriptRestore(ctx, dbc, video.ID, pgtype.UUID{}, "")
			if err != nil {
				return finishWordRepair(c, sm, dbc, video.ID, rollbackError(err), err, "", "")
			}
			notice := "Restore transcript snapshot " + plan.JobID.String() + "? This replaces the current captions. Cuts, titles, thumbnails, approvals, and calendar pins stay."
			if c.QueryParam("render") != "1" {
				return c.JSON(http.StatusAccepted, map[string]string{"message": notice, "job_id": plan.JobID.String(), "state_hash": plan.ExpectedHash})
			}
			post := templates.WordRollbackConfirmPost(video.ID.String(), plan.JobID.String(), plan.ExpectedHash)
			return finishWordRepair(c, sm, dbc, video.ID, notice, nil, post, "Restore snapshot")
		}
		plan := transcription.TranscriptRestore{ExpectedHash: c.QueryParam("state_hash")}
		if err := plan.JobID.Scan(c.QueryParam("job_id")); err != nil {
			return finishWordRepair(c, sm, dbc, video.ID, rollbackError(transcription.ErrTranscriptChanged), err, "", "")
		}
		restored, err := plan.Confirm(ctx, dbc, video.ID)
		if err != nil {
			return finishWordRepair(c, sm, dbc, video.ID, rollbackError(err), err, "", "")
		}
		return finishWordRepair(c, sm, dbc, video.ID, "Restored transcript snapshot "+restored+".", nil, "", "")
	}
}

func rollbackError(err error) string {
	switch {
	case errors.Is(err, transcription.ErrSnapshotMissing):
		return "No matching transcript snapshot and language track are available."
	case errors.Is(err, transcription.ErrTranscriptChanged):
		return "This confirmation is out of date. Preview the snapshot again."
	default:
		slog.Error("transcript rollback", "error", err)
		return "Could not load or restore the transcript snapshot."
	}
}

// HandleTranscriptQuality patches the caption-quality signal. It does not open a stream.
func HandleTranscriptQuality(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if _, err = common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoRead); err != nil {
			return err
		}
		line, err := transcriptQualityLineForVideo(c.Request().Context(), dbc, videoID)
		if err != nil {
			slog.Error("transcript quality", "error", err, "video_id", videoID.String())
			return echo.NewHTTPError(http.StatusInternalServerError, "Could not check the transcript.")
		}
		if c.QueryParam("render") != "1" {
			return c.JSON(http.StatusOK, map[string]string{"line": line})
		}
		raw, err := json.Marshal(map[string]string{"videoTranscriptQuality": line})
		if err != nil {
			return err
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchSignals(raw)
	}
}

// HandleAlignMissing previews and queues missing word times.
func HandleAlignMissing(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(http.StatusForbidden, "Administrator required")
		}
		var signals alignMissingSignals
		if err := datastar.ReadSignals(c.Request(), &signals); err != nil {
			return c.String(http.StatusBadRequest, "Invalid request")
		}
		target, err := transcription.ParseBackfillTarget(signals.VideoID, signals.All)
		if err != nil {
			return c.String(http.StatusBadRequest, err.Error())
		}
		ctx := c.Request().Context()
		dry := !signals.Confirm
		var result transcription.BackfillResult
		if dry {
			result, err = transcription.PreviewWordTimingBackfill(ctx, dbc, target)
		} else {
			result, err = transcription.QueueWordTimingBackfill(ctx, dbc, target)
		}
		if err != nil {
			slog.Error("align missing", "error", err, "dry_run", dry)
			if dry {
				return c.String(http.StatusInternalServerError, "Could not check word times.")
			}
			return c.String(http.StatusInternalServerError, "Could not queue word-time alignment.")
		}
		message, offer := alignPreview(result, !dry)
		if !dry {
			message += pausedSuffix(ctx, alignQueued(result))
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.PatchElementTempl(templates.AdminWordAlignPreview(message, offer, strings.TrimSpace(signals.VideoID), target.All, result.Videos))
	}
}

func wordRepairVideo(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection) (*db.Video, bool, error) {
	if _, _, err := common.RequireSessionUser(c, sm); err != nil {
		return nil, false, echo.NewHTTPError(http.StatusUnauthorized)
	}
	videoID, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return nil, false, err
	}
	if dbc == nil || dbc.Pool == nil {
		return nil, false, echo.NewHTTPError(http.StatusInternalServerError, "database unavailable")
	}
	video, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite)
	if err != nil {
		return nil, false, err
	}
	return video, true, nil
}

func finishWordRepair(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection, videoID pgtype.UUID, message string, cause error, confirmPost, confirmLabel string) error {
	if cause != nil {
		confirmPost, confirmLabel = "", ""
	}
	if c.QueryParam("render") != "1" {
		if cause != nil {
			return echo.NewHTTPError(http.StatusBadRequest, message)
		}
		return c.JSON(http.StatusAccepted, map[string]string{"message": message})
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if err := sse.PatchElementTempl(templates.WordRepairPreview(message, confirmPost, confirmLabel)); err != nil {
		return err
	}
	if line, err := transcriptQualityLineForVideo(c.Request().Context(), dbc, videoID); err == nil {
		if raw, marshalErr := json.Marshal(map[string]string{"videoTranscriptQuality": line}); marshalErr == nil {
			_ = sse.PatchSignals(raw)
		}
	}
	return HandleJobs(sm, dbc)(c)
}

func alignPreview(result transcription.BackfillResult, executed bool) (string, bool) {
	need, queued, failed := 0, 0, 0
	for _, item := range result.Videos {
		switch item.Status {
		case "needs_word_timings":
			need++
		case "queued":
			queued++
		case "error":
			failed++
		}
	}
	if !executed {
		if need == 0 {
			return "No eligible videos need timing repairs.", false
		}
		if need == 1 {
			return "One video needs word timings. No repairs queued yet.", true
		}
		return fmt.Sprintf("%d videos need word timings. No repairs queued yet.", need), true
	}
	message := fmt.Sprintf("Queued word-time alignment for %d videos.", queued)
	if queued == 1 {
		message = "Queued word-time alignment for 1 video."
	}
	if failed > 0 {
		message += fmt.Sprintf(" %d could not be queued.", failed)
	}
	return message, false
}

func alignQueued(result transcription.BackfillResult) bool {
	for _, item := range result.Videos {
		if item.Status == "queued" {
			return true
		}
	}
	return false
}

func videoAlignNotice(result transcription.BackfillResult) string {
	if len(result.Videos) == 0 {
		return "No spoken cues need word times."
	}
	var parts []string
	queued := false
	for _, item := range result.Videos {
		switch item.Status {
		case "queued":
			queued = true
		case "current":
			parts = append(parts, "Word times are already stored for this transcript.")
		case "needs_word_timings":
			parts = append(parts, "No alignment was queued. Generate captions first if this video has no saved cue text.")
		case "invalid_transcript":
			parts = append(parts, "The saved captions could not be read. No alignment was queued.")
		case "no_transcript":
			parts = append(parts, "Generate captions before aligning word timings.")
		case "automation_hold":
			parts = append(parts, "Timing repairs are on hold for this video.")
		case "waiting_for_playable_media":
			parts = append(parts, "This video is not playable yet, so alignment was not queued.")
		case "ingest_in_progress":
			parts = append(parts, "Ingest is still open, so alignment was not queued.")
		case "error":
			msg := "Alignment was not queued."
			if strings.TrimSpace(item.Error) != "" {
				msg += " " + strings.TrimSpace(item.Error)
			}
			parts = append(parts, msg)
		default:
			if strings.TrimSpace(item.Status) != "" {
				parts = append(parts, item.Status)
			}
		}
	}
	if queued {
		parts = append([]string{"Word-time alignment queued. Saved cue text stays. This does not start a transcription."}, parts...)
	}
	if len(parts) == 0 {
		return "No spoken cues need word times."
	}
	return strings.Join(parts, " ")
}

func redoRangePlan(startRaw, endRaw, instructions string, video *db.Video) (float64, float64, string) {
	if video == nil || !video.ID.Valid || video.Media == "metadata" {
		return 0, 0, "video not found"
	}
	if strings.TrimSpace(startRaw) == "" || strings.TrimSpace(endRaw) == "" {
		return 0, 0, "Enter a start and end, in seconds or HH:MM:SS."
	}
	start, err := transcription.ParseRepairTime(startRaw)
	if err != nil {
		return 0, 0, "Enter a start and end, in seconds or HH:MM:SS."
	}
	end, err := transcription.ParseRepairTime(endRaw)
	if err != nil {
		return 0, 0, "Enter a start and end, in seconds or HH:MM:SS."
	}
	r := transcription.RepairRange{Start: start, End: end, Instructions: instructions}
	if err := r.Validate(); err != nil {
		return 0, 0, err.Error()
	}
	if video.DurationSeconds == nil || end > float64(*video.DurationSeconds) {
		return 0, 0, "end is outside the video duration"
	}
	return start, end, ""
}

func redoPreviewMessage(start, end float64, instructions string) string {
	msg := fmt.Sprintf("Replace %s–%s. Saved cue text outside this range stays. The previous cues are stored before a replacement is accepted. This does not delete the transcript.", deadzone.Clock(start), deadzone.Clock(end))
	if strings.TrimSpace(instructions) != "" {
		msg += " Guidance is stored with the job."
	}
	return msg
}

func rangeRepairError(err error) string {
	switch {
	case errors.Is(err, transcription.ErrTranscriptChanged):
		return "The range, guidance, or transcript changed. Preview this range again."
	case errors.Is(err, transcription.ErrVideoMissing), errors.Is(err, transcription.ErrNoTranscript), errors.Is(err, transcription.ErrRangeBusy), errors.Is(err, transcription.ErrRangeDuration):
		return err.Error()
	default:
		slog.Error("transcript range repair", "error", err)
		return "Could not check or queue this range."
	}
}

func pausedSuffix(ctx context.Context, queued bool) string {
	if queued && runtimecfg.Bool(ctx, "ml.paused") {
		return " ML is paused, so this waits until it is resumed."
	}
	return ""
}

func transcriptQualityLineForVideo(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) (string, error) {
	if dbc == nil || dbc.Pool == nil || !videoID.Valid {
		return "", fmt.Errorf("database unavailable")
	}
	rows, err := dbc.Queries(ctx).TranscriptQualityQueryTranscriptQuality(ctx, videoID)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 || rows[0] == nil {
		return "", nil
	}
	row := rows[0]
	quality := transcription.MeasureQuality(row.Cues, row.Coverage, float64(row.DurationSeconds), row.Source)
	return formatTranscriptQuality(quality, invalidTranscriptWords(row.Cues)), nil
}

func formatTranscriptQuality(quality transcription.Quality, invalid int) string {
	var parts []string
	switch quality.Flag {
	case "caption_slivers":
		parts = append(parts, "Caption slivers: more than half of the cues are under 50ms.")
	case "low_coverage":
		parts = append(parts, "Low coverage: the transcript covers under 90% of the video.")
	case "missing_word_timings":
		parts = append(parts, "Spoken cues are missing word times.")
	case "", "ok":
	default:
		parts = append(parts, "Caption check: "+quality.Flag+".")
	}
	switch {
	case invalid == 1:
		parts = append(parts, "1 stored word time fails the cue check.")
	case invalid > 1:
		parts = append(parts, fmt.Sprintf("%d stored word times fail the cue check.", invalid))
	}
	return strings.Join(parts, " ")
}

func invalidTranscriptWords(raw []byte) int {
	cues, err := censor.LoadRich(raw)
	if err != nil || len(cues) == 0 {
		return 0
	}
	n := 0
	for _, cue := range cues {
		for _, word := range cue.Words {
			if !censor.WordValid(word, cue.Start, cue.End) {
				n++
			}
		}
	}
	return n
}

func enqueueVideoCommentTone(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) error {
	if dbc == nil || dbc.Pool == nil {
		return fmt.Errorf("database unavailable")
	}
	hash, _ := dbc.Queries(ctx).OsintRunEnqueueOSINTJob(ctx, videoID)
	return plugin.Enqueue(ctx, plugin.Job{
		VideoID:        uuid.UUID(videoID.Bytes).String(),
		Kind:           plugin.KindClassify,
		Priority:       textcls.Priority,
		TranscriptHash: hash,
		PromptVersion:  textcls.PromptVersion,
	})
}

func enqueueVideoSpeechTone(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) error {
	if dbc == nil || dbc.Pool == nil {
		return fmt.Errorf("database unavailable")
	}
	return plugin.Enqueue(ctx, plugin.Job{
		VideoID:       uuid.UUID(videoID.Bytes).String(),
		Kind:          plugin.KindSpeechTone,
		Priority:      textcls.Priority,
		PromptVersion: textcls.PromptVersion,
	})
}

func speechToneBlock(ctx context.Context, q *db.Queries, videoID pgtype.UUID) string {
	if q == nil {
		return "Could not read the transcript."
	}
	hash, err := q.GetTranscriptFingerprint(ctx, videoID)
	if err != nil {
		return "Could not read the transcript."
	}
	if strings.TrimSpace(hash) == "" {
		return "Generate captions before scoring speech tone."
	}
	return ""
}
