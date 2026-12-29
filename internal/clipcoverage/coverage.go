// Package clipcoverage maps Rewind's edits and exclusions to source seconds.
package clipcoverage

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/showseg"
	"thirdcoast.systems/rewind/pkg/captions"
)

type Block struct {
	Start  float64 `json:"start"`
	End    float64 `json:"end"`
	Kind   string  `json:"kind"`
	Reason string  `json:"reason,omitempty"`
}

type turn struct {
	Start, End float64
	Speaker    string
	Pooled     bool
}

type Episode struct {
	VideoID       string       `json:"video_id"`
	Title         string       `json:"title"`
	Duration      float64      `json:"duration"`
	Blocks        []Block      `json:"blocks"`
	Uncovered     [][2]float64 `json:"uncovered"`
	UncoveredPct  float64      `json:"uncovered_pct"`
	HasTranscript bool         `json:"has_transcript"`
	cues          []captions.Cue
	windows       []*db.CoverageWindowsRow
	events        []*db.CoverageEventsRow
	turns         []turn
}

// Load only accepts video IDs already scoped by the caller or a scoped channel query.
func Load(ctx context.Context, q *db.Queries, viewer pgtype.UUID, params db.CoverageEpisodesParams, analysis bool) ([]*Episode, error) {
	rows, err := q.CoverageEpisodes(ctx, &params)
	if err != nil {
		return nil, err
	}
	out := make([]*Episode, 0, len(rows))
	byID := map[pgtype.UUID]*Episode{}
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, v := range rows {
		e := &Episode{VideoID: v.ID.String(), Title: v.Title, Duration: v.Duration, Blocks: []Block{}}
		if v.Bumper {
			e.add(0, v.Duration, "bumper", "Recurring bumper video")
		}
		out = append(out, e)
		ids = append(ids, v.ID)
		byID[v.ID] = e
	}
	if len(ids) == 0 {
		return out, nil
	}
	published, err := q.CoveragePublished(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, p := range published {
		byID[p.VideoID].ranges(p.Coverage, "published", "")
	}
	projects, err := q.CoverageProjects(ctx, &db.CoverageProjectsParams{Viewer: viewer, Ids: ids})
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		kind, reason := "draft", ""
		switch {
		case p.Posted && p.Snapshot:
			continue // frozen upload ranges above supersede later edits
		case p.Posted:
			kind = "published"
		case p.ReviewStatus == "dropped":
			kind, reason = "dropped", cmp.Or(strings.TrimSpace(p.Reason), "Dropped in review")
		case p.Archived:
			kind, reason = "archived", cmp.Or(strings.TrimSpace(p.Reason), "Archived project")
		case p.ReviewStatus == "review" || p.ReviewStatus == "upload":
			kind = "in_review"
		}
		byID[p.VideoID].ranges(p.Coverage, kind, reason)
	}
	excluded, err := q.CoverageExclusions(ctx, &db.CoverageExclusionsParams{Ids: ids, Viewer: viewer})
	if err != nil {
		return nil, err
	}
	for _, x := range excluded {
		byID[x.VideoID].add(x.StartAt, x.EndAt, x.Kind, x.Reason)
	}
	windows, err := q.CoverageWindows(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, w := range windows {
		e := byID[w.VideoID]
		e.windows = append(e.windows, w)
	}
	// Bound memory even for a page of multi-hour VODs with word-level cues.
	for batch := range slices.Chunk(ids, 3) {
		transcripts, err := q.CoverageTranscript(ctx, batch)
		if err != nil {
			return nil, err
		}
		for _, t := range transcripts {
			var cues []struct {
				Start, End float64
				Text       string
			}
			if err := json.Unmarshal(t.Cues, &cues); err != nil {
				return nil, fmt.Errorf("transcript %s: %w", t.ID, err)
			}
			e := byID[t.ID]
			e.HasTranscript = len(cues) > 0
			for _, c := range cues {
				e.cues = append(e.cues, captions.Cue{Start: c.Start, End: c.End, Text: c.Text})
			}
		}
	}
	if analysis {
		events, err := q.CoverageEvents(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, a := range events {
			e := byID[a.VideoID]
			e.events = append(e.events, a)
		}
		turns, err := q.CoverageTurns(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, t := range turns {
			if err := json.Unmarshal(t.Turns, &byID[t.VideoID].turns); err != nil {
				return nil, err
			}
		}
	}
	for _, e := range out {
		slices.SortStableFunc(e.cues, func(a, b captions.Cue) int { return cmp.Compare(a.Start, b.Start) })
		slices.SortStableFunc(e.turns, func(a, b turn) int { return cmp.Compare(a.Start, b.Start) })
		e.classify()
		e.finish()
		if !analysis {
			e.cues = nil
			e.windows = nil
		}
	}
	return out, nil
}

func (e *Episode) ranges(ranges pgtype.Multirange[pgtype.Range[pgtype.Int8]], kind, reason string) {
	for _, r := range ranges {
		e.add(float64(r.Lower.Int64)/1e6, float64(r.Upper.Int64)/1e6, kind, reason)
	}
}

func (e *Episode) add(start, end float64, kind, reason string) {
	start = max(0, start)
	end = min(end, e.Duration)
	if end > start {
		e.Blocks = append(e.Blocks, Block{start, end, kind, reason})
	}
}

func (e *Episode) classify() {
	labels := showseg.LabelRanges(e.cues, nil)
	for _, label := range labels {
		switch label.Kind {
		case "ad_read":
			e.add(label.Start, label.End, "ad_read", "Sponsor copy in transcript")
		case "credits":
			e.add(label.Start, label.End, "bumper", "Credits")
		}
	}
	for _, w := range e.windows {
		switch {
		case showseg.SpanKind(w.Title, w.Summary, w.StartTs, w.EndTs, labels) == "ad_read":
			e.add(w.StartTs, w.EndTs, "ad_read", "Sponsor segment")
		case strings.Contains(strings.ToLower(w.Title), "bumper"):
			e.add(w.StartTs, w.EndTs, "bumper", "Bumper in episode context")
		}
	}
}

func (e *Episode) finish() {
	slices.SortFunc(e.Blocks, func(a, b Block) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.End, b.End), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Reason, b.Reason))
	})
	e.Blocks = slices.Compact(e.Blocks)
	e.Uncovered = e.gaps(true, true)
	seconds := 0.0
	for _, g := range e.Uncovered {
		seconds += g[1] - g[0]
	}
	if e.Duration > 0 {
		e.UncoveredPct = min(100, 100*seconds/e.Duration)
	}
}

// Keep overlapping categories visible, but subtract their union exactly once.
// Discards, active claims and processing deadzones are never eligible.
func (e *Episode) gaps(excludeCovered, excludeAds bool) [][2]float64 {
	out := make([][2]float64, 0)
	cursor := 0.0
	for _, b := range e.Blocks {
		switch b.Kind {
		case "draft", "published", "in_review":
			if !excludeCovered {
				continue
			}
		case "ad_read", "bumper":
			if !excludeAds {
				continue
			}
		}
		if b.Start > cursor {
			out = append(out, [2]float64{cursor, b.Start})
		}
		cursor = max(cursor, b.End)
	}
	if cursor < e.Duration {
		out = append(out, [2]float64{cursor, e.Duration})
	}
	return out
}
