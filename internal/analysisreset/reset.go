package analysisreset

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Result is what one clear-and-redo removed and queued.
// The video file is never deleted.
type Result struct {
	Cancelled    int64    `json:"cancelled"`
	Transcripts  int64    `json:"transcripts"`
	Windows      int64    `json:"context_windows"`
	Sets         int64    `json:"context_sets"`
	SpeakerRows  int64    `json:"speaker_rows"`
	AudioSets    int64    `json:"audio_sets"`
	CaptionFiles int      `json:"caption_files"`
	Queued       []string `json:"queued"`
	Note         string   `json:"note"`
}

// Transcript deletes the saved transcript and the chapters built from it,
// removes caption sidecars, and queues captions from the start.
// Context runs again only after the new transcript covers the video.
func Transcript(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video) (Result, error) {
	var res Result
	if err := requireVideo(dbc, video); err != nil {
		return res, err
	}
	err := withVideo(ctx, dbc, func(q *db.Queries) error {
		var err error
		if res.Cancelled, err = q.CancelVideoMLJobs(ctx, &db.CancelVideoMLJobsParams{
			VideoID: video.ID,
			Kinds: []string{
				plugin.KindTranscribe, plugin.KindContext, plugin.KindRefine,
				plugin.KindClipJudgment, plugin.KindSpeechTone,
			},
		}); err != nil {
			return err
		}
		if res.Transcripts, err = q.DeleteVideoTranscripts(ctx, video.ID); err != nil {
			return err
		}
		return clearContextRows(ctx, q, video.ID, &res)
	})
	if err != nil {
		return res, err
	}
	dir := ""
	if video.VideoPath != nil {
		dir = filepath.Dir(strings.TrimSpace(*video.VideoPath))
	}
	n, ferr := RemoveCaptionSidecars(dir, uuidString(video.ID))
	res.CaptionFiles = n
	if ferr != nil {
		res.Note = "Cleared the transcript, but a caption file could not be removed."
		return res, ferr
	}
	if err := ingest.EnqueueCaptions(ctx, dbc.Queries(ctx), video.ID); err != nil {
		res.Note = "Cleared the transcript, but captions could not be queued."
		return res, err
	}
	res.Queued = []string{"captions"}
	res.Note = "Cleared the transcript and the chapters built from it, and queued captions from the start. The video file stays. Context runs again after captions cover the video."
	return res, nil
}

// Context deletes chapters for one video. A new run is queued only when the
// transcript already covers the file.
func Context(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video) (Result, error) {
	var res Result
	if err := requireVideo(dbc, video); err != nil {
		return res, err
	}
	err := withVideo(ctx, dbc, func(q *db.Queries) error {
		var err error
		if res.Cancelled, err = q.CancelVideoMLJobs(ctx, &db.CancelVideoMLJobsParams{
			VideoID: video.ID,
			Kinds:   []string{plugin.KindContext, plugin.KindRefine, plugin.KindClipJudgment},
		}); err != nil {
			return err
		}
		return clearContextRows(ctx, q, video.ID, &res)
	})
	if err != nil {
		return res, err
	}
	if err := contextwindow.Enqueue(ctx, dbc, video.ID); err != nil {
		res.Note = "Cleared the context chapters. " + err.Error()
		return res, nil
	}
	res.Queued = []string{"context"}
	res.Note = "Cleared the context chapters and queued them again. The video file stays."
	return res, nil
}

// Audio queues replacement speaker turns and sound events while retaining the last successful results.
// Saved speaker names stay. They only apply to the turn set they were saved with.
func Audio(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video) (Result, error) {
	var res Result
	if err := requireVideo(dbc, video); err != nil {
		return res, err
	}
	if err := audioevents.CheckReady(ctx); err != nil {
		return res, err
	}
	path := ""
	if video.VideoPath != nil {
		path = strings.TrimSpace(*video.VideoPath)
	}
	err := withVideo(ctx, dbc, func(q *db.Queries) error {
		var err error
		if res.Cancelled, err = q.CancelVideoMLJobs(ctx, &db.CancelVideoMLJobsParams{
			VideoID: video.ID,
			Kinds:   []string{plugin.KindDiarize, plugin.KindAudioEvents, plugin.KindVoiceMatch},
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	q := dbc.Queries(ctx)
	var queueErr error
	// Queue the upstream replacement first so a worker cannot consume old audio
	// evidence during the gap between the two requests.
	if err := audioevents.EnqueueAgain(ctx, q, video.ID, path); err != nil {
		queueErr = err
	} else {
		res.Queued = append(res.Queued, "sound events")
	}
	if err := diarize.EnqueueAgain(ctx, q, video.ID, path); err != nil {
		if queueErr == nil {
			queueErr = err
		}
	} else {
		res.Queued = append(res.Queued, "speakers")
	}
	if e := q.PromoteArchivedVideoJobs(ctx, &db.PromoteArchivedVideoJobsParams{VideoID: video.ID, Priority: 10}); e != nil && queueErr == nil {
		queueErr = e
	}
	if queueErr != nil {
		res.Note = "Kept the last successful speaker turns and sound events. " + queueErr.Error()
		return res, queueErr
	}
	res.Note = "Queued replacement speaker turns and sound events; previous results stay available until publication. The video file stays."
	return res, nil
}

func requireVideo(dbc *db.DatabaseConnection, video *db.Video) error {
	if dbc == nil || video == nil || !video.ID.Valid {
		return errors.New("missing video")
	}
	return nil
}

func withVideo(ctx context.Context, dbc *db.DatabaseConnection, fn func(*db.Queries) error) error {
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func clearContextRows(ctx context.Context, q *db.Queries, videoID pgtype.UUID, res *Result) error {
	shorts, err := q.DeleteContextShortsForVideo(ctx, videoID)
	if err != nil {
		return err
	}
	chapters, err := q.DeleteContextWindowsForVideo(ctx, videoID)
	if err != nil {
		return err
	}
	res.Windows = shorts + chapters
	res.Sets, err = q.DeleteContextWindowSetsForVideo(ctx, videoID)
	return err
}

func uuidString(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}
