package ingest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// LiveTranscribePriority is hotter than a captions click (10) and background ASR (160).
const LiveTranscribePriority int32 = 5

// enqueueTranscribeJob queues background ASR on rewind-ml. Priority shows and
// live or was-live videos receive the live priority. A finished transcript is
// not replaced from this path.
func enqueueTranscribeJob(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	if transcribeAutoEnqueueCapped(ctx, q, videoID) {
		return nil
	}
	priority, prompt := backgroundTranscribe(ctx, q, videoID)
	return enqueueTranscribe(ctx, q, videoID, priority, prompt)
}

// transcribeAutoEnqueueCapped stops catchup from requeueing the same transcript
// failure. Priority and ML concurrency are unchanged. Explicit caption replace
// does not call this path.
func transcribeAutoEnqueueCapped(ctx context.Context, q *db.Queries, videoID pgtype.UUID) bool {
	if q == nil || !videoID.Valid {
		return false
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil || video == nil {
		return false
	}
	return assetKindCapped(video.AssetsStatus, "transcribe", fileHashString(video.FileHash))
}

// liveTranscribePriority is 5 for a live or was-live video and 160 otherwise.
func liveTranscribePriority(isLive, wasLive bool, liveStatus string) int32 {
	if isLive || wasLive {
		return LiveTranscribePriority
	}
	switch strings.ToLower(strings.TrimSpace(liveStatus)) {
	case "is_live", "was_live":
		return LiveTranscribePriority
	default:
		return 160
	}
}

func backgroundTranscribe(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (int32, string) {
	priority := int32(160)
	prompt := transcription.CPUPromptVersion
	if q == nil || !videoID.Valid {
		return priority, prompt
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil || video == nil {
		return priority, prompt
	}
	if liveTranscribePriority(video.Info.IsLive, video.Info.WasLive, video.Info.LiveStatus) == LiveTranscribePriority {
		return LiveTranscribePriority, ""
	}
	showCreatorID, err := q.GetVideoEffectiveCreatorID(ctx, videoID)
	if err == nil && isPriorityShow(ctx, showCreatorID) {
		return LiveTranscribePriority, ""
	}
	return priority, prompt
}

func isPriorityShow(ctx context.Context, showCreatorID pgtype.UUID) bool {
	if !showCreatorID.Valid {
		return false
	}
	for _, creatorID := range runtimecfg.PriorityCreatorIDs(ctx) {
		if showCreatorID == creatorID {
			return true
		}
	}
	return false
}

// enqueueCaptionReplace queues a captions pass that may replace a finished
// transcript. The Captions button and a captions-scope regen are the only callers.
func enqueueCaptionReplace(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	if err := enqueueTranscribe(ctx, q, videoID, 10, transcription.ReplacePromptVersion); err != nil {
		return err
	}
	return plugin.Requeue(ctx, plugin.Job{
		VideoID:       videoID.String(),
		Kind:          plugin.KindTranscribe,
		Priority:      10,
		PromptVersion: transcription.ReplacePromptVersion,
	})
}

// enqueueTranscriptIfMissing stores an on-disk caption file or queues speech
// recognition when the stored transcript is missing or still partial.
func enqueueTranscriptIfMissing(ctx context.Context, q *db.Queries, videoID pgtype.UUID, mediaPath string) error {
	transcript, err := q.GetVideoTranscript(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && transcript != nil && captions.TranscriptHasSpeech(transcript.Text, transcript.Cues) {
		video, verr := q.GetVideoByID(ctx, videoID)
		if verr != nil && !errors.Is(verr, pgx.ErrNoRows) {
			return verr
		}
		var dur float64
		if verr == nil && video != nil && video.DurationSeconds != nil {
			dur = float64(*video.DurationSeconds)
		}
		// Unknown duration cannot prove a gap. Requeueing here would loop.
		if dur <= 0 || transcription.TranscriptFinished(dur, transcript.Coverage, transcript.Cues) {
			return nil
		}
		return enqueueTranscribeJob(ctx, q, videoID)
	}
	if captionImportEnabled(ctx) && strings.TrimSpace(mediaPath) != "" {
		if capPath, lang, ok := findCanonicalCaptionFilePath(filepath.Dir(mediaPath), videoID.String()); ok {
			ierr := ingestTranscriptFile(ctx, q, videoID, lang, capPath)
			if ierr == nil || errors.Is(ierr, captions.ErrSilenceOnly) {
				again, err2 := q.GetVideoTranscript(ctx, videoID)
				if err2 != nil && !errors.Is(err2, pgx.ErrNoRows) {
					return err2
				}
				if err2 == nil && again != nil && captions.TranscriptHasSpeech(again.Text, again.Cues) {
					video, verr := q.GetVideoByID(ctx, videoID)
					if verr != nil && !errors.Is(verr, pgx.ErrNoRows) {
						return verr
					}
					var dur float64
					if verr == nil && video != nil && video.DurationSeconds != nil {
						dur = float64(*video.DurationSeconds)
					}
					if dur <= 0 || transcription.TranscriptFinished(dur, again.Coverage, again.Cues) {
						return nil
					}
					return enqueueTranscribeJob(ctx, q, videoID)
				}
			}
		}
	}
	return enqueueTranscribeJob(ctx, q, videoID)
}

// EnqueueCaptions queues speech-to-text for one video and restarts a finished run.
// A stored file path also queues speaker detection when it is enabled.
func EnqueueCaptions(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	if err := enqueueCaptionReplace(ctx, q, videoID); err != nil {
		return err
	}
	if q == nil {
		return nil
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	path := ""
	if video != nil && video.VideoPath != nil {
		path = strings.TrimSpace(*video.VideoPath)
	}
	if path == "" {
		return nil
	}
	dErr := diarize.EnqueueIfMissing(ctx, q, videoID, path)
	if e := q.PromoteArchivedVideoJobs(ctx, &db.PromoteArchivedVideoJobsParams{VideoID: videoID, Priority: 10}); e != nil && dErr == nil {
		return e
	}
	if dErr != nil {
		return dErr
	}
	return nil
}

func enqueueTranscribe(ctx context.Context, q *db.Queries, videoID pgtype.UUID, priority int32, promptVersion string) error {
	_ = q
	return plugin.Enqueue(ctx, plugin.Job{
		VideoID:       videoID.String(),
		Kind:          plugin.KindTranscribe,
		Priority:      priority,
		PromptVersion: promptVersion,
	})
}

func findCanonicalCaptionFilePath(dir string, videoID string) (string, string, bool) {
	if strings.TrimSpace(dir) == "" || strings.TrimSpace(videoID) == "" {
		return "", "", false
	}
	candidates := []struct {
		path string
		lang string
	}{
		{path: filepath.Join(dir, videoID+".captions.en.vtt"), lang: "en"},
		{path: filepath.Join(dir, videoID+".captions.und.vtt"), lang: "und"},
	}
	for _, c := range candidates {
		if _, err := os.Stat(c.path); err != nil || captions.FileIsSilenceOnly(c.path) {
			continue
		}
		return c.path, c.lang, true
	}
	matches, _ := filepath.Glob(filepath.Join(dir, videoID+".captions.*.vtt"))
	for _, p := range matches {
		base := strings.ToLower(filepath.Base(p))
		if strings.HasSuffix(base, ".src.vtt") || captions.FileIsSilenceOnly(p) {
			continue
		}
		return p, captions.LangFromFilename(p), true
	}
	return "", "", false
}
