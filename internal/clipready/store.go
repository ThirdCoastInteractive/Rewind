package clipready

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/internal/webhooks"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// ClipSummary is shared by polls and video lists. ReadyToClip is the
// stricter agent filter. Existing event and creator gates stay unchanged.
type ClipSummary struct {
	TranscriptStatus    string  `json:"transcript_status"`
	WordTimingsComplete bool    `json:"word_timings_complete"`
	ContextWindowsReady bool    `json:"context_windows_ready"`
	ContextCoveragePct  float64 `json:"context_coverage_pct"`
	FaceDataAvailable   bool    `json:"face_data_available"`
	ReadyToClip         bool    `json:"ready_to_clip"`
}

// Readiness is the poll body for one video.
type Readiness struct {
	ClipSummary
	VideoID               string   `json:"video_id"`
	ReadyForClipping      bool     `json:"ready_for_clipping"`
	Cause                 string   `json:"cause,omitempty"`
	Analyses              Analyses `json:"analyses"`
	AvailableAnalyses     []string `json:"available_analyses"`
	CoveredS              float64  `json:"covered_s"`
	DurationS             float64  `json:"duration_s"`
	TranscriptCoveragePct float64  `json:"transcript_coverage_pct"`
}

// FinishedJob is one ML job that just left the processing state.
type FinishedJob struct {
	ID      pgtype.UUID
	VideoID pgtype.UUID
	Kind    string
	Status  string
	Error   string
	Attempt int32
}

// OnArchived queues the creator's transcript and speaker jobs for a file that
// just landed and records video.created once per video. Context is not queued
// here; it waits until speaker turns and sound events are stored. A file that
// lands on an existing metadata row still emits that event. A second archive
// does not emit it again. Errors are logged. A notification failure does not
// fail the ingest.
func OnArchived(ctx context.Context, q *db.Queries, videoID pgtype.UUID, mediaPath string, needTranscript, first bool) {
	if q == nil || !videoID.Valid {
		return
	}
	if _, err := q.MarkEpisodeReadyEligible(ctx, videoID); err != nil {
		slog.Warn("mark episode-ready eligibility", "video_id", videoID, "error", err)
	}
	policy, err := policyForVideo(ctx, q, videoID)
	if err != nil {
		slog.Warn("clip policy", "video_id", videoID, "error", err)
		policy = DefaultPolicy()
	}
	if !runtimecfg.Bool(ctx, "ml.paused") {
		if policy.Auto {
			if needTranscript && policy.Wants(KindTranscribe) {
				if err := plugin.Enqueue(ctx, plugin.Job{
					VideoID:       uuidText(videoID),
					Kind:          plugin.KindTranscribe,
					Priority:      policy.Priority,
					PromptVersion: transcription.CPUPromptVersion,
				}); err != nil {
					slog.Warn("enqueue transcribe", "video_id", videoID, "error", err)
				}
			}
			// Sound-event analysis is optional. The ML scheduler queues it only
			// when the sidecar is ready and an active consumer needs evidence.
			if policy.Wants(KindDiarize) {
				if err := diarize.EnqueueIfMissing(ctx, q, videoID, mediaPath); err != nil {
					slog.Warn("enqueue diarize", "video_id", videoID, "error", err)
				}
			}
			if err := q.PromoteArchivedVideoJobs(ctx, &db.PromoteArchivedVideoJobsParams{
				VideoID:  videoID,
				Priority: policy.Priority,
			}); err != nil {
				slog.Warn("promote archived video jobs", "video_id", videoID, "error", err)
			}
		}
	}
	if err := recordVideoCreatedOnce(ctx, q, videoID, policy, first); err != nil {
		slog.Warn("record video.created", "video_id", videoID, "error", err)
	}
	if err := MaybeReady(ctx, q, videoID); err != nil {
		slog.Warn("ready for clipping", "video_id", videoID, "error", err)
	}
	if err := MaybeEpisodeReady(ctx, q, videoID); err != nil {
		slog.Warn("episode.ready", "video_id", videoID, "error", err)
	}
}

