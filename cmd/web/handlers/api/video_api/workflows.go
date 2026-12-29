package video_api

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/analysisreset"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/clipjudge"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/textcls"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/internal/voicematch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleVideoWorkflow queues one analysis workflow, or whatever this video is still missing.
func HandleVideoWorkflow(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(401)
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		video, err := common.RequireVideo(c, dbc.Queries(ctx), videoID, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}
		kind := strings.TrimSpace(c.QueryParam("kind"))
		notice, err := queueVideoWorkflow(c, dbc, video, kind)
		if err == nil {
			events.Default.Notify("jobs_ui")
		}
		if c.QueryParam("render") != "1" {
			if err != nil {
				return echo.NewHTTPError(400, notice)
			}
			return c.JSON(202, map[string]string{"status": "queued", "message": notice})
		}
		if patchErr := datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.VideoProcessingNotice(notice)); patchErr != nil {
			return patchErr
		}
		return HandleJobs(sm, dbc)(c)
	}
}

func queueVideoWorkflow(c echo.Context, dbc *db.DatabaseConnection, video *db.Video, kind string) (string, error) {
	ctx := c.Request().Context()
	q := dbc.Queries(ctx)
	mediaPath := ""
	if video.VideoPath != nil {
		mediaPath = strings.TrimSpace(*video.VideoPath)
	}
	label := workflowLabel(kind)
	if kind != "missing" && !isClearWorkflow(kind) {
		jobs, err := q.ListMLJobsForVideo(ctx, video.ID)
		if err != nil {
			return "Could not read the processing queue.", err
		}
		if busyJob := activeWorkflowJob(jobs, workflowKind(kind)); busyJob != nil {
			if busyJob.Status == "queued" && busyJob.Priority >= 200 {
				if _, perr := q.SetMLJobPriority(ctx, &db.SetMLJobPriorityParams{ID: busyJob.ID, Priority: 100}); perr == nil {
					return label + " promoted into the active queue.", nil
				}
			}
			return label + " is already queued or running.", nil
		}
	}
	var err error
	switch kind {
	case "missing":
		err = ingest.EnqueueRequestedVideo(ctx, q, video.ID, mediaPath)
		if err == nil {
			if enabled, ferr := q.FaceIndexEnabled(ctx, video.ID); ferr == nil && enabled {
				_ = vision.SelectFaceIndex(ctx, dbc, video.ID)
			}
		}
	case "captions":
		err = ingest.EnqueueCaptions(ctx, q, video.ID)
	case "events":
		err = audioevents.CheckReady(ctx)
		if err == nil {
			err = audioevents.EnqueueAgain(ctx, q, video.ID, mediaPath)
		}
	case "speakers":
		out, demandErr := diarize.EnqueueOnDemand(ctx, q, video.ID, mediaPath)
		if demandErr != nil {
			return speakerDemandNotice(out, demandErr), demandErr
		}
		notice := speakerDemandNotice(out, nil)
		if runtimecfg.Bool(ctx, "ml.paused") && (out.Status == "queued" || out.Status == "already_queued") {
			notice += " ML is paused, so this waits until it is resumed."
		}
		return notice, nil
	case "voice-match":
		err = enqueueVoiceMatchWorkflow(ctx, q, video)
	case "context":
		// Ensure enabled upstream audio prerequisites are queued so Context
		// never sits blocked waiting on a stage that was never requested.
		if mediaPath != "" {
			_ = audioevents.EnqueueIfMissing(ctx, q, video.ID, mediaPath)
			_ = diarize.EnqueueIfMissing(ctx, q, video.ID, mediaPath)
		}
		err = contextwindow.Enqueue(ctx, dbc, video.ID)
	case "boundaries":
		err = enqueueBoundariesWorkflow(ctx, q, video)
	case "clip-judgment":
		err = enqueueClipJudgmentWorkflow(ctx, q, video)
	case "speech-tone":
		err = textcls.EnqueueSpeechTone(ctx, q, video.ID, true)
	case "faces":
		res := vision.RequeueFaceIndex(ctx, dbc, video.ID)
		switch res.Status {
		case "queued":
			notice := "Faces queued."
			if runtimecfg.Bool(ctx, "ml.paused") {
				notice += " ML is paused, so this waits until it is resumed."
			}
			return notice, nil
		case "current":
			return "Face scan is already up to date for this video.", nil
		default:
			msg := strings.TrimSpace(res.Message)
			if msg == "" {
				msg = "Faces could not be queued."
			}
			return msg, errors.New(msg)
		}
	case "clear-captions":
		res, clearErr := analysisreset.Transcript(ctx, dbc, video)
		return res.Note, clearErr
	case "clear-context":
		res, clearErr := analysisreset.Context(ctx, dbc, video)
		return res.Note, clearErr
	case "clear-audio":
		res, clearErr := analysisreset.Audio(ctx, dbc, video)
		return res.Note, clearErr
	case "visual":
		return "Visual index is turned off.", nil
	case "comment-tone":
		err = enqueueVideoCommentTone(ctx, dbc, video.ID)
	default:
		return "Unknown workflow.", errors.New("unknown workflow")
	}
	if err != nil {
		if kind == "missing" {
			return "Some workflows could not be queued. Check the stages below. " + err.Error(), err
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return label + " could not be queued.", err
		}
		return err.Error(), err
	}
	message := label + " queued."
	if kind == "missing" {
		message = "Checked this video for missing analysis. See each stage for its current status."
	}
	if runtimecfg.Bool(ctx, "ml.paused") {
		message += " ML is paused, so this waits until it is resumed."
	}
	return message, nil
}

