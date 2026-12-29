package mcp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/voicematch"
	"thirdcoast.systems/rewind/pkg/captions"
)

const (
	speakerReelMinSeconds = voicematch.SpeakerReelMinSeconds
	speakerReelMaxSeconds = voicematch.SpeakerReelMaxSeconds
	speakerReelGapSeconds = voicematch.SpeakerReelGapSeconds
	speakerReelDefaultMax = voicematch.SpeakerReelDefaultMax
)

var (
	errNoSpeakerTurns  = errors.New("no speaker turns")
	errSpeakerNotFound = errors.New("speaker not found")
)

// registerSpeakerReelTools registers the read-only get_speaker_reel tool.
// The parent wires it into NewServer. Leave it off the live allowlist.
func registerSpeakerReelTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_speaker_reel",
		Description: "Pick a read-only reel of spoken snippets for one speaker on one video. Turns shorter than 3 seconds are skipped. A longer turn contributes its first 8 seconds. Snippets are chosen longest-first, kept at least 0.5 seconds apart, and returned in time order. max_snippets defaults to 10 and is capped at 10. Does not write, render audio, or enqueue a job.",
	}, getSpeakerReel(dbc))
}

type speakerReelArgs struct {
	VideoID     string  `json:"video_id" jsonschema:"Video UUID"`
	SpeakerID   string  `json:"speaker_id" jsonschema:"Speaker label. Matched case-insensitively."`
	MaxSnippets jsnum.I `json:"max_snippets,omitempty" jsonschema:"How many snippets to return. Default 10. Cap 10. Values below 1 use the default."`
}

type speakerReelSnippet struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

func getSpeakerReel(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *speakerReelArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *speakerReelArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		speakerID := strings.TrimSpace(args.SpeakerID)
		if speakerID == "" {
			return nil, nil, fmt.Errorf("speaker_id is required")
		}
		if err = requireSpeakerDB(dbc); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		if err = requireWorkspaceVideo(ctx, q, id); err != nil {
			return nil, nil, err
		}
		video, err := q.GetVideoByID(ctx, id)
		if isNoRows(err) || (err == nil && video == nil) {
			return nil, nil, errNotFound
		}
		if err != nil {
			return nil, nil, err
		}
		row, err := q.GetSpeakerTurns(ctx, id)
		if isNoRows(err) || (err == nil && row == nil) {
			return nil, nil, errNoSpeakerTurns
		}
		if err != nil {
			return nil, nil, err
		}
		turns, err := speakerReelTurns(row.Turns)
		if err != nil {
			return nil, nil, err
		}
		if !speakerReelHasSpeaker(turns, speakerID) {
			return nil, nil, errSpeakerNotFound
		}
		cues, err := speakerReelCues(ctx, q, id)
		if err != nil {
			return nil, nil, err
		}
		snippets := pickSpeakerReel(turns, speakerID, int(args.MaxSnippets), cues)
		return jsonResult(map[string]any{
			"video_id":   uuidString(id),
			"speaker_id": speakerID,
			"snippets":   snippets,
		})
	}
}

func speakerReelTurns(raw []byte) ([]analysistimeline.Turn, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return nil, errNoSpeakerTurns
	}
	turns, ok := decodeSpeakerTurnList(raw)
	if !ok {
		return nil, fmt.Errorf("invalid speaker turns")
	}
	if len(turns) == 0 {
		return nil, errNoSpeakerTurns
	}
	return turns, nil
}

func speakerReelHasSpeaker(turns []analysistimeline.Turn, speakerID string) bool {
	want := speakerReelLabel(speakerID)
	for _, turn := range turns {
		if speakerReelLabel(turn.Speaker) == want {
			return true
		}
	}
	return false
}

// speakerReelCues reads transcript cues for snippet text. A missing or unreadable
// transcript leaves text empty. It does not write.
func speakerReelCues(ctx context.Context, q *db.Queries, id pgtype.UUID) ([]captions.Cue, error) {
	if q == nil {
		return nil, nil
	}
	row, err := q.GetVideoTranscript(ctx, id)
	if isNoRows(err) || (err == nil && (row == nil || len(row.Cues) == 0)) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cues, err := decodeTranscriptCues(row.Cues)
	if err != nil {
		return nil, nil
	}
	return cues, nil
}

// pickSpeakerReel selects snippets for one speaker. Selection is longest-first.
// The returned snippets are in time order.
func pickSpeakerReel(turns []analysistimeline.Turn, speakerID string, maxSnippets int, cues []captions.Cue) []speakerReelSnippet {
	shared := voicematch.PickSpeakerReel(turns, speakerID, maxSnippets, cues)
	out := make([]speakerReelSnippet, 0, len(shared))
	for _, item := range shared {
		out = append(out, speakerReelSnippet{Start: item.Start, End: item.End, Text: item.Text})
	}
	return out
}
func speakerReelLimit(maxSnippets int) int {
	if maxSnippets < 1 || maxSnippets > speakerReelDefaultMax {
		return speakerReelDefaultMax
	}
	return maxSnippets
}

func speakerReelLabel(speaker string) string {
	return strings.ToLower(strings.TrimSpace(speaker))
}

func speakerReelCandidate(turn analysistimeline.Turn, cues []captions.Cue) (speakerReelSnippet, bool) {
	if math.IsNaN(turn.Start) || math.IsNaN(turn.End) || math.IsInf(turn.Start, 0) || math.IsInf(turn.End, 0) {
		return speakerReelSnippet{}, false
	}
	duration := turn.End - turn.Start
	if duration < speakerReelMinSeconds {
		return speakerReelSnippet{}, false
	}
	end := turn.End
	if duration > speakerReelMaxSeconds {
		end = turn.Start + speakerReelMaxSeconds
	}
	return speakerReelSnippet{Start: turn.Start, End: end, Text: speakerReelText(cues, turn.Start, end)}, true
}

func speakerReelText(cues []captions.Cue, start, end float64) string {
	if len(cues) == 0 || end <= start {
		return ""
	}
	mid := (start + end) / 2
	for _, cue := range cues {
		if math.IsNaN(cue.Start) || math.IsNaN(cue.End) || cue.End < cue.Start {
			continue
		}
		if mid < cue.Start || mid > cue.End {
			continue
		}
		return strings.TrimSpace(cue.Text)
	}
	return ""
}

// speakerReelConflicts reports overlap or a gap of 0.5s or less.
// A start that falls within 0.5s of a chosen snippet is a conflict.
func speakerReelConflicts(candidate speakerReelSnippet, chosen []speakerReelSnippet) bool {
	for _, have := range chosen {
		if speakerReelTooClose(candidate, have) {
			return true
		}
	}
	return false
}

func speakerReelTooClose(a, b speakerReelSnippet) bool {
	if a.End <= b.Start {
		return b.Start-a.End <= speakerReelGapSeconds
	}
	if b.End <= a.Start {
		return a.Start-b.End <= speakerReelGapSeconds
	}
	return true
}
