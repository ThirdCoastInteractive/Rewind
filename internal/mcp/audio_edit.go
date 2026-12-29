package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/waveform"
	"thirdcoast.systems/rewind/pkg/captions"
)

// editorSnapFPS is the Cut editor frame grid when a video does not say.
const editorSnapFPS = 30

type silenceArgs struct {
	VideoID   string  `json:"video_id" jsonschema:"Video UUID"`
	Start     jsnum.F `json:"start,omitempty" jsonschema:"Range start in seconds. Omit with end for the whole file."`
	End       jsnum.F `json:"end,omitempty" jsonschema:"Range end in seconds."`
	MinMS     jsnum.F `json:"min_ms,omitempty" jsonschema:"Minimum quiet run in milliseconds. Default 300, the same floor as the Cut editor."`
	Threshold jsnum.F `json:"threshold,omitempty" jsonschema:"0 uses the Cut editor threshold over the whole file. An explicit value is a fraction of full scale from 0 to 1."`
}

type peaksArgs struct {
	VideoID    string  `json:"video_id" jsonschema:"Video UUID"`
	Start      jsnum.F `json:"start,omitempty" jsonschema:"Range start in seconds. Omit with end for the whole file."`
	End        jsnum.F `json:"end,omitempty" jsonschema:"Range end in seconds."`
	Resolution jsnum.I `json:"resolution,omitempty" jsonschema:"Number of loudness samples. Default 64. Clamped to 8–240."`
}

type loudArgs struct {
	VideoID string  `json:"video_id" jsonschema:"Video UUID"`
	Start   jsnum.F `json:"start,omitempty" jsonschema:"Range start in seconds. Omit with end for the whole file."`
	End     jsnum.F `json:"end,omitempty" jsonschema:"Range end in seconds."`
	Limit   jsnum.I `json:"limit,omitempty" jsonschema:"How many spikes to return. Default 12."`
}

type snapCutArgs struct {
	VideoID   string  `json:"video_id" jsonschema:"Video UUID"`
	Time      jsnum.F `json:"time" jsonschema:"Cut time in seconds."`
	Direction string  `json:"direction,omitempty" jsonschema:"nearest (default), earlier or in, later or out."`
	MaxShift  jsnum.F `json:"max_shift,omitempty" jsonschema:"How far the cut may move, in seconds. Default 1, the Cut editor reach. Clamped to 0.05–30."`
	StopAtCue bool    `json:"stop_at_cue,omitempty" jsonschema:"When true, a later or out snap cannot pass the next transcript cue. Earlier snaps are unchanged. A time already inside a quiet gap stays put."`
}

type snapNote struct {
	Operation int     `json:"operation"`
	Type      string  `json:"type"`
	Edge      string  `json:"edge,omitempty"`
	VideoID   string  `json:"video_id,omitempty"`
	From      float64 `json:"from,omitempty"`
	To        float64 `json:"to,omitempty"`
	Reason    string  `json:"reason"`
}

func registerAudioEditTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "find_silences", Description: "List the quiet gaps the Cut editor snaps to. Centers are frame-snapped at 30 fps. The threshold is the editor floor over the whole waveform unless threshold (0–1 of full scale) is set. min_ms defaults to 300. These are the timeline snap markers, not the 5s scored suggest_clip_boundaries window."}, findSilences())
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "snap_cut", Description: "Move one cut time onto the nearest Cut silence marker or the end of a speaker turn, within max_shift seconds (default 1, the editor reach). direction is nearest, earlier (in), or later (out). stop_at_cue limits a later or out snap to the next transcript cue. The result says why it landed there. A time already inside a quiet gap stays put."}, snapCut(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_audio_peaks", Description: "Loudness samples for a range (max absolute amplitude, 0–1) plus a small waveform PNG. resolution defaults to 64 and is clamped to 8–240."}, getAudioPeaks())
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "find_loud_moments", Description: "Short amplitude spikes such as laughs, yells, or hits inside start/end, ranked against the local four-second level. Each moment has start, end, and duration. Flat speech returns none. These are loud peaks, not a laugh classifier. limit defaults to 12."}, findLoudMoments())
	registerAudioMarkerTool(srv, dbc)
}

