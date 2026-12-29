package stitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

const (
	SourceTimestamp = "source_timestamp"
	DeadAirTally    = "dead_air"
)

// ClockSpan gives a clock's value at StartUS, followed by an optional slope
// in source seconds per project second. A missing span displays no value.
type ClockSpan struct {
	StartUS int64   `json:"start_us"`
	EndUS   int64   `json:"end_us"`
	ValueUS int64   `json:"value_us"`
	Rate    float64 `json:"rate"`
}

type speechRange struct{ start, end int64 }

func hasClock(overlays []Overlay, kind string) bool {
	for _, o := range overlays {
		if o.Visible && o.Kind == kind {
			return true
		}
	}
	return false
}

// LoadOverlayClocks freezes timing from each distinct source's stored speaker
// turns. An absent analysis must never be interpreted as a wholly silent video.
func LoadOverlayClocks(ctx context.Context, q *db.Queries, t *Timeline, forExport bool) error {
	speech := map[string][]speechRange{}
	if hasClock(t.Overlays, DeadAirTally) {
		for _, seg := range t.Segments {
			if seg.VideoID == "" {
				if forExport && seg.Type == "stitch" {
					return fmt.Errorf("dead-air tally needs original source speech analysis for nested segment %s", seg.ID)
				}
				continue
			}
			if _, seen := speech[seg.VideoID]; seen {
				continue
			}
			var id pgtype.UUID
			if err := id.Scan(seg.VideoID); err != nil {
				return err
			}
			row, err := q.GetSpeakerTurns(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && row == nil) {
				if forExport {
					return fmt.Errorf("dead-air tally requires speaker detection for source %s", seg.VideoID)
				}
				speech[seg.VideoID] = nil
				continue
			}
			if err != nil {
				return err
			}
			var turns []struct{ Start, End float64 }
			if err := json.Unmarshal(row.Turns, &turns); err != nil {
				return fmt.Errorf("read speaker turns for %s: %w", seg.VideoID, err)
			}
			ranges := make([]speechRange, 0, len(turns))
			for _, turn := range turns {
				if turn.End > turn.Start {
					ranges = append(ranges, speechRange{int64(math.Round(turn.Start * 1e6)), int64(math.Round(turn.End * 1e6))})
				}
			}
			sort.Slice(ranges, func(i, j int) bool { return ranges[i].start < ranges[j].start })
			merged := ranges[:0]
			for _, r := range ranges {
				if n := len(merged); n > 0 && r.start <= merged[n-1].end {
					merged[n-1].end = max(merged[n-1].end, r.end)
				} else {
					merged = append(merged, r)
				}
			}
			speech[seg.VideoID] = merged
		}
	}
	t.OverlayClocks = overlayClocks(*t, speech)
	return nil
}

func overlayClocks(t Timeline, speech map[string][]speechRange) map[string][]ClockSpan {
	source, tally := hasClock(t.Overlays, SourceTimestamp), hasClock(t.Overlays, DeadAirTally)
	if !source && !tally {
		return nil
	}
	clocks := make(map[string][]ClockSpan)
	var accumulated int64
	known := true
	for i, seg := range t.Segments {
		start, end := seg.StartUS, seg.EndUS
		// During a dissolve the incoming picture supplies the displayed clock.
		if i+1 < len(t.Segments) {
			end = min(end, t.Segments[i+1].StartUS)
		}
		if start >= end {
			continue
		}
		if seg.VideoID == "" && seg.Type != "stitch" {
			if tally && known {
				clocks[DeadAirTally] = append(clocks[DeadAirTally], ClockSpan{start, end, accumulated, 0})
			}
			continue
		}
		rate := seg.SourceRate
		if rate <= 0 {
			rate = 1
		}
		if source {
			clocks[SourceTimestamp] = append(clocks[SourceTimestamp], ClockSpan{start, end, seg.SourceInUS, rate})
		}
		if !tally || !known {
			continue
		}
		turns := speech[seg.VideoID]
		if turns == nil {
			known = false
			continue
		}
		cursor := seg.SourceInUS
		last := cursor + int64(math.Round(float64(end-start)*rate))
		emit := func(to int64, count bool) {
			if to <= cursor {
				return
			}
			projectAt := func(us int64) int64 { return start + int64(math.Round(float64(us-seg.SourceInUS)/rate)) }
			span := ClockSpan{StartUS: projectAt(cursor), EndUS: projectAt(to), ValueUS: accumulated}
			if count {
				span.Rate = rate
				accumulated += to - cursor
			}
			if span.EndUS > span.StartUS {
				clocks[DeadAirTally] = append(clocks[DeadAirTally], span)
			}
			cursor = to
		}
		first := sort.Search(len(turns), func(j int) bool { return turns[j].end > cursor })
		for _, turn := range turns[first:] {
			if turn.start >= last {
				break
			}
			emit(min(turn.start, last), true)
			emit(min(turn.end, last), false)
		}
		emit(last, true)
	}
	return clocks
}

// ClockTextOverlays converts the clocks to ordinary text cues in the requested
// render window. No per-second cues are stored in the project or browser DOM.
func ClockTextOverlays(overlays []Overlay, clocks map[string][]ClockSpan, start, end int64) []Overlay {
	if !hasClock(overlays, SourceTimestamp) && !hasClock(overlays, DeadAirTally) {
		return overlays
	}
	var out []Overlay
	for _, o := range overlays {
		if o.Kind != SourceTimestamp && o.Kind != DeadAirTally {
			out = append(out, o)
			continue
		}
		if !o.Visible {
			continue
		}
		spans := clocks[o.Kind]
		prefix := o.Text
		if prefix == "" {
			if o.Kind == SourceTimestamp {
				prefix = "Source"
			} else {
				prefix = "Dead air"
			}
		}
		first := sort.Search(len(spans), func(j int) bool { return spans[j].EndUS > max(o.StartUS, start) })
		for _, s := range spans[first:] {
			at, stop := max(start, o.StartUS, s.StartUS), min(end, o.EndUS, s.EndUS)
			if s.StartUS >= min(end, o.EndUS) {
				break
			}
			for at < stop {
				elapsed := s.ValueUS + int64(math.Round(float64(at-s.StartUS)*s.Rate))
				sec := elapsed / 1_000_000
				next := stop
				if s.Rate > 0 {
					next = min(stop, max(at+1, s.StartUS+int64(math.Ceil(float64((sec+1)*1_000_000-s.ValueUS)/s.Rate))))
				}
				cue := o
				cue.Kind = "text"
				cue.StartUS = at
				cue.EndUS = next
				cue.Text = fmt.Sprintf("%s %02d:%02d:%02d", prefix, sec/3600, sec/60%60, sec%60)
				out = append(out, cue)
				at = next
			}
		}
	}
	return out
}
