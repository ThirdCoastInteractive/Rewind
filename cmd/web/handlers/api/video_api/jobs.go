// package video_api provides video-related API handlers.
package video_api

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/voicematch"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleJobs returns all download + ingest jobs for a video via SSE.
func HandleJobs(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}

		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}

		ctx := c.Request().Context()
		q := dbc.Queries(ctx)

		video, err := common.RequireVideo(c, q, videoUUID, plugin.ActionVideoRead)
		if err != nil {
			return err
		}
		snapshot, err := loadVideoJobSnapshot(ctx, q, video, videoUUID)
		if err != nil {
			if errors.Is(err, errVideoJobsUnavailable) {
				return c.String(500, "failed to fetch jobs")
			}
			return err
		}
		if g := plugin.Guards(); g != nil && !g.Allow(ctx, common.ActorFrom(c), plugin.ActionVideoWrite, videoUUID.String()) {
			snapshot.Generated.JobActions = nil
		}
		return patchVideoJobSnapshot(c, snapshot)
	}
}

var errVideoJobsUnavailable = errors.New("failed to fetch jobs")

func processingTranscriptState(ctx context.Context, q *db.Queries, id pgtype.UUID) (speech, partial bool, err error) {
	summary, err := q.GetProcessingTranscript(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	// Both the plain-text fallback and the first cue establish speech. Later
	// cues and their word timings cannot change that answer, even on legacy rows.
	if captions.TranscriptHasSpeech(summary.Text, nil) && captions.TranscriptHasSpeech(summary.FirstCueText, nil) {
		return true, !summary.AnalysisReady, nil
	}
	// A leading silence marker can precede speech. Use the canonical check on
	// one consistent transcript row for silence, empty cues and older formats.
	tr, err := q.GetVideoTranscript(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	speech = captions.TranscriptHasSpeech(tr.Text, tr.Cues)
	return speech, speech && !tr.AnalysisReady, nil
}

func loadVideoJobSnapshot(ctx context.Context, q *db.Queries, video *db.Video, videoUUID pgtype.UUID) (videoJobSnapshot, error) {
	jobs, err := q.ListDownloadJobsByVideoID(ctx, &db.ListDownloadJobsByVideoIDParams{
		VideoID:  videoUUID,
		VideoSrc: video.Src,
	})
	if err != nil {
		slog.Error("failed to fetch jobs for video", "error", err, "video_id", videoUUID)
		return videoJobSnapshot{}, errVideoJobsUnavailable
	}

	// Collect download job IDs to fetch associated ingest jobs
	var djIDs []pgtype.UUID
	for _, j := range jobs {
		djIDs = append(djIDs, j.ID)
	}

	ingestJobsByDJ := map[string][]*db.IngestJob{}
	if len(djIDs) > 0 {
		ingestJobs, err := q.ListIngestJobsByDownloadJobIDs(ctx, djIDs)
		if err != nil {
			slog.Warn("failed to fetch ingest jobs", "error", err)
		} else {
			for _, ij := range ingestJobs {
				key := ij.DownloadJobID.String()
				ingestJobsByDJ[key] = append(ingestJobsByDJ[key], ij)
			}
		}
	}

	rows, err := q.ListVideoProcessingJobs(ctx, videoUUID)
	if err != nil {
		return videoJobSnapshot{}, err
	}
	var mlJobs []*db.MlJob
	actions := make(map[string][]string, len(rows))
	for _, row := range rows {
		row.MlJob.WaitReason = row.CurrentWaitReason
		mlJobs = append(mlJobs, &row.MlJob)
		if len(row.AllowedActions) > 0 {
			actions[row.MlJob.ID.String()] = row.AllowedActions
		}
	}
	health, err := q.ListMLRuntimeHealth(ctx)
	if err != nil {
		return videoJobSnapshot{}, err
	}
	hasTranscript, partialTranscript, err := processingTranscriptState(ctx, q, videoUUID)
	if err != nil {
		return videoJobSnapshot{}, err
	}
	captionState, err := q.GetArchiveCaptionState(ctx, videoUUID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return videoJobSnapshot{}, err
	}
	contextRequested, err := q.HasRequestedVideoContext(ctx, videoUUID)
	if err != nil {
		return videoJobSnapshot{}, err
	}
	windows, err := q.GetProcessingWindowCounts(ctx, videoUUID)
	if err != nil {
		return videoJobSnapshot{}, err
	}
	clipProvider := strings.ToLower(strings.TrimSpace(runtimecfg.String(ctx, "clip_judgment.provider")))
	assets := templates.GeneratedAssets{
		JobActions:        actions,
		MediaUnavailable:  video.VideoPath == nil || strings.TrimSpace(*video.VideoPath) == "",
		HasTranscript:     hasTranscript,
		TranscriptPartial: partialTranscript,
		CaptionState:      captionState,
		ContextRequested:  contextRequested,
		ShortCount:        int(windows.Shorts),
		RefinedShortCount: int(windows.Refined),
		ClipJudgmentOn:    clipProvider != "off",
		Windows:           int(windows.Windows),
		SpeakersOn:        diarize.Enabled(ctx),
		SoundEventsOn:     audioevents.Enabled(ctx),
		Paused:            runtimecfg.Bool(ctx, "ml.paused"),
	}
	if raw, ok := video.AssetsStatus["_errors"].(map[string]any); ok {
		assets.MediaErrors = make(map[string]string, len(raw))
		for scope, value := range raw {
			if reason, ok := value.(string); ok {
				assets.MediaErrors[scope] = reason
			}
		}
	}
	if row, err := q.GetProcessingSpeakerSummary(ctx, videoUUID); err == nil && row != nil {
		assets.HasSpeakers = row.TurnCount > 0
		assets.SpeakerTurns = int(row.TurnCount)
		if strings.TrimSpace(row.SourceFingerprint) != "" && strings.TrimSpace(row.TurnHash) != "" {
			if matches, merr := q.ListValidVoiceAutoMatches(ctx, &db.ListValidVoiceAutoMatchesParams{
				VideoID:           videoUUID,
				SourceFingerprint: row.SourceFingerprint,
				TurnHash:          row.TurnHash,
			}); merr == nil {
				assets.VoiceMatchCount = len(matches)
				assets.HasVoiceMatch = len(matches) > 0
			}
		}
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("load speaker turns", "error", err, "video_id", videoUUID)
	}
	if eligible, err := voicematch.HasEligibleProfiles(ctx, q, videoUUID); err == nil {
		assets.VoiceProfilesEligible = eligible
	}
	if set, err := q.GetLatestAudioEventSet(ctx, videoUUID); err == nil && set != nil {
		assets.HasSoundEvents = set.Status == "succeeded"
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("load audio event set", "error", err, "video_id", videoUUID)
	}
	if count, err := q.CountProcessingClipJudgments(ctx, videoUUID); err == nil {
		assets.ClipJudgmentCount = int(count)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("load clip judgments", "error", err, "video_id", videoUUID)
	}
	if count, err := q.CountProcessingSpeechScores(ctx, videoUUID); err == nil {
		assets.SpeechScoreCount = int(count)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("load speech scores", "error", err, "video_id", videoUUID)
	}
	if faces, err := q.GetActiveFaceIndexSummary(ctx, videoUUID); err == nil && faces != nil {
		assets.HasFaces = true
		assets.FaceCount = int(faces.FaceCount)
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("load face index", "error", err, "video_id", videoUUID)
	}
	if zones, err := q.ListProcessingDeadzones(ctx, videoUUID); err != nil {
		slog.Warn("load skip ranges", "error", err, "video_id", videoUUID)
	} else {
		for _, zone := range zones {
			if zone == nil {
				continue
			}
			assets.SkipRanges = append(assets.SkipRanges, templates.SkipRange{
				ID:    zone.ID.String(),
				Label: deadzone.Clock(zone.StartSeconds) + "–" + deadzone.Clock(zone.EndSeconds),
			})
		}
	}
	active, err := q.GetActiveAssetJobsForVideo(ctx, videoUUID)
	if err != nil {
		return videoJobSnapshot{}, err
	}
	media := templates.VideoDetail{ID: videoUUID.String(), ActiveRegenScopes: map[string]bool{}}
	if video.VideoPath != nil {
		media.VideoPath = *video.VideoPath
	}
	media.AssetStates = common.MediaAssetStates(media.VideoPath, media.ID, video.AssetsStatus)
	for _, job := range active {
		scope := ""
		if job.AssetScope != nil {
			scope = strings.TrimSpace(*job.AssetScope)
		}
		if scope == "all" {
			scope = ""
		}
		media.ActiveRegenScopes[scope] = true
	}
	var ingestHistory []*db.IngestJob
	for _, download := range jobs {
		ingestHistory = append(ingestHistory, ingestJobsByDJ[download.ID.String()]...)
	}
	sort.SliceStable(ingestHistory, func(i, j int) bool { return ingestHistory[i].CreatedAt.Time.After(ingestHistory[j].CreatedAt.Time) })
	media.AssetQueueNote = templates.AllAssetsQueueNote(ingestHistory)
	return videoJobSnapshot{
		VideoID: videoUUID.String(), MLJobs: mlJobs, Health: health, Generated: assets,
		Downloads: jobs, Ingests: ingestJobsByDJ, Media: media,
	}, nil
}