func findSilences() func(context.Context, *mcpsdk.CallToolRequest, *silenceArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(_ context.Context, _ *mcpsdk.CallToolRequest, a *silenceArgs) (*mcpsdk.CallToolResult, any, error) {
		id, err := canonicalVideoID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		minSec, err := minValleySeconds(float64(a.MinMS))
		if err != nil {
			return nil, nil, err
		}
		threshold, mode, err := silenceThreshold(float64(a.Threshold))
		if err != nil {
			return nil, nil, err
		}
		peaks, bucket, err := loadWaveform(id)
		if err != nil {
			return nil, nil, err
		}
		gaps := waveform.QuietGaps(peaks, bucket, editorSnapFPS, minSec, threshold)
		if float64(a.End) > float64(a.Start) {
			gaps = waveform.GapsOverlapping(gaps, float64(a.Start), float64(a.End))
		}
		dur := float64(len(peaks)) * bucket
		start, end := clipRange(float64(a.Start), float64(a.End), dur)
		rows := make([]map[string]any, 0, len(gaps))
		for _, g := range gaps {
			rows = append(rows, map[string]any{
				"start":          sec6(g.Start),
				"end":            sec6(g.End),
				"center":         sec6(g.Center),
				"mean_amplitude": amp3(g.Mean),
			})
		}
		out := map[string]any{
			"video_id":       id,
			"start":          sec6(start),
			"end":            sec6(end),
			"bucket_seconds": bucket,
			"min_seconds":    minSec,
			"threshold_mode": mode,
			"silences":       rows,
		}
		if mode == "explicit" {
			out["threshold"] = float64(a.Threshold)
		}
		return jsonResult(out)
	}
}

func getAudioPeaks() func(context.Context, *mcpsdk.CallToolRequest, *peaksArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(_ context.Context, _ *mcpsdk.CallToolRequest, a *peaksArgs) (*mcpsdk.CallToolResult, any, error) {
		id, err := canonicalVideoID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		peaks, bucket, err := loadWaveform(id)
		if err != nil {
			return nil, nil, err
		}
		dur := float64(len(peaks)) * bucket
		start, end := clipRange(float64(a.Start), float64(a.End), dur)
		if end <= start {
			return nil, nil, fmt.Errorf("range is outside the waveform")
		}
		n := peakResolution(int(a.Resolution))
		samples, sampleBucket := waveform.DownsampleMax(peaks, bucket, start, end, n)
		if len(samples) == 0 {
			return nil, nil, fmt.Errorf("range is outside the waveform")
		}
		pngBytes, err := waveform.RenderPeaks(samples)
		if err != nil {
			return nil, nil, err
		}
		width := len(samples) * 2
		if width < 64 {
			width = 64
		}
		out := map[string]any{
			"video_id":       id,
			"start":          sec6(start),
			"end":            sec6(end),
			"bucket_seconds": sampleBucket,
			"resolution":     len(samples),
			"samples":        samples,
			"width":          width,
			"height":         48,
		}
		return peaksResult(out, pngBytes)
	}
}

func findLoudMoments() func(context.Context, *mcpsdk.CallToolRequest, *loudArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(_ context.Context, _ *mcpsdk.CallToolRequest, a *loudArgs) (*mcpsdk.CallToolResult, any, error) {
		id, err := canonicalVideoID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		limit, err := loudLimit(int(a.Limit))
		if err != nil {
			return nil, nil, err
		}
		peaks, bucket, err := loadWaveform(id)
		if err != nil {
			return nil, nil, err
		}
		dur := float64(len(peaks)) * bucket
		start, end := clipRange(float64(a.Start), float64(a.End), dur)
		moments := waveform.LoudMoments(peaks, bucket, start, end, limit)
		if moments == nil {
			moments = []waveform.LoudMoment{}
		}
		return jsonResult(map[string]any{
			"video_id": id,
			"start":    sec6(start),
			"end":      sec6(end),
			"moments":  moments,
		})
	}
}

func snapCut(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *snapCutArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *snapCutArgs) (*mcpsdk.CallToolResult, any, error) {
		id, err := canonicalVideoID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		direction, err := normalizeSnapDirection(a.Direction)
		if err != nil {
			return nil, nil, err
		}
		shift := clampShift(float64(a.MaxShift))
		peaks, bucket, peakErr := loadWaveform(id)
		var gaps []waveform.Gap
		if peakErr == nil {
			gaps = waveform.QuietGaps(peaks, bucket, editorSnapFPS, 0, -1)
		}
		turns, err := speakerTurnMarkers(ctx, dbc, id)
		if err != nil {
			return nil, nil, err
		}
		if peakErr != nil && len(turns) == 0 {
			return nil, nil, peakErr
		}
		from := float64(a.Time)
		useShift := shift
		if a.StopAtCue && direction == "later" {
			cues, err := loadCueStarts(ctx, dbc, id)
			if err != nil {
				return nil, nil, err
			}
			useShift = forwardShiftUntilCue(shift, from, cues)
		}
		to, kind, reason := decideSnap(from, useShift, direction, gaps, turns)
		return jsonResult(map[string]any{
			"video_id":  id,
			"from":      sec6(from),
			"to":        sec6(to),
			"shifted":   math.Abs(to-from) > 1e-6,
			"direction": direction,
			"max_shift": shift,
			"kind":      kind,
			"reason":    reason,
		})
	}
}