// ObserveFinished records job.completed or job.failed and, on success of a
// clipping analysis, checks video.ready_for_clipping.
func ObserveFinished(ctx context.Context, q *db.Queries, job FinishedJob) error {
	if q == nil || !job.ID.Valid {
		return nil
	}
	switch job.Status {
	case "succeeded":
		data := map[string]any{
			"job_id":   uuidText(job.ID),
			"kind":     job.Kind,
			"video_id": uuidText(job.VideoID),
		}
		if lang := transcriptLanguage(ctx, q, job.VideoID, job.Kind); lang != "" {
			data["language"] = lang
		}
		if err := insertEvent(ctx, q, EventJobCompleted, job.VideoID, data); err != nil {
			return err
		}
		if job.Kind == plugin.KindAlignWords {
			return MaybeEpisodeReady(ctx, q, job.VideoID)
		}
		if job.Kind == KindTranscribe || job.Kind == KindAudioEvents || job.Kind == KindDiarize || job.Kind == KindContext {
			if err := MaybeReady(ctx, q, job.VideoID); err != nil {
				return err
			}
			if job.Kind == KindTranscribe {
				return MaybeEpisodeReady(ctx, q, job.VideoID)
			}
			return nil
		}
	case "failed":
		return insertEvent(ctx, q, EventJobFailed, job.VideoID, map[string]any{
			"job_id":   uuidText(job.ID),
			"kind":     job.Kind,
			"video_id": uuidText(job.VideoID),
			"error":    job.Error,
			"attempt":  job.Attempt,
		})
	}
	return nil
}

// ObserveStoredJob loads a job that was just finished and records its event.
func ObserveStoredJob(ctx context.Context, q *db.Queries, jobID pgtype.UUID) error {
	if q == nil || !jobID.Valid {
		return nil
	}
	job, err := q.GetMLJob(ctx, jobID)
	if err != nil {
		return err
	}
	if job == nil {
		return nil
	}
	return ObserveFinished(ctx, q, FinishedJob{
		ID:      job.ID,
		VideoID: job.VideoID,
		Kind:    job.Kind,
		Status:  job.Status,
		Error:   job.LastError,
		Attempt: job.Attempts,
	})
}

// RecordDownloadFailed records video.download_failed for a media ingest that
// did not publish. Asset regeneration failures are not download failures.
func RecordDownloadFailed(ctx context.Context, q *db.Queries, videoID, downloadJobID pgtype.UUID, sourceURL, message string) error {
	if q == nil {
		return nil
	}
	data := map[string]any{
		"download_job_id": uuidText(downloadJobID),
		"error":           message,
		"source_url":      sourceURL,
	}
	if videoID.Valid {
		data["video_id"] = uuidText(videoID)
	}
	return insertEvent(ctx, q, EventDownloadFailed, videoID, data)
}

// MaybeReady emits video.ready_for_clipping once the required analyses are in.
func MaybeReady(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	if q == nil || !videoID.Valid {
		return nil
	}
	ready, err := Assess(ctx, q, videoID)
	if err != nil || !ready.ReadyForClipping {
		return err
	}
	body, err := json.Marshal(map[string]any{
		"video_id":           ready.VideoID,
		"available_analyses": ready.AvailableAnalyses,
	})
	if err != nil {
		return err
	}
	return webhooks.PublishReady(ctx, q, videoID, body)
}

