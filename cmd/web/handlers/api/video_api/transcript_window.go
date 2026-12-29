package video_api

import (
	"math"
	"strconv"
	"strings"

	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/stitch"
)

const (
	transcriptPageSizeDefault = 80
	transcriptPageSizeMax     = 200
	// Hard ceiling on cue rows in one response. Page size is capped lower, at 200.
	transcriptCueRowsMax = 300
	// transcriptPlayheadPad is the half-window around the playhead, in seconds.
	transcriptPlayheadPad = 300
)

// transcriptPage is one slice of cues plus the speaker turns that overlap it.
// Cursor is the offset of the next page. A request past the end keeps that
// cursor, returns no cues, and sets HasMore false.
type transcriptPage struct {
	Cues     []components.TranscriptCue
	Turns    []analysistimeline.Turn
	Cursor   int
	Offset   int
	PageSize int
	HasMore  bool
	HasPrev  bool
	Start    float64
	End      float64
}

func parseTranscriptPageSize(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return transcriptPageSizeDefault
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return transcriptPageSizeDefault
	}
	return normalizeTranscriptPageSize(n)
}

func normalizeTranscriptPageSize(pageSize int) int {
	if pageSize <= 0 {
		return transcriptPageSizeDefault
	}
	if pageSize > transcriptPageSizeMax {
		pageSize = transcriptPageSizeMax
	}
	return clampTranscriptCueCount(pageSize)
}

func clampTranscriptCueCount(n int) int {
	if n > transcriptCueRowsMax {
		return transcriptCueRowsMax
	}
	return n
}

func parseTranscriptCursor(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// transcriptWindow pages cues and clips turns to that page's time range.
// pageSize defaults to 80 and is capped at 200. cursor is a cue offset.
// One response never includes more than transcriptCueRowsMax cue rows.
func transcriptWindow(cues []components.TranscriptCue, turns []analysistimeline.Turn, cursor, pageSize int) transcriptPage {
	pageSize = normalizeTranscriptPageSize(pageSize)
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= len(cues) {
		return transcriptPage{Cursor: cursor, Offset: cursor, PageSize: pageSize, HasMore: false, HasPrev: cursor > 0}
	}
	end := cursor + pageSize
	if maxEnd := cursor + transcriptCueRowsMax; end > maxEnd {
		end = maxEnd
	}
	if end > len(cues) {
		end = len(cues)
	}
	page := make([]components.TranscriptCue, end-cursor)
	copy(page, cues[cursor:end])
	start, stop := cueTimeWindow(page)
	clipped := clipTurnsToWindow(turns, start, stop)
	page = assignPrimarySpeakers(page, clipped)
	return transcriptPage{
		Cues:     page,
		Turns:    clipped,
		Cursor:   end,
		Offset:   cursor,
		PageSize: pageSize,
		HasMore:  end < len(cues),
		HasPrev:  cursor > 0,
		Start:    start,
		End:      stop,
	}
}

// parseTranscriptAt reports the playhead time when the query asked for one.
func parseTranscriptAt(raw string) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	at, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(at) || math.IsInf(at, 0) || at < 0 {
		return 0, false
	}
	return at, true
}

// transcriptWindowAround returns the page that contains at, expanded to about
// five minutes on either side and capped at pageSize. The cue under the
// playhead stays inside the page.
func transcriptWindowAround(cues []components.TranscriptCue, turns []analysistimeline.Turn, at float64, pageSize int) transcriptPage {
	pageSize = normalizeTranscriptPageSize(pageSize)
	if len(cues) == 0 {
		return transcriptPage{PageSize: pageSize}
	}
	hit := 0
	for i, cue := range cues {
		if cue.Start <= at {
			hit = i
			continue
		}
		break
	}
	lo := at - transcriptPlayheadPad
	hi := at + transcriptPlayheadPad
	start, end := hit, hit+1
	for end-start < pageSize {
		grew := false
		if start > 0 && cues[start-1].End > lo {
			start--
			grew = true
		}
		if end-start < pageSize && end < len(cues) && cues[end].Start < hi {
			end++
			grew = true
		}
		if !grew {
			break
		}
	}
	return transcriptWindow(cues, turns, start, end-start)
}

// assignPrimarySpeakers gives each cue one primary speaker: the label with the
// most overlap. Other overlapping speakers are also_speaking. No overlap leaves
// the primary empty.
func assignPrimarySpeakers(cues []components.TranscriptCue, turns []analysistimeline.Turn) []components.TranscriptCue {
	if len(cues) == 0 {
		return cues
	}
	lines := make([]stitch.CueLine, len(cues))
	for i, cue := range cues {
		lines[i] = stitch.CueLine{Start: cue.Start, End: cue.End, Text: cue.Text}
	}
	speakerTurns := make([]stitch.SpeakerTurn, 0, len(turns))
	for _, turn := range turns {
		speakerTurns = append(speakerTurns, stitch.SpeakerTurn{Start: turn.Start, End: turn.End, Speaker: turn.Speaker})
	}
	assigned := stitch.PrimarySpeakers(lines, speakerTurns)
	for i := range cues {
		cues[i].PrimarySpeaker = assigned[i].PrimarySpeaker
		cues[i].AlsoSpeaking = assigned[i].AlsoSpeaking
	}
	return cues
}

func cueTimeWindow(cues []components.TranscriptCue) (float64, float64) {
	if len(cues) == 0 {
		return 0, 0
	}
	start, end := cues[0].Start, cues[0].End
	for _, cue := range cues[1:] {
		if cue.Start < start {
			start = cue.Start
		}
		if cue.End > end {
			end = cue.End
		}
	}
	return start, end
}

// clipTurnsToWindow keeps turns that overlap [start, end).
// A turn that ends before the window, or starts after it, is dropped.
// Touching an endpoint is not an overlap.
func clipTurnsToWindow(turns []analysistimeline.Turn, start, end float64) []analysistimeline.Turn {
	if len(turns) == 0 || !(end > start) {
		return nil
	}
	out := make([]analysistimeline.Turn, 0, len(turns))
	for _, turn := range turns {
		if turn.End <= start || turn.Start >= end {
			continue
		}
		out = append(out, turn)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