func peaksResult(payload map[string]any, png []byte) (*mcpsdk.CallToolResult, any, error) {
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	content := []mcpsdk.Content{&mcpsdk.TextContent{Text: string(raw)}}
	if len(png) > 0 {
		content = append(content, &mcpsdk.ImageContent{MIMEType: "image/png", Data: png})
	}
	return &mcpsdk.CallToolResult{Content: content}, payload, nil
}

func downloadsRoot() string {
	if v := strings.TrimSpace(os.Getenv("REWIND_DOWNLOADS")); v != "" {
		return v
	}
	return "/downloads"
}

func canonicalVideoID(s string) (string, error) {
	id, err := parseUUID(s)
	if err != nil {
		return "", err
	}
	return uuid.UUID(id.Bytes).String(), nil
}

func loadWaveform(videoID string) ([]int16, float64, error) {
	root := downloadsRoot()
	data, err := os.ReadFile(filepath.Join(root, videoID, "waveform", "peaks.i16"))
	if err != nil {
		return nil, 0, fmt.Errorf("waveform peaks are missing for %s", videoID)
	}
	peaks := waveform.DecodeI16LE(data)
	if len(peaks) == 0 {
		return nil, 0, fmt.Errorf("waveform peaks are empty for %s", videoID)
	}
	bucket := waveform.DefaultBucketSeconds
	manifest, err := os.ReadFile(filepath.Join(root, videoID, "waveform", "waveform.json"))
	if err == nil {
		var m struct {
			BucketMS int `json:"bucket_ms"`
		}
		if json.Unmarshal(manifest, &m) == nil && m.BucketMS > 0 {
			bucket = float64(m.BucketMS) / 1000
		}
	}
	return peaks, bucket, nil
}