// Assess reads the creator policy and the stored analyses for one video.
func Assess(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (Readiness, error) {
	id := uuidText(videoID)
	if q == nil || !videoID.Valid {
		return Readiness{}, fmt.Errorf("video_id is required")
	}
	policy, err := policyForVideo(ctx, q, videoID)
	if err != nil {
		return Readiness{}, err
	}
	dur := secondsOrZero(policy.DurationS)
	st, covered, cuesJSON, coverageJSON, err := loadStatus(ctx, q, videoID, dur, minTranscriptCoverage(ctx))
	if err != nil {
		return Readiness{}, err
	}
	gates := GatesFor(policy, audioevents.Enabled(ctx), diarize.Enabled(ctx))
	ok, analyses := Report(id, gates, st)
	var cov contextwindow.Coverage
	if len(cuesJSON) != 0 {
		cov, err = contextwindow.MeasureVideo(ctx, q, videoID, cuesJSON, coverageJSON)
		if err != nil {
			return Readiness{}, err
		}
	}
	ok, cause := applyContextCoverage(ok, cov)
	words := completeWordTimings(cuesJSON)
	return Readiness{
		ClipSummary: ClipSummary{
			TranscriptStatus:    st.Transcript,
			WordTimingsComplete: words,
			ContextWindowsReady: cov.Ready,
			ContextCoveragePct:  cov.Ratio * 100,
			FaceDataAvailable:   policy.FaceDataAvailable,
			ReadyToClip:         ok && words && policy.FaceDataAvailable && policy.Playable,
		},
		VideoID:               id,
		ReadyForClipping:      ok,
		Cause:                 cause,
		Analyses:              analyses,
		AvailableAnalyses:     Available(st),
		CoveredS:              covered,
		DurationS:             dur,
		TranscriptCoveragePct: coveragePercent(covered, dur),
	}, nil
}

// applyContextCoverage blocks clipping until context windows cover the transcript.
// cause is set only when that coverage is why the video is not ready.
func applyContextCoverage(otherwiseReady bool, cov contextwindow.Coverage) (bool, string) {
	if !otherwiseReady || cov.Ready {
		return otherwiseReady, ""
	}
	cause := cov.Cause
	if cause == "" {
		cause = contextwindow.CauseMissing
	}
	return false, cause
}

func policyForVideo(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (Policy, error) {
	row, err := q.GetVideoAnalysisSubject(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Policy{}, fmt.Errorf("video not found")
		}
		return Policy{}, err
	}
	if row == nil {
		return Policy{}, fmt.Errorf("video not found")
	}
	analyses, err := NormalizeAnalyses(row.Analyses)
	if err != nil {
		analyses = KnownAnalyses()
	}
	priority := row.AnalyzePriority
	if ValidatePriority(priority) != nil {
		priority = DefaultPolicy().Priority
	}
	return Policy{
		Auto:              row.AutoAnalyze,
		Priority:          priority,
		Analyses:          analyses,
		CreatorID:         uuidText(row.PolicyCreatorID),
		ChannelID:         uuidText(row.ChannelRowID),
		Title:             row.Title,
		SourceURL:         row.Src,
		DurationS:         row.DurationSeconds,
		Playable:          row.Playable,
		FaceDataAvailable: row.FaceDataAvailable,
		Published:         dateText(row.UploadDate),
	}, nil
}

func loadStatus(ctx context.Context, q *db.Queries, videoID pgtype.UUID, duration, minCoverage float64) (Status, float64, []byte, []byte, error) {
	jobs, err := q.ListMLJobsForVideo(ctx, videoID)
	if err != nil {
		return Status{}, 0, nil, nil, err
	}
	transcriptActive, transcriptTerminal := jobState(jobs, KindTranscribe)
	audioActive, audioTerminal := jobState(jobs, KindAudioEvents)
	diarizeActive, diarizeTerminal := jobState(jobs, KindDiarize)

	transcriptDone := false
	var coverageJSON, cuesJSON []byte
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Status{}, 0, nil, nil, err
	}
	if err == nil && tr != nil && captions.TranscriptHasSpeech(tr.Text, tr.Cues) {
		transcriptDone = true
		coverageJSON, cuesJSON = tr.Coverage, tr.Cues
	}

	audioDone := false
	set, err := q.GetLatestAudioEventSet(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Status{}, 0, nil, nil, err
	}
	if err == nil && set != nil && set.Status == "succeeded" {
		audioDone = true
	} else if set != nil && set.Status == "failed" && audioTerminal == "" {
		audioTerminal = "failed"
	}

	diarizeDone := false
	turns, err := q.GetSpeakerTurns(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Status{}, 0, nil, nil, err
	}
	if err == nil && turns != nil && speakerTurnsReady(turns.Turns) {
		diarizeDone = true
	}

	transcriptStatus := AnalysisStatus(transcriptDone, transcriptActive, transcriptTerminal)
	covered := 0.0
	if transcriptDone {
		rep := TranscriptCoverageWithThreshold(duration, coverageJSON, cuesJSON, nil, minCoverage)
		covered = rep.CoveredS
		transcriptStatus = transcriptReadinessStatus(transcriptStatus, true, rep.Complete)
	}
	return Status{
		Transcript: transcriptStatus,
		Audio:      AnalysisStatus(audioDone, audioActive, audioTerminal),
		Diarize:    AnalysisStatus(diarizeDone, diarizeActive, diarizeTerminal),
	}, covered, cuesJSON, coverageJSON, nil
}

func minTranscriptCoverage(ctx context.Context) float64 {
	value, err := strconv.ParseFloat(runtimecfg.String(ctx, "clipready.min_transcript_coverage"), 64)
	if err != nil {
		return defaultMinTranscriptCoverage
	}
	return clampCoverageThreshold(value)
}

func coveragePercent(covered, duration float64) float64 {
	if duration <= 0 {
		return 0
	}
	pct := covered / duration * 100
	if pct > 100 {
		return 100
	}
	return pct
}

