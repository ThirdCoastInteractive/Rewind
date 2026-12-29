package mcp

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/censor"
)

type checkTranscriptQualityArgs struct {
	VideoID string `json:"video_id,omitempty" jsonschema:"Optional archived video UUID. Omit to list flagged transcripts only."`
}

type transcriptQualityRow struct {
	VideoID string `json:"video_id"`
	Lang    string `json:"lang"`
	transcription.Quality
	InvalidWords int `json:"invalid_words"`
}

func registerTranscriptQualityTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "check_transcript_quality",
		Description: "Read caption quality for the preferred transcript, ignoring YouTube auto-caption tracks. cue_count, tiny_cue_pct, speaker_pct, coverage_pct, source, flag, and invalid_words. invalid_words counts tokens that fail word-time checks against their cue. flag is caption_slivers when more than half the cues are under 50ms, low_coverage when coverage is under 90%, otherwise ok. A video_id returns that video even when ok. No video_id returns only flagged rows, at most 200. Read-only.",
	}, checkTranscriptQuality(dbc))
}

func checkTranscriptQuality(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *checkTranscriptQualityArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *checkTranscriptQualityArgs) (*mcpsdk.CallToolResult, any, error) {
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		var videoID pgtype.UUID
		if in != nil && in.VideoID != "" {
			id, err := parseUUID(in.VideoID)
			if err != nil {
				return nil, nil, err
			}
			videoID = id
		}
		rows, truncated, err := queryTranscriptQuality(ctx, dbc, videoID)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"videos": rows, "truncated": truncated})
	}
}

func queryTranscriptQuality(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) ([]transcriptQualityRow, bool, error) {
	var arg any
	if videoID.Valid {
		arg = videoID
	}
	rows, err := sqlcQueries(dbc).TranscriptQualityQueryTranscriptQualityArgs(ctx, arg)
	if err != nil {
		return nil, false, err
	}
	out := make([]transcriptQualityRow, 0)
	truncated := false
	for _, sqlcRow := range rows {
		var video, lang, source string
		var cues, coverage []byte
		var duration float64
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&video, sqlcRow.TVideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&lang, sqlcRow.TLang); err != nil {
				return err
			}
			if err := sqlcAssign(&source, sqlcRow.Source); err != nil {
				return err
			}
			if err := sqlcAssign(&cues, sqlcRow.Cues); err != nil {
				return err
			}
			if err := sqlcAssign(&coverage, sqlcRow.Coverage); err != nil {
				return err
			}
			if err := sqlcAssign(&duration, sqlcRow.DurationSeconds); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, false, err
		}
		quality := transcription.MeasureQuality(cues, coverage, duration, source)
		invalid := countInvalidTranscriptWords(cues)
		if !videoID.Valid && quality.Flag == "ok" {
			continue
		}
		if !videoID.Valid && len(out) >= 200 {
			truncated = true
			break
		}
		out = append(out, transcriptQualityRow{VideoID: video, Lang: lang, Quality: quality, InvalidWords: invalid})
	}
	if err != nil {
		return nil, false, err
	}
	return out, truncated, nil
}

// countInvalidTranscriptWords counts tokens that fail censor.WordValid against their cue.
func countInvalidTranscriptWords(raw []byte) int {
	cues, err := censor.LoadRich(raw)
	if err != nil || len(cues) == 0 {
		return 0
	}
	n := 0
	for _, cue := range cues {
		for _, word := range cue.Words {
			if !censor.WordValid(word, cue.Start, cue.End) {
				n++
			}
		}
	}
	return n
}
