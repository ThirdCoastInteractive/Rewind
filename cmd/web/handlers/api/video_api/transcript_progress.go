package video_api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/utils/format"
)

// loadLiveTranscriptProgress loads the current transcript coverage and latest slice checkpoint.
func loadLiveTranscriptProgress(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video) templates.TranscriptProgressView {
	if dbc == nil || video == nil {
		return templates.TranscriptProgressView{}
	}
	q := dbc.Queries(ctx)
	transcript, transcriptErr := q.GetVideoTranscript(ctx, video.ID)
	if transcriptErr != nil && !errors.Is(transcriptErr, pgx.ErrNoRows) {
		return templates.TranscriptProgressView{}
	}
	jobs, err := q.ListMLJobsForVideo(ctx, video.ID)
	if err == nil {
		return liveTranscriptProgress(video.DurationSeconds, transcript, jobs)
	}
	return liveTranscriptProgress(video.DurationSeconds, transcript, nil)
}

func liveTranscriptProgress(durationSeconds *int32, transcript *db.VideoTranscript, jobs []*db.MlJob) templates.TranscriptProgressView {
	view := buildLiveTranscriptProgress(durationSeconds, transcript, newestTranscribeCheckpoint(jobs))
	view.Active = view.Active && hasActiveTranscribeJob(jobs)
	return view
}

func buildLiveTranscriptProgress(durationSeconds *int32, transcript *db.VideoTranscript, checkpoint []byte) templates.TranscriptProgressView {
	view := templates.TranscriptProgressView{}
	if durationSeconds == nil || *durationSeconds <= 0 {
		return view
	}
	duration := float64(*durationSeconds)
	covered := totalTranscriptCovered(transcript, duration)
	view.Active = covered < duration
	view.CoveredLabel = format.Duration(covered)
	view.DurationLabel = format.Duration(duration)
	percent := int(math.Round(100 * covered / duration))
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	if covered < duration && percent == 100 {
		percent = 99
	}
	view.Percent = &percent
	if len(checkpoint) == 0 {
		return view
	}
	var cp struct {
		SlicesDone  int     `json:"slices_done"`
		SlicesTotal int     `json:"slices_total"`
		Device      string  `json:"device"`
		RTF         float64 `json:"rtf"`
	}
	if json.Unmarshal(checkpoint, &cp) == nil {
		if cp.SlicesDone >= 0 && cp.SlicesTotal > 0 && cp.SlicesDone <= cp.SlicesTotal {
			view.SlicesDone = cp.SlicesDone
			view.SlicesTotal = cp.SlicesTotal
		}
		view.Device = cp.Device
		view.RTF = cp.RTF
		if cp.RTF > 0 && math.IsInf(cp.RTF, 0) == false && math.IsNaN(cp.RTF) == false {
			remaining := math.Max(0, duration-covered) / cp.RTF
			if remaining > 0 {
				view.ETA = fmt.Sprintf("about %d min left", int(math.Ceil(remaining/60)))
			}
		}
	}
	return view
}

func hasActiveTranscribeJob(jobs []*db.MlJob) bool {
	for _, job := range jobs {
		if job == nil || job.Kind != "transcribe" {
			continue
		}
		switch job.Status {
		case "queued", "processing", "retry_wait", "waiting_model", "waiting_assets", "paused":
			return true
		}
	}
	return false
}

func transcriptCoverageRanges(row *db.VideoTranscript, duration float64) [][2]float64 {
	if row == nil {
		return nil
	}
	var ranges [][2]float64
	if len(row.Coverage) > 0 {
		if err := json.Unmarshal(row.Coverage, &ranges); err != nil {
			return nil
		}
		if len(ranges) > 0 {
			return sanitizeTranscriptRanges(ranges, duration)
		}
	}
	// Legacy complete rows and SQL JSON null/[] rows have no explicit coverage.
	// Use their timed cues so a sparse imported transcript cannot appear complete.
	cues, err := captions.CuesFromStoredTranscript(row.Cues, row.Raw)
	if err != nil {
		return nil
	}
	for _, cue := range cues {
		if cue.Start >= 0 && cue.End > cue.Start && cue.Start < duration {
			ranges = append(ranges, [2]float64{cue.Start, math.Min(duration, cue.End)})
		}
	}
	return sanitizeTranscriptRanges(ranges, duration)
}

func sanitizeTranscriptRanges(ranges [][2]float64, duration float64) [][2]float64 {
	clean := make([][2]float64, 0, len(ranges))
	for _, r := range ranges {
		if math.IsNaN(r[0]) || math.IsNaN(r[1]) || math.IsInf(r[0], 0) || math.IsInf(r[1], 0) || r[1] <= r[0] {
			continue
		}
		start := math.Max(0, r[0])
		end := math.Min(duration, r[1])
		if end > start {
			clean = append(clean, [2]float64{start, end})
		}
	}
	return clean
}

func totalTranscriptCovered(row *db.VideoTranscript, duration float64) float64 {
	if row == nil {
		return 0
	}
	covered, _, _, _ := transcription.CoverageProgress(transcriptCoverageRanges(row, duration), duration, transcription.SliceSeconds)
	return covered
}