func enqueueVoiceMatchWorkflow(ctx context.Context, q *db.Queries, video *db.Video) error {
	if !diarize.Enabled(ctx) {
		return errors.New("speaker detection is turned off in model settings")
	}
	turns, err := q.GetSpeakerTurns(ctx, video.ID)
	if errors.Is(err, pgx.ErrNoRows) || turns == nil || strings.TrimSpace(turns.SourceFingerprint) == "" || strings.TrimSpace(turns.TurnHash) == "" {
		return errors.New("run speakers first: this video has no speaker turns yet")
	}
	if err != nil {
		return err
	}
	eligible, err := voicematch.HasEligibleProfiles(ctx, q, video.ID)
	if err != nil {
		return err
	}
	if !eligible {
		return errors.New("no eligible voice profiles are ready yet; enroll a speaker reference first")
	}
	return voicematch.Queue(ctx, uuid.UUID(video.ID.Bytes).String(), turns.SourceFingerprint, turns.TurnHash)
}

func enqueueBoundariesWorkflow(ctx context.Context, q *db.Queries, video *db.Video) error {
	windows, err := q.ListContextWindowsByVideo(ctx, video.ID)
	if err != nil {
		return err
	}
	if len(windows) == 0 {
		return errors.New("generate context first: this video has no context windows yet")
	}
	hash, err := q.GetTranscriptFingerprint(ctx, video.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("generate captions first: this video has no transcript")
	}
	if err != nil {
		return err
	}
	return plugin.Requeue(ctx, plugin.Job{
		VideoID:        uuid.UUID(video.ID.Bytes).String(),
		Kind:           plugin.KindRefine,
		Priority:       50,
		TranscriptHash: hash,
		PromptVersion:  contextwindow.PromptVersion,
	})
}

func enqueueClipJudgmentWorkflow(ctx context.Context, q *db.Queries, video *db.Video) error {
	provider := strings.ToLower(strings.TrimSpace(runtimecfg.String(ctx, "clip_judgment.provider")))
	if provider == "off" {
		return errors.New("clip judgment is turned off in model settings")
	}
	windows, err := q.ListContextWindowsByVideo(ctx, video.ID)
	if err != nil {
		return err
	}
	if len(windows) == 0 {
		return errors.New("generate context first: this video has no context windows yet")
	}
	hash, err := q.GetTranscriptFingerprint(ctx, video.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("generate captions first: this video has no transcript")
	}
	if err != nil {
		return err
	}
	return plugin.Requeue(ctx, plugin.Job{
		VideoID:        uuid.UUID(video.ID.Bytes).String(),
		Kind:           plugin.KindClipJudgment,
		Priority:       100,
		TranscriptHash: hash,
		PromptVersion:  clipjudge.RubricVersion,
	})
}

func speakerDemandNotice(out diarize.EnqueueOutcome, err error) string {
	if err != nil {
		if reason := strings.TrimSpace(out.Reason); reason != "" {
			return reason
		}
		return err.Error()
	}
	switch out.Status {
	case "queued", "already_queued":
		notice := "Speakers queued"
		if out.JobID != "" {
			notice += " as job " + out.JobID
		}
		if out.Priority > 0 {
			notice += " at priority " + strconv.Itoa(out.Priority)
		}
		if reason := strings.TrimSpace(out.Reason); reason != "" {
			notice += ". " + reason
		}
		return notice + "."
	case "already_present":
		return "Speaker turns already describe this file."
	default:
		if reason := strings.TrimSpace(out.Reason); reason != "" {
			return reason
		}
		return "Speakers were not queued."
	}
}

func isClearWorkflow(kind string) bool {
	switch kind {
	case "clear-captions", "clear-context", "clear-audio":
		return true
	default:
		return false
	}
}

func workflowLabel(kind string) string {
	switch kind {
	case "captions":
		return "Captions"
	case "events":
		return "Sound events"
	case "speakers":
		return "Speakers"
	case "voice-match":
		return "Voice match"
	case "context":
		return "Context"
	case "boundaries":
		return "Boundaries"
	case "clip-judgment":
		return "Clip judgment"
	case "faces":
		return "Faces"
	case "visual":
		return "Visual index"
	case "comment-tone":
		return "Comment tone"
	case "speech-tone":
		return "Speech tone"
	default:
		return "Workflow"
	}
}

func workflowKind(kind string) string {
	switch kind {
	case "captions":
		return plugin.KindTranscribe
	case "events":
		return plugin.KindAudioEvents
	case "speakers":
		return plugin.KindDiarize
	case "voice-match":
		return plugin.KindVoiceMatch
	case "context":
		return plugin.KindContext
	case "boundaries":
		return plugin.KindRefine
	case "clip-judgment":
		return plugin.KindClipJudgment
	case "faces":
		return "face_index"
	case "visual":
		return plugin.KindEmbed
	case "comment-tone":
		return plugin.KindClassify
	case "speech-tone":
		return plugin.KindSpeechTone
	default:
		return ""
	}
}

func activeWorkflowJob(jobs []*db.MlJob, kind string) *db.MlJob {
	if kind == "" {
		return nil
	}
	for _, job := range jobs {
		if job != nil && job.Kind == kind && (job.Status == "queued" || job.Status == "processing") {
			return job
		}
	}
	return nil
}

func workflowBusy(jobs []*db.MlJob, kind string) bool {
	return activeWorkflowJob(jobs, kind) != nil
}
