package video_api

import (
	"fmt"
	"math"

	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/pkg/utils/format"
)

func liveRanges(raw []byte, playable float64) [][2]float64 {
	return transcriptCoverageRanges(&db.VideoTranscript{Coverage: raw}, playable)
}

func liveCoverageLabel(ranges [][2]float64) string {
	if len(ranges) == 0 {
		return "Waiting for audio"
	}
	last := ranges[len(ranges)-1]
	if len(ranges) == 1 && last[0] == 0 {
		return "Through " + format.Duration(last[1])
	}
	return format.Duration(last[0]) + "–" + format.Duration(last[1]) + " · filling earlier gaps"
}

func liveProgress(row *db.GetLiveAnalysisProgressRow) templates.TranscriptProgressView {
	speakers := "Waiting for analysis"
	if row.VideoPath != "" && row.SpeakerSource == diarize.LiveFingerprint(row.VideoPath) {
		speakers = liveCoverageLabel(liveRanges(row.SpeakerCoverage, row.Playable))
	}
	latest := "Waiting for a complete 5-minute section"
	if row.ContextEnd > 0 {
		latest = format.Duration(row.ContextEnd)
	}
	return templates.TranscriptProgressView{Active: true, Live: true,
		CoveredLabel: liveCoverageLabel(liveRanges(row.Coverage, row.Playable)), Speakers: speakers, ContextEnd: latest}
}

func liveRevision(row *db.GetLiveAnalysisProgressRow) string {
	if row == nil {
		return ""
	}
	return fmt.Sprintf("%d-%d-%t", row.TranscriptRev, row.SpeakerRev, row.IngestOpen)
}

// A delta is safe only for contiguous append. A missed revision, new
// speaker assignments, gap repair or final archive requires a fresh index.
func liveTailStart(old, next *db.GetLiveAnalysisProgressRow) float64 {
	if old == nil || !next.IngestOpen || next.SpeakerRev != old.SpeakerRev || next.TranscriptRev <= old.TranscriptRev {
		return 0
	}
	before, after := liveRanges(old.Coverage, old.Playable), liveRanges(next.Coverage, next.Playable)
	if len(before) != 1 || len(after) != 1 || before[0][0] != 0 || after[0][0] != 0 || after[0][1] <= before[0][1] {
		return 0
	}
	return math.Max(0, before[0][1]-30)
}

func liveRevElement(old, next *db.GetLiveAnalysisProgressRow) string {
	return fmt.Sprintf(`<div id="transcript-index-rev" data-transcript-rev="%s" data-previous-rev="%s" data-tail-start="%.3f" hidden></div>`, liveRevision(next), liveRevision(old), liveTailStart(old, next))
}