func jobState(jobs []*db.MlJob, kind string) (active, terminal string) {
	for _, job := range jobs {
		if job == nil || job.Kind != kind {
			continue
		}
		if Blocking(job.Status) {
			return job.Status, ""
		}
		return "", job.Status
	}
	return "", ""
}

func speakerTurnsReady(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	var turns []diarize.Turn
	if json.Unmarshal(raw, &turns) != nil || len(turns) == 0 {
		return false
	}
	return diarize.ValidateTurns(turns) == nil
}

func recordVideoCreatedOnce(ctx context.Context, q *db.Queries, videoID pgtype.UUID, policy Policy, first bool) error {
	exists, err := videoCreatedExists(ctx, q, videoID)
	if err != nil {
		return err
	}
	if !recordVideoCreatedDecision(first, exists) {
		return nil
	}
	return recordVideoCreated(ctx, q, videoID, policy)
}

// recordVideoCreatedDecision reports whether this archive should insert
// video.created. first is true only when ingest created the metadata row;
// a file that lands on an existing row still inserts. already means a
// video.created row is already stored for this video.
func recordVideoCreatedDecision(first, already bool) bool {
	if already {
		return false
	}
	return true
}

// videoCreatedExists is one lookup for this video. It does not page domain_events.
func videoCreatedExists(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (bool, error) {
	if q == nil || !videoID.Valid {
		return false, nil
	}
	if !q.HasDB() {
		return false, fmt.Errorf("video.created lookup: database is required")
	}
	found, err := q.VideoCreatedExists(ctx, videoID)
	if err != nil {
		return false, fmt.Errorf("video.created lookup: %w", err)
	}
	return len(found) > 0 && found[0], nil
}

func videoCreatedIn(rows []*db.DomainEvent, videoID pgtype.UUID) bool {
	if !videoID.Valid {
		return false
	}
	for _, row := range rows {
		if row == nil || row.Type != EventVideoCreated || !row.VideoID.Valid {
			continue
		}
		if row.VideoID.Bytes == videoID.Bytes {
			return true
		}
	}
	return false
}

func recordVideoCreated(ctx context.Context, q *db.Queries, videoID pgtype.UUID, policy Policy) error {
	// Re-read after the channel attach so creator and channel ids are current.
	if fresh, err := policyForVideo(ctx, q, videoID); err == nil {
		policy = fresh
	}
	data := map[string]any{
		"video_id":   uuidText(videoID),
		"title":      policy.Title,
		"source_url": policy.SourceURL,
	}
	if policy.CreatorID != "" {
		data["creator_id"] = policy.CreatorID
	}
	if policy.ChannelID != "" {
		data["channel_id"] = policy.ChannelID
	}
	if policy.DurationS != nil {
		data["duration_s"] = *policy.DurationS
	}
	if policy.Published != "" {
		data["published_at"] = policy.Published
	}
	return insertEvent(ctx, q, EventVideoCreated, videoID, data)
}

func insertEvent(ctx context.Context, q *db.Queries, eventType string, videoID pgtype.UUID, data map[string]any) error {
	return webhooks.Publish(ctx, q, eventType, videoID, data)
}

func transcriptLanguage(ctx context.Context, q *db.Queries, videoID pgtype.UUID, kind string) string {
	if kind != KindTranscribe || !videoID.Valid {
		return ""
	}
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if err != nil || tr == nil {
		return ""
	}
	tag := language.Tag(tr.Lang)
	if tag.IsRoot() || tag == language.Und {
		return ""
	}
	text := tag.String()
	if text == "und" {
		return ""
	}
	return text
}

func uuidText(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}

func dateText(d pgtype.Date) string {
	if !d.Valid {
		return ""
	}
	return d.Time.UTC().Format(time.DateOnly)
}

// NewVideoPage is one list_new_videos page.
// Total counts archived files after since for the creator and show filters.
// NextCursor is empty when this page is the last.
type NewVideoPage struct {
	Videos     []NewVideo
	NextCursor string
	Total      int
}

// ListNewVideosPaged lists archived files after since.
// cursor is the opaque keyset from NextCursor and aliases afterID.
// afterID is that same keyset when since is the last row's created_at.
// limit defaults to 50 and caps at 500.
func ListNewVideosPaged(ctx context.Context, q *db.Queries, since time.Time, afterID, cursor, creatorID, showID string, limit int32) (NewVideoPage, error) {
	return ListNewVideosFiltered(ctx, q, since, afterID, cursor, creatorID, showID, limit, nil)
}

// ListNewVideosFiltered applies the live readiness check before keyset pagination.
// Total remains the ingest count, without scanning every archived transcript.
func ListNewVideosFiltered(ctx context.Context, q *db.Queries, since time.Time, afterID, cursor, creatorID, showID string, limit int32, ready *bool) (NewVideoPage, error) {
	if q == nil {
		return NewVideoPage{}, fmt.Errorf("database is required")
	}
	query, err := resolveNewVideoQuery(since, afterID, cursor, limit)
	if err != nil {
		return NewVideoPage{}, err
	}
	creator, err := parseOptionalFilter(creatorID)
	if err != nil {
		return NewVideoPage{}, fmt.Errorf("invalid creator_id")
	}
	show, err := parseOptionalFilter(showID)
	if err != nil {
		return NewVideoPage{}, fmt.Errorf("invalid show")
	}
	if queriesDB(q) == nil {
		return NewVideoPage{}, fmt.Errorf("database is required")
	}
	total, err := countVideosIngestedSince(ctx, q, query.TotalSince, creator, show)
	if err != nil {
		return NewVideoPage{}, err
	}
	params := &db.ListVideosIngestedSinceParams{
		RequireClipData: ready != nil && *ready,
		AfterID:         parseOptionalUUID(query.AfterID),
		Since:           pgtype.Timestamptz{Time: query.Since.UTC(), Valid: true},
		CreatorID:       creator,
		ShowCreatorID:   show,
		RowLimit:        query.Limit + 1,
	}
	page := NewVideoPage{Videos: make([]NewVideo, 0, query.Limit), Total: total}
	var last *db.ListVideosIngestedSinceRow
	for {
		rows, err := q.ListVideosIngestedSince(ctx, params)
		if err != nil {
			return NewVideoPage{}, err
		}
		for _, row := range rows {
			if len(page.Videos) == int(query.Limit) && ready == nil {
				page.NextCursor, err = encodeNewVideoCursor(last.CreatedAt.Time, uuidText(last.ID))
				return page, err
			}
			video, err := archivedNewVideo(ctx, q, row)
			if err != nil {
				return NewVideoPage{}, err
			}
			if ready != nil && video.ReadyToClip != *ready {
				continue
			}
			if len(page.Videos) == int(query.Limit) {
				page.NextCursor, err = encodeNewVideoCursor(last.CreatedAt.Time, uuidText(last.ID))
				return page, err
			}
			page.Videos = append(page.Videos, video)
			last = row
		}
		if len(rows) < int(params.RowLimit) {
			return page, nil
		}
		tail := rows[len(rows)-1]
		params.AfterID, params.Since = tail.ID, tail.CreatedAt
	}
}

func countVideosIngestedSince(ctx context.Context, q *db.Queries, since time.Time, creator, show pgtype.UUID) (int, error) {
	raw := queriesDB(q)
	if raw == nil {
		return 0, fmt.Errorf("database is required")
	}
	var n int64
	if err := func() error {
		v, err := sqlcQueries(raw).CountVideosIngestedSinceArgs(ctx, since.UTC(), creator, show)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&n, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return 0, err
	}
	if n < 0 {
		return 0, nil
	}
	return int(n), nil
}

func archivedNewVideo(ctx context.Context, q *db.Queries, row *db.ListVideosIngestedSinceRow) (NewVideo, error) {
	ready, err := Assess(ctx, q, row.ID)
	if err != nil {
		return NewVideo{}, err
	}
	creatorText := uuidText(row.ShowCreatorID)
	if creatorText == "" {
		creatorText = uuidText(row.ChannelCreatorID)
	}
	return NewVideo{
		ClipSummary:           ready.ClipSummary,
		TranscriptCoveragePct: ready.TranscriptCoveragePct,
		VideoID:               uuidText(row.ID),
		Title:                 row.Title,
		CreatorID:             creatorText,
		ChannelID:             uuidText(row.ChannelRowID),
		ShowCreatorID:         uuidText(row.ShowCreatorID),
		DurationS:             row.DurationSeconds,
		PublishedAt:           dateText(row.UploadDate),
		SourceURL:             row.Src,
		CreatedAt:             row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
		ReadyForClipping:      ready.ReadyForClipping,
		Analyses:              ready.Analyses,
	}, nil
}