func speakerTurnMarkers(ctx context.Context, dbc *db.DatabaseConnection, videoID string) ([]waveform.Marker, error) {
	if dbc == nil {
		return nil, nil
	}
	var id pgtype.UUID
	parsed, err := uuid.Parse(videoID)
	if err != nil {
		return nil, fmt.Errorf("invalid uuid")
	}
	id.Bytes = parsed
	id.Valid = true
	row, err := dbc.Queries(ctx).GetSpeakerTurns(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if row == nil || strings.TrimSpace(string(row.Turns)) == "" {
		return nil, nil
	}
	var turns []diarize.Turn
	if err := json.Unmarshal(row.Turns, &turns); err != nil {
		return nil, fmt.Errorf("speaker turns for %s are unreadable", videoID)
	}
	markers := make([]waveform.Marker, 0, len(turns))
	for _, turn := range turns {
		if turn.End <= turn.Start {
			continue
		}
		label := strings.TrimSpace(turn.Speaker)
		if label == "" {
			label = "speaker"
		}
		markers = append(markers, waveform.Marker{Time: turn.End, Kind: "speaker_turn", Detail: "end of " + label})
	}
	return markers, nil
}

func forwardShiftUntilCue(shift, from float64, cues []captions.Cue) float64 {
	next, ok := nextCueStartAfter(cues, from)
	if !ok {
		return shift
	}
	room := next - from
	if room < shift {
		if room < 0 {
			return 0
		}
		return room
	}
	return shift
}

func nextCueStartAfter(cues []captions.Cue, t float64) (float64, bool) {
	best := 0.0
	found := false
	for _, cue := range cues {
		if cue.Start <= t+1e-6 {
			continue
		}
		if !found || cue.Start < best {
			best = cue.Start
			found = true
		}
	}
	return best, found
}

func loadCueStarts(ctx context.Context, dbc *db.DatabaseConnection, videoID string) ([]captions.Cue, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, nil
	}
	parsed, err := uuid.Parse(videoID)
	if err != nil {
		return nil, fmt.Errorf("invalid uuid")
	}
	var id pgtype.UUID
	id.Bytes = parsed
	id.Valid = true
	var raw []byte
	err = func() error {
		v, err := sqlcQueries(dbc).AudioEditLoadCueStartsArgs(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	return decodeTranscriptCues(raw)
}

func decideSnap(time, maxShift float64, direction string, gaps []waveform.Gap, turns []waveform.Marker) (float64, string, string) {
	if _, ok := waveform.GapContaining(gaps, time); ok {
		return time, "silence", "already_in_silence"
	}
	markers := make([]waveform.Marker, 0, len(gaps)+len(turns))
	for _, g := range gaps {
		markers = append(markers, waveform.Marker{Time: g.Center, Kind: "silence", Detail: "quiet gap"})
	}
	markers = append(markers, turns...)
	chosen, ok := waveform.ChooseSnap(time, maxShift, direction, markers)
	if !ok {
		return time, "none", "none_in_reach"
	}
	if chosen.Kind == "speaker_turn" {
		detail := chosen.Detail
		if detail == "" {
			detail = "end of speaker"
		}
		return chosen.Time, "speaker_turn", "speaker_turn: " + detail
	}
	return chosen.Time, "silence", "silence"
}

func normalizeSnapDirection(direction string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case "", "nearest":
		return "nearest", nil
	case "earlier", "backward", "in":
		return "earlier", nil
	case "later", "forward", "out":
		return "later", nil
	default:
		return "", fmt.Errorf("direction must be nearest, earlier, or later")
	}
}

func clampShift(v float64) float64 {
	if v <= 0 {
		return 1
	}
	if v < 0.05 {
		return 0.05
	}
	if v > 30 {
		return 30
	}
	return v
}

func minValleySeconds(ms float64) (float64, error) {
	if ms == 0 {
		return waveform.MinValleySeconds, nil
	}
	if ms < 1 || ms > 60000 {
		return 0, fmt.Errorf("min_ms must be from 1 to 60000")
	}
	return ms / 1000, nil
}

func silenceThreshold(explicit float64) (float64, string, error) {
	if explicit == 0 {
		return -1, "editor", nil
	}
	if explicit < 0 || explicit > 1 {
		return 0, "", fmt.Errorf("threshold must be from 0 to 1")
	}
	return explicit * 32767, "explicit", nil
}

func clipRange(start, end, dur float64) (float64, float64) {
	if end <= start {
		return 0, dur
	}
	if start < 0 {
		start = 0
	}
	if end > dur {
		end = dur
	}
	if end < start {
		return 0, 0
	}
	return start, end
}

func peakResolution(n int) int {
	if n <= 0 {
		return 64
	}
	if n < 8 {
		return 8
	}
	if n > 240 {
		return 240
	}
	return n
}

func loudLimit(n int) (int, error) {
	if n == 0 {
		return 12, nil
	}
	if n < 1 || n > 50 {
		return 0, fmt.Errorf("limit must be from 1 to 50")
	}
	return n, nil
}

func sec6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

func amp3(v float64) float64 { return math.Round(v/32767*1000) / 1000 }

func snapStitchOperations(doc stitch.Document, ops []stitch.Operation, maxShift float64) ([]stitch.Operation, []snapNote, error) {
	maxShift = clampShift(maxShift)
	out := cloneStitchOps(ops)
	cache := map[string]struct {
		gaps []waveform.Gap
		err  error
	}{}
	load := func(videoID string) ([]waveform.Gap, error) {
		if hit, ok := cache[videoID]; ok {
			return hit.gaps, hit.err
		}
		peaks, bucket, err := loadWaveform(videoID)
		var gaps []waveform.Gap
		if err == nil {
			gaps = waveform.QuietGaps(peaks, bucket, editorSnapFPS, 0, -1)
		}
		cache[videoID] = struct {
			gaps []waveform.Gap
			err  error
		}{gaps, err}
		return gaps, err
	}
	notes := []snapNote{}
	for i := range out {
		op := &out[i]
		switch op.Type {
		case "group_range_trim":
			notes = append(notes, snapNote{Operation: i, Type: op.Type, Reason: "group_range_trim is not snapped; trim one segment at a time."})
		case "trim_segment":
			seg := segmentByID(doc, op.TargetID)
			if seg == nil {
				notes = append(notes, snapNote{Operation: i, Type: op.Type, Reason: "segment missing"})
				continue
			}
			if strings.TrimSpace(seg.VideoID) == "" {
				notes = append(notes, snapNote{Operation: i, Type: op.Type, Reason: "no source video"})
				continue
			}
			gaps, err := load(seg.VideoID)
			if err != nil {
				return nil, nil, err
			}
			notes = append(notes, snapTrim(op, *seg, gaps, maxShift, i)...)
		case "insert_segment":
			if op.Segment == nil {
				notes = append(notes, snapNote{Operation: i, Type: op.Type, Reason: "segment missing"})
				continue
			}
			if strings.TrimSpace(op.Segment.VideoID) == "" {
				notes = append(notes, snapNote{Operation: i, Type: op.Type, Reason: "no source video"})
				continue
			}
			gaps, err := load(op.Segment.VideoID)
			if err != nil {
				return nil, nil, err
			}
			notes = append(notes, snapInsert(op, gaps, maxShift, i)...)
		}
	}
	return out, notes, nil
}

func snapTrim(op *stitch.Operation, seg stitch.Segment, gaps []waveform.Gap, maxShift float64, index int) []snapNote {
	inUS := seg.SourceInUS + op.StartUS
	outUS := seg.SourceInUS + op.EndUS
	newIn, newOut, inNote, outNote := snapEdges(seg.VideoID, inUS, outUS, gaps, maxShift, index, op.Type)
	op.StartUS = newIn - seg.SourceInUS
	op.EndUS = newOut - seg.SourceInUS
	return []snapNote{inNote, outNote}
}

func snapInsert(op *stitch.Operation, gaps []waveform.Gap, maxShift float64, index int) []snapNote {
	seg := op.Segment
	inUS := seg.SourceInUS
	outUS := seg.SourceInUS + seg.DurationUS
	newIn, newOut, inNote, outNote := snapEdges(seg.VideoID, inUS, outUS, gaps, maxShift, index, op.Type)
	seg.SourceInUS = newIn
	seg.DurationUS = newOut - newIn
	return []snapNote{inNote, outNote}
}

func snapEdges(videoID string, inUS, outUS int64, gaps []waveform.Gap, maxShift float64, index int, typ string) (int64, int64, snapNote, snapNote) {
	inTime, _, inReason := decideSnap(float64(inUS)/1e6, maxShift, "nearest", gaps, nil)
	outTime, _, outReason := decideSnap(float64(outUS)/1e6, maxShift, "nearest", gaps, nil)
	newIn, newOut, inReason, outReason := placeSnapped(inUS, outUS, inTime, outTime, inReason, outReason)
	return newIn, newOut, edgeNote(index, typ, "in", videoID, inUS, newIn, inReason), edgeNote(index, typ, "out", videoID, outUS, newOut, outReason)
}

func placeSnapped(inUS, outUS int64, inTime, outTime float64, inReason, outReason string) (int64, int64, string, string) {
	newIn, newOut := usecs(inTime), usecs(outTime)
	if newOut > newIn {
		return newIn, newOut, inReason, outReason
	}
	if outUS > usecs(inTime) && usecs(inTime) != inUS {
		return usecs(inTime), outUS, inReason, "snap would collapse the range"
	}
	if usecs(outTime) > inUS && usecs(outTime) != outUS {
		return inUS, usecs(outTime), "snap would collapse the range", outReason
	}
	if usecs(inTime) != inUS {
		inReason = "snap would collapse the range"
	}
	if usecs(outTime) != outUS {
		outReason = "snap would collapse the range"
	}
	return inUS, outUS, inReason, outReason
}

func edgeNote(index int, typ, edge, videoID string, fromUS, toUS int64, reason string) snapNote {
	return snapNote{Operation: index, Type: typ, Edge: edge, VideoID: videoID, From: float64(fromUS) / 1e6, To: float64(toUS) / 1e6, Reason: reason}
}

func usecs(t float64) int64 { return int64(math.Round(t * 1e6)) }

func cloneStitchOps(ops []stitch.Operation) []stitch.Operation {
	out := make([]stitch.Operation, len(ops))
	for i, op := range ops {
		out[i] = op
		if op.Segment != nil {
			seg := *op.Segment
			out[i].Segment = &seg
		}
	}
	return out
}

func segmentByID(doc stitch.Document, id string) *stitch.Segment {
	for i := range doc.Segments {
		if doc.Segments[i].ID == id {
			return &doc.Segments[i]
		}
	}
	return nil
}
