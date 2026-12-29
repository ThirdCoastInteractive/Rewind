package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/showseg"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/youtube"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

const (
	teaserMaxSeconds        = 180.0
	teaserLongMaxSeconds    = 1800.0
	teaserSegmentMaxSeconds = 900.0
	teaserTotalMaxSeconds   = 3600.0
	lolcowWarnSeconds       = 600.0
)

type teaserSuggestArgs struct {
	VideoID        string     `json:"video_id,omitempty"`
	ChannelID      string     `json:"channel_id,omitempty"`
	CreatorID      string     `json:"creator_id,omitempty"`
	Query          string     `json:"query,omitempty"`
	Queries        []string   `json:"queries,omitempty"`
	QueryGroups    [][]string `json:"query_groups,omitempty"`
	Limit          int32      `json:"limit,omitempty"`
	MaxDuration    jsnum.F    `json:"max_duration_seconds,omitempty"`
	ContextSeconds float64    `json:"context_seconds,omitempty"`
	Offset         int32      `json:"offset,omitempty"`
	PassageOffset  int        `json:"passage_offset,omitempty"`
}

type teaserRange struct {
	ClaimID         string               `json:"claim_id,omitempty" jsonschema:"Required when using a range reserved with claim_range."`
	VideoID         string               `json:"video_id"`
	Start           jsnum.F              `json:"start"`
	End             jsnum.F              `json:"end"`
	Title           string               `json:"title,omitempty"`
	Layout          *stitch.TeaserLayout `json:"layout,omitempty"`
	SourceProjectID string               `json:"source_project_id,omitempty"`
	ParentProjectID string               `json:"parent_project_id,omitempty"`
}

type createTeaserArgs struct {
	Title           string               `json:"title,omitempty"`
	OperationKey    string               `json:"operation_key,omitempty"`
	IdempotencyKey  string               `json:"idempotency_key,omitempty"`
	Width           int                  `json:"width,omitempty"`
	Height          int                  `json:"height,omitempty"`
	Segments        []teaserRange        `json:"segments,omitempty"`
	SourceRanges    []teaserRange        `json:"source_ranges,omitempty"`
	Layout          *stitch.TeaserLayout `json:"layout,omitempty"`
	AllowLong       bool                 `json:"allow_long,omitempty"`
	Bottom          string               `json:"bottom,omitempty"`
	MinShotS        jsnum.F              `json:"min_shot_s,omitempty"`
	ParentProjectID string               `json:"parent_project_id,omitempty"`
	SourceProjectID string               `json:"source_project_id,omitempty"`
}

type setTeaserLayoutArgs struct {
	ProjectID        string              `json:"project_id"`
	ExpectedRevision *int64              `json:"expected_revision"`
	OperationKey     string              `json:"operation_key"`
	TargetID         string              `json:"target_id,omitempty"`
	SegmentID        string              `json:"segment_id,omitempty"`
	Layout           stitch.TeaserLayout `json:"layout,omitempty"`
	Mode             string              `json:"mode,omitempty"`
	Crops            []stitch.TeaserCrop `json:"crops,omitempty"`
	Width            int                 `json:"width,omitempty"`
	Height           int                 `json:"height,omitempty"`
}

type checkTeaserArgs struct {
	ProjectID    string `json:"project_id"`
	SafeZone     bool   `json:"safe_zone,omitempty" jsonschema:"Read-only geometry check. A hit is a safe_zone issue and checks.safe_zone failed. It does not mark structure failed. Stored face observations are used when they already map onto the 1080x1920 canvas; otherwise faces stay unchecked. Does not decode frames or run the face detector."`
	VerifyVisual bool   `json:"verify_visual,omitempty" jsonschema:"Read stored face observations for every layout span. Does not decode frames or run the face detector. A sample with no stored face observation within 2.5 seconds stays unchecked. That is missing evidence, not a framing failure. A face outside the crop is a framing failure. A pass means indexed source-frame boxes fall inside the crop. It does not identify the speaker or prove the encoded picture. Export again repeats this stored check and does not create observations. Does not edit the project or queue work."`
}

// registerTeaserTools registers short-form search, creation, layout, and QA tools.
// The server owns registration order; this function intentionally does not edit server.go.
func registerTeaserTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_shortform_workflow", Description: "Get the clipping guide, any matching show format, and tools for making a portrait clip."}, workflowPolicy(dbc, shortformWorkflow))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "suggest_teasers", Description: "Find bounded short-form teaser candidates from indexed transcript evidence. Results include spoken ranges, evidence, and reasons; the search is not exhaustive."}, suggestTeasers(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "create_teaser", Description: "Create an owned editable canonical Stitch teaser from selected source ranges. The operation key makes retries safe and does not render media. Each segment is capped at 900 seconds and the total at 3600 seconds; a longer range is rejected and the error names that limit. allow_long does not raise either cap. two_speakers split accepts A/B percentages that sum to 100 with A from 20 to 80, or shorthand A (for example 35/65, 40/60, or 50). split cam_top_pip sizes the top pane to fit crop 1 at the 1080-pixel canvas width using the original source dimensions. bottom active_speaker with layout two_speakers or screen_hosts builds follow_speakers shots when each speaker has a named crop. Missing speaker turns or named crops reject active_speaker creation instead of silently keeping a static shot. When layout is omitted, a confident face-verified saved source layout is required; no blurred fallback is created. Saved crops still require selected-scene validation before publication. Optional parent_project_id links the teaser to a source stitch project and does not run alignment. When it is omitted, the parent is source_project_id on the request, or the source project named on the segments when every segment agrees. No source leaves the parent unset. A parent that cannot be stored yet is logged and does not fail creation. The same source ranges return existing_work and open_project. An alternate cut returns overlap_needs_override and stop. A short inside one long-form is allowed. retryable false is final."}, createTeaser(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_teaser_layout", Description: "Apply a revisioned teaser canvas or segment layout using normalized crops. two_speakers split accepts A/B percentages that sum to 100 with A from 20 to 80, or shorthand A. split cam_top_pip sizes the top pane to fit crop 1 at the 1080-pixel canvas width using the original source dimensions. Requires an expected revision and operation key."}, setTeaserLayout(dbc))
	registerStackLayoutTool(srv, dbc)
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "check_teaser", Description: "Check owned teaser structure, timing, caption presence, and source media readiness. Structural checks do not claim visual or audio analysis. A portrait canvas may run to 1800 seconds; a landscape teaser over 180 seconds is still an error. A lolcow moment over 10 minutes is a warning. A two_speakers or screen_hosts segment that keeps one bottom crop for more than 3 seconds while more than one saved speaker is talking is a warning. Reports an error when a segment has no supported playable source URL; it does not inspect preview files or render jobs. safe_zone is read-only geometry. A hit is reported as its own safe_zone issue and does not mark structure failed. It uses stored face observations when they already map onto the 1080x1920 canvas. verify_visual reads stored face observations for every layout span and does not decode frames or run the face detector. A missing observation within 2.5 seconds stays unchecked and is not a framing failure. A face outside the crop is a framing failure: change the layout, then export. Export again does not create observations. A pass means indexed source-frame boxes fall inside the crop. It does not identify the speaker or prove the encoded picture. checks separates structure, safe zone, visual coverage, rendered audio, layout, and editorial evidence as passed/failed/unchecked. readiness passes on structure, layout, and rendered censor audio. Visual coverage, safe zone, and editorial evidence stay visible and do not change readiness or block publication. Legacy ok describes geometry only."}, checkTeaser(dbc))
}

const shortformWorkflow = watchFlagGuidance + `Use suggest_teasers or the editor's selection, then get_transcript for the setup and payoff. Use create_teaser for the portrait cut and get_source_layout for the camera arrangement. The guide covers framing, covers, and review responses.`

func suggestTeasers(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *teaserSuggestArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *teaserSuggestArgs) (*mcpsdk.CallToolResult, any, error) {
		if strings.TrimSpace(a.Query) == "" && len(a.Queries) == 0 && len(a.QueryGroups) == 0 && strings.TrimSpace(a.VideoID) == "" && strings.TrimSpace(a.ChannelID) == "" && strings.TrimSpace(a.CreatorID) == "" {
			return nil, nil, fmt.Errorf("provide a topic query or video_id, channel_id, or creator_id scope")
		}
		if a.Limit <= 0 || a.Limit > 25 {
			a.Limit = 10
		}
		maxDuration := float64(a.MaxDuration)
		if maxDuration <= 0 {
			maxDuration = 60
		}
		if maxDuration > teaserMaxSeconds {
			return nil, nil, fmt.Errorf("max_duration_seconds must be at most %.0f", teaserMaxSeconds)
		}
		if strings.TrimSpace(a.Query) == "" && len(a.Queries) == 0 && len(a.QueryGroups) == 0 {
			if shorts, err := suggestTeasersFromWindows(ctx, dbc, a.VideoID, maxDuration, a.Limit, a.Offset); err != nil {
				return nil, nil, err
			} else if len(shorts) > 0 {
				return jsonResult(map[string]any{"candidates": shorts, "suggestions": shorts, "returned_match_count": len(shorts), "next_offset": a.Offset + int32(len(shorts)), "next_passage_offset": 0, "has_more_candidates": len(shorts) == int(a.Limit), "max_duration_seconds": maxDuration, "coverage": "Short suggestions from the current generation of context windows."})
			}
			return scopeOnlyTeasers(ctx, dbc, a, maxDuration)
		}
		result, _, err := searchTranscriptPage(dbc, true)(ctx, nil, &transcriptSearchV2Args{VideoID: a.VideoID, ChannelID: a.ChannelID, CreatorID: a.CreatorID, Query: a.Query, Queries: a.Queries, QueryGroups: a.QueryGroups, Limit: a.Limit, ContextSeconds: a.ContextSeconds, Offset: a.Offset, PassageOffset: a.PassageOffset})
		if err != nil {
			return nil, nil, err
		}
		var envelope struct {
			Passages          []map[string]any `json:"passages"`
			NextOffset        int32            `json:"next_offset"`
			NextPassageOffset int              `json:"next_passage_offset"`
			HasMore           bool             `json:"has_more_candidates"`
		}
		if len(result.Content) == 0 {
			return nil, nil, fmt.Errorf("candidate search returned no result")
		}
		text, ok := result.Content[0].(*mcpsdk.TextContent)
		if !ok || json.Unmarshal([]byte(text.Text), &envelope) != nil {
			return nil, nil, fmt.Errorf("candidate search returned malformed result")
		}
		out := make([]map[string]any, 0, len(envelope.Passages))
		for _, p := range envelope.Passages {
			segment, ok := p["segment"].(map[string]any)
			if !ok {
				continue
			}
			start, sok := numberField(segment, "start")
			end, eok := numberField(segment, "end")
			if !sok || !eok || !positiveTeaserSpan(start, end) || end-start > maxDuration {
				continue
			}
			p["reason"] = "indexed transcript evidence supports a spoken beat; verify relevance and speaker attribution before creating"
			out = append(out, p)
		}
		return jsonResult(map[string]any{"candidates": out, "suggestions": out, "returned_match_count": len(out), "next_offset": envelope.NextOffset, "next_passage_offset": envelope.NextPassageOffset, "has_more_candidates": envelope.HasMore, "max_duration_seconds": maxDuration, "coverage": "available indexed transcripts only; missing or partial transcripts limit recall"})
	}
}

// scopeOnlyTeasers selects a few deterministic transcript beats when an agent
// names an episode or scope but does not provide a topic. It exposes the
// actual cue text and labels the heuristic so it is never mistaken for an
// editorial or visual ranking.
func suggestTeasersFromWindows(ctx context.Context, dbc *db.DatabaseConnection, videoID string, maxDuration float64, limit, offset int32) ([]map[string]any, error) {
	if dbc == nil || strings.TrimSpace(videoID) == "" {
		return nil, nil
	}
	id, err := parseUUID(videoID)
	if err != nil {
		return nil, err
	}
	rows, err := dbc.Queries(ctx).ListContextWindowsForVideo(ctx, &db.ListContextWindowsForVideoParams{VideoID: id})
	if err != nil {
		return nil, err
	}
	cues, err := loadTeaserTranscriptCues(ctx, dbc, id)
	if err != nil {
		return nil, err
	}
	sounds, err := loadShowSounds(ctx, dbc, id)
	if err != nil {
		return nil, err
	}
	labels := showseg.LabelRanges(cues, sounds)
	var all []map[string]any
	for _, w := range nestContextWindows(rows, labels) {
		for _, sh := range w.Shorts {
			if sh.ListContextWindowsForVideoRow == nil || sh.ContentKind == "ad_read" {
				continue
			}
			if positiveTeaserSpan(sh.StartTs, sh.EndTs) && sh.EndTs-sh.StartTs > maxDuration {
				continue
			}
			if c := teaserCandidateFromShort(w, sh.ListContextWindowsForVideoRow, cues); c != nil {
				all = append(all, c)
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		av, bv := a["judgment_current"].(bool), b["judgment_current"].(bool)
		if av != bv {
			return av
		}
		if av {
			return a["judgment_rank"].(float64) > b["judgment_rank"].(float64)
		}
		return false
	})
	if offset < 0 {
		offset = 0
	}
	if int(offset) >= len(all) {
		return nil, nil
	}
	end := int(offset) + int(limit)
	if limit <= 0 || end > len(all) {
		end = len(all)
	}
	return all[int(offset):end], nil
}

func loadTeaserTranscriptCues(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) ([]captions.Cue, error) {
	row, err := dbc.Queries(ctx).GetVideoTranscript(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if row == nil || len(row.Cues) == 0 {
		return nil, nil
	}
	return decodeTranscriptCues(row.Cues)
}

func teaserCandidateFromShort(parent nestedContextWindow, sh *db.ListContextWindowsForVideoRow, cues []captions.Cue) map[string]any {
	vid := uuidString(sh.VideoID)
	evidence := strings.TrimSpace(sh.Hook)
	if evidence == "" {
		evidence = strings.TrimSpace(sh.Summary)
	}
	if evidence == "" {
		evidence = strings.TrimSpace(sh.Title)
	}
	parentTitle := ""
	if parent.ListContextWindowsForVideoRow != nil {
		parentTitle = parent.Title
	}
	title := strings.TrimSpace(sh.Title)
	if parentTitle != "" && title != "" {
		title = parentTitle + " · " + title
	}
	timestamp, start, end := sh.StartTs, sh.StartTs, sh.EndTs
	boundsSource := "context_window"
	if ts, cueStart, cueEnd, ok := alignTeaserToCue(cues, evidence, sh.StartTs, sh.EndTs); ok && positiveTeaserSpan(cueStart, cueEnd) {
		// A hook locates evidence; it is not the complete editorial beat.
		if ts >= start && ts < end {
			timestamp = ts
		}
		if !positiveTeaserSpan(start, end) {
			timestamp, start, end = ts, cueStart, cueEnd
			boundsSource = "transcript_cue"
		}
	}
	if !positiveTeaserSpan(start, end) {
		return nil
	}
	return map[string]any{
		"video_id":          vid,
		"title":             title,
		"timestamp":         timestamp,
		"window_start":      sh.StartTs,
		"window_end":        sh.EndTs,
		"bounds_source":     boundsSource,
		"evidence_stale":    sh.EvidenceStale,
		"judgment_current":  !sh.EvidenceStale && sh.ClipJudgmentStatus == "succeeded",
		"judgment_status":   sh.ClipJudgmentStatus,
		"judgment_rank":     sh.ClipJudgmentRank,
		"judgments":         json.RawMessage(sh.ClipJudgmentJudgments),
		"evidence":          evidence,
		"hook_excerpt":      strings.TrimSpace(sh.Hook),
		"kind":              "short",
		"parent_window_id":  uuidString(parent.ID),
		"context_window_id": uuidString(sh.ID),
		"segment":           planSegmentInput{VideoID: vid, Start: start, End: end, ContextWindowID: uuidString(sh.ID), MatchEvidence: map[string]any{"text": evidence, "timestamp": timestamp, "kind": "short"}},
		"reason":            "The suggested range marks a moment within the parent chapter.",
		"web_path":          fmt.Sprintf("/videos/%s?t=%.3f", vid, timestamp),
	}
}

func scopeOnlyTeasers(ctx context.Context, dbc *db.DatabaseConnection, a *teaserSuggestArgs, maxDuration float64) (*mcpsdk.CallToolResult, any, error) {
	if dbc == nil {
		return nil, nil, fmt.Errorf("a database is required for scope-only transcript suggestions")
	}
	videoID, err := optionalUUID(a.VideoID)
	if err != nil {
		return nil, nil, err
	}
	channelID, err := optionalUUID(a.ChannelID)
	if err != nil {
		return nil, nil, err
	}
	creatorID, err := optionalUUID(a.CreatorID)
	if err != nil {
		return nil, nil, err
	}
	tenant, scoped, err := workspaceTenant(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !scoped {
		tenant = pgtype.UUID{}
	}
	rows, err := sqlcQueries(dbc).TeaserScopeOnlyTeasersArgs(ctx, videoID, channelID, creatorID, a.Limit, a.Offset, tenant)
	if err != nil {
		return nil, nil, err
	}
	type scopeRow struct {
		videoID                      pgtype.UUID
		title, uploader, media, lang string
		duration                     *float64
		cues                         []byte
	}
	var sourceRows []scopeRow
	for _, sqlcRow := range rows {
		var r scopeRow
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&r.videoID, sqlcRow.VideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&r.title, sqlcRow.Title); err != nil {
				return err
			}
			if err := sqlcAssign(&r.uploader, sqlcRow.Uploader); err != nil {
				return err
			}
			if err := sqlcAssign(&r.media, sqlcRow.Media); err != nil {
				return err
			}
			if err := sqlcAssign(&r.duration, sqlcRow.DurationSeconds); err != nil {
				return err
			}
			if err := sqlcAssign(&r.lang, sqlcRow.VtLang); err != nil {
				return err
			}
			if err := sqlcAssign(&r.cues, sqlcRow.Cues); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, nil, err
		}
		sourceRows = append(sourceRows, r)
	}
	if err != nil {
		return nil, nil, err
	}
	out := make([]map[string]any, 0, a.Limit)
	nextOffset := a.Offset
	nextPassageOffset := 0
	stopped := false
	passageOffset := a.PassageOffset
	for rowIndex, row := range sourceRows {
		if len(out) >= int(a.Limit) {
			stopped = true
			nextOffset = a.Offset + int32(rowIndex)
			nextPassageOffset = 0
			break
		}
		cues, err := decodeTranscriptCues(row.cues)
		if err != nil {
			return nil, nil, fmt.Errorf("video %s transcript: %w", uuidString(row.videoID), err)
		}
		if len(cues) == 0 {
			continue
		}
		indices := scopeBeatIndices(cues)
		for candidateIndex, i := range indices {
			if len(out) >= int(a.Limit) {
				stopped = true
				nextOffset = a.Offset + int32(rowIndex)
				nextPassageOffset = candidateIndex
				break
			}
			if passageOffset > 0 {
				passageOffset--
				continue
			}
			cue := cues[i]
			if strings.TrimSpace(cue.Text) == "" || cue.End <= cue.Start {
				continue
			}
			start, boundedEnd := scopeBeatBounds(cues, i, maxDuration)
			if row.duration != nil && *row.duration > 0 && boundedEnd > *row.duration {
				boundedEnd = *row.duration
			}
			if !positiveTeaserSpan(start, boundedEnd) {
				continue
			}
			evidence := strings.TrimSpace(cue.Text)
			segment := planSegmentInput{VideoID: uuidString(row.videoID), Start: start, End: boundedEnd, MatchEvidence: map[string]any{"text": evidence, "timestamp": cue.Start, "language": row.lang}}
			setup, payoff := "", ""
			if i > 0 {
				setup = strings.TrimSpace(cues[i-1].Text)
			}
			if i+1 < len(cues) {
				payoff = strings.TrimSpace(cues[i+1].Text)
			}
			out = append(out, map[string]any{"video_id": segment.VideoID, "title": row.title, "uploader": row.uploader, "language": row.lang, "timestamp": cue.Start, "evidence": evidence, "context": strings.TrimSpace(strings.Join([]string{setup, evidence, payoff}, " ")), "hook_excerpt": evidence, "setup_excerpt": setup, "setup_context_only": setup != "", "payoff_excerpt": payoff, "payoff_context_only": payoff != "", "segment": segment, "media_status": map[bool]string{true: "catalog-only", false: "playable"}[row.media == "metadata"], "sampled": true, "reason": "scope-only deterministic hook/setup/payoff transcript heuristic; no topic, visual, or audio ranking was requested", "web_path": fmt.Sprintf("/videos/%s?t=%.3f", segment.VideoID, cue.Start)})
		}
		if stopped {
			break
		}
		nextOffset = a.Offset + int32(rowIndex+1)
	}
	return jsonResult(map[string]any{"candidates": out, "suggestions": out, "returned_match_count": len(out), "next_offset": nextOffset, "next_passage_offset": nextPassageOffset, "has_more_candidates": stopped || nextOffset < a.Offset+int32(len(sourceRows)) || len(sourceRows) == int(a.Limit), "max_duration_seconds": maxDuration, "coverage": "available indexed transcripts only; scope-only beats are a deterministic heuristic, not a relevance ranking"})
}

func scopeBeatIndices(cues []captions.Cue) []int {
	if len(cues) == 0 {
		return nil
	}
	indices := []int{0, len(cues) / 3, (2 * len(cues)) / 3}
	out := make([]int, 0, len(indices))
	seen := map[int]bool{}
	for _, i := range indices {
		if i >= 0 && i < len(cues) && !seen[i] {
			seen[i] = true
			out = append(out, i)
		}
	}
	return out
}

func scopeBeatBounds(cues []captions.Cue, index int, maxDuration float64) (float64, float64) {
	start, end := cues[index].Start, cues[index].End
	if end <= start || end-start > maxDuration {
		return start, start
	}
	for i := index + 1; i < len(cues); i++ {
		if cues[i].End <= cues[i].Start || cues[i].Start-end > 1 || cues[i].End-start > maxDuration {
			break
		}
		end = cues[i].End
	}
	return start, end
}

func createTeaser(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *createTeaserArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *createTeaserArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		key := strings.TrimSpace(a.OperationKey)
		if key == "" {
			key = strings.TrimSpace(a.IdempotencyKey)
		}
		if key == "" {
			return nil, nil, fmt.Errorf("operation_key is required")
		}
		bottom := strings.TrimSpace(a.Bottom)
		if bottom != "" && bottom != "active_speaker" {
			return nil, nil, fmt.Errorf("bottom must be active_speaker")
		}
		minShot := float64(a.MinShotS)
		if minShot < 0 {
			return nil, nil, fmt.Errorf("min_shot_s must be positive")
		}
		ranges := a.Segments
		if len(ranges) == 0 {
			ranges = a.SourceRanges
		}
		if len(ranges) == 0 || len(ranges) > 100 {
			return nil, nil, fmt.Errorf("segments must contain 1-100 items")
		}
		var total float64
		for i, r := range ranges {
			next, err := teaserCreateSpan(i+1, float64(r.Start), float64(r.End), total)
			if err != nil {
				return nil, nil, err
			}
			total = next
		}
		parent, explicit, err := teaserParentProject(a, ranges)
		if err != nil {
			return nil, nil, err
		}
		total = 0
		segments := make([]stitch.Segment, 0, len(ranges))
		var speakerReports []map[string]any
		for i, r := range ranges {
			start, end := float64(r.Start), float64(r.End)
			if _, err := parseUUID(r.VideoID); err != nil {
				return nil, nil, fmt.Errorf("segment %d: %w", i+1, err)
			}
			next, err := teaserCreateSpan(i+1, start, end, total)
			if err != nil {
				return nil, nil, err
			}
			total = next
			seg := stitch.Segment{ID: fmt.Sprintf("teaser-segment-%d", i+1), Type: "video", VideoID: r.VideoID, StartUS: stitch.SourceTimeUS(total - (end - start)), SourceInUS: stitch.SourceTimeUS(start), DurationUS: stitch.SourceTimeUS(end) - stitch.SourceTimeUS(start), Text: strings.TrimSpace(r.Title)}
			layout := a.Layout
			if r.Layout != nil {
				layout = r.Layout
			}
			if layout == nil {
				id, _ := parseUUID(r.VideoID)
				saved, ok, err := confidentSourceLayout(ctx, dbc, id)
				if err != nil {
					return nil, nil, err
				}
				if !ok {
					return nil, nil, fmt.Errorf("segment %d has no confident saved layout; call suggest_stack_layout for this scene and pass the returned layout", i+1)
				}
				layout = &saved
			}
			if err := layout.Validate(); err != nil {
				return nil, nil, fmt.Errorf("segment %d layout: %w", i+1, err)
			}
			layoutCopy := *layout
			layoutCopy.Crops = append([]stitch.TeaserCrop(nil), layout.Crops...)
			seg.Layout = &layoutCopy
			if bottom == "active_speaker" {
				if layoutCopy.Mode != stitch.TeaserLayoutTwoSpeakers && layoutCopy.Mode != stitch.TeaserLayoutScreenHosts {
					return nil, nil, fmt.Errorf("segment %d: bottom active_speaker needs layout mode two_speakers or screen_hosts", i+1)
				}
				report, err := attachActiveSpeaker(ctx, dbc, &seg, &layoutCopy, minShot)
				if err != nil {
					return nil, nil, fmt.Errorf("segment %d: %w", i+1, err)
				}
				if err := requireActiveSpeakerApplied(report); err != nil {
					return nil, nil, fmt.Errorf("segment %d: %w", i+1, err)
				}
				report["segment_id"] = seg.ID
				speakerReports = append(speakerReports, report)
			}
			segments = append(segments, seg)
		}
		claims := make(map[string]string)
		for i, r := range ranges {
			claims[segments[i].ID] = r.ClaimID
		}
		result, err := stitch.NewStore(dbc).CreateTeaser(ctx, stitch.TeaserCreateInput{Owner: tok.UserID, ClaimIDs: claims, TokenID: tok.ID, OperationKey: key, Title: a.Title, Width: a.Width, Height: a.Height, Segments: segments, Actor: stitch.Actor{Kind: "agent", ID: ActorFrom(ctx).ID, Name: clippingAgent(ctx)}})
		if err != nil {
			if refusal, data, callErr, ok := stitchToolRefusal(err); ok {
				return refusal, data, callErr
			}
			return nil, nil, err
		}
		out := map[string]any{"project_id": uuidString(result.Snapshot.ID), "revision": result.Snapshot.Revision, "title": result.Snapshot.Document.Title, "width": result.Snapshot.Document.Width, "height": result.Snapshot.Document.Height, "status": "editable", "created": result.Created, "operation_key": key, "web_path": "/stitch/" + uuidString(result.Snapshot.ID), "document": result.Snapshot.Document}
		if parent != nil {
			// Stored only. Alignment is not queued. A missing parent column does not fail creation.
			source := "source"
			if explicit {
				source = "request"
			}
			if err := stitch.NewStore(dbc).SetParent(ctx, tok.UserID, result.Snapshot.ID, parent); err != nil {
				slog.Warn("create_teaser parent was not saved", "project_id", uuidString(result.Snapshot.ID), "parent_project_id", uuidString(*parent), "parent_source", source, "error", err)
			} else {
				out["parent_project_id"] = uuidString(*parent)
			}
		}
		if bottom == "active_speaker" {
			out["active_speaker"] = speakerReports
		}
		return jsonResult(out)
	}
}

func setTeaserLayout(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setTeaserLayoutArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *setTeaserLayoutArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a.ExpectedRevision == nil {
			return nil, nil, fmt.Errorf("expected_revision is required")
		}
		if strings.TrimSpace(a.OperationKey) == "" {
			return nil, nil, fmt.Errorf("operation_key is required")
		}
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		ops := make([]stitch.Operation, 0, 2)
		layout := a.Layout
		if layout.Mode == "" {
			layout.Mode = a.Mode
		}
		if len(layout.Crops) == 0 {
			layout.Crops = a.Crops
		}
		if a.TargetID == "" {
			a.TargetID = a.SegmentID
		}
		if layout.Mode != "" || len(layout.Crops) > 0 {
			if err := validateTeaserLayout(layout); err != nil {
				return nil, nil, err
			}
			if a.TargetID == "" {
				return nil, nil, fmt.Errorf("target_id is required for a segment layout")
			}
			ops = append(ops, stitch.Operation{Type: "set_segment_layout", TargetID: a.TargetID, Layout: &layout})
		}
		if a.Width != 0 || a.Height != 0 {
			if a.Width <= 0 || a.Height <= 0 || a.Width > 16384 || a.Height > 16384 || a.Width%2 != 0 || a.Height%2 != 0 {
				return nil, nil, fmt.Errorf("canvas width and height must be positive even values no larger than 16384")
			}
			ops = append(ops, stitch.Operation{Type: "set_canvas", Width: a.Width, Height: a.Height})
		}
		if len(ops) == 0 {
			return nil, nil, fmt.Errorf("provide layout or canvas dimensions")
		}
		ac := ActorFrom(ctx)
		result, err := stitch.NewStore(dbc).Commit(ctx, tok.UserID, id, *a.ExpectedRevision, strings.TrimSpace(a.OperationKey), stitch.Actor{Kind: string(ac.Kind), ID: ac.ID, Name: ac.ClientName}, "set teaser layout", ops)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(result)
	}
}

func validateTeaserLayout(l stitch.TeaserLayout) error {
	return l.Validate()
}

func checkTeaser(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *checkTeaserArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *checkTeaserArgs) (*mcpsdk.CallToolResult, any, error) {
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		snap, err := stitch.NewStore(dbc).Get(ctx, tok.UserID, id)
		if err != nil {
			return nil, nil, err
		}
		issues := []map[string]any{}
		if err := stitch.Validate(snap.Document); err != nil {
			issues = append(issues, map[string]any{"kind": "timing", "severity": "error", "message": "canonical document validation failed", "detail": err.Error(), "action": "fix the indicated segment or caption ranges with a revisioned Stitch edit"})
		}
		duration := stitchDocumentDurationSeconds(snap.Document)
		issues = append(issues, teaserTimingIssues(snap.Document, snap.Tags)...)
		if snap.Document.Width != 1080 || snap.Document.Height != 1920 {
			issues = append(issues, map[string]any{"kind": "canvas", "severity": "warning", "message": "teaser canvas is not the default 1080x1920 vertical size", "action": "use set_teaser_layout with width=1080 and height=1920 if vertical output is intended"})
		}
		videoIDs := make([]pgtype.UUID, 0)
		for _, s := range snap.Document.Segments {
			if s.VideoID != "" {
				if v, e := parseUUID(s.VideoID); e == nil {
					videoIDs = append(videoIDs, v)
				} else {
					issues = append(issues, map[string]any{"kind": "media", "severity": "error", "segment_id": s.ID, "message": "segment has an invalid source video id"})
				}
			}
		}
		if len(snap.Document.Captions) == 0 {
			issues = append(issues, map[string]any{"kind": "captions", "severity": "warning", "message": "no captions are attached to this teaser", "action": "call style_teaser_captions after importing or creating captions"})
		}
		segmentsByID := make(map[string]stitch.Segment, len(snap.Document.Segments))
		for _, s := range snap.Document.Segments {
			segmentsByID[s.ID] = s
		}
		for _, c := range snap.Document.Captions {
			if s, ok := segmentsByID[c.SegmentID]; ok {
				if c.StartUS < s.StartUS || c.EndUS > s.StartUS+s.DurationUS {
					issues = append(issues, map[string]any{"kind": "captions", "severity": "error", "caption_id": c.ID, "message": "caption timing extends outside its segment", "action": "trim or realign the caption to the segment timeline"})
				}
			}
			if c.Style.X < 0 || c.Style.Y < 0 || c.Style.X >= float64(snap.Document.Width) || c.Style.Y >= float64(snap.Document.Height) {
				if c.Style.X != 0 || c.Style.Y != 0 {
					issues = append(issues, map[string]any{"kind": "captions", "severity": "error", "caption_id": c.ID, "message": "caption placement is outside the canvas", "action": "move caption x/y inside the canvas"})
				}
			}
			if stitch.CaptionLineOverflows(snap.Document.Width, snap.Document.Height, c.Style, c.Text) {
				issues = append(issues, map[string]any{"kind": "captions", "severity": "warning", "caption_id": c.ID, "message": "caption text may overflow the canvas at its configured font size", "action": "shorten the line, reduce font size, or move x"})
			}
		}
		unavailable := map[pgtype.UUID]bool{}
		if len(videoIDs) > 0 && dbc != nil {
			rows, e := sqlcQueries(dbc).TeaserCheckTeaserArgs(ctx, videoIDs)
			if e != nil {
				return nil, nil, e
			}
			seen := map[pgtype.UUID]bool{}
			for _, sqlcRow := range rows {
				var vid pgtype.UUID
				var media string
				var sourceDuration *float64
				var videoPath *string
				if e := func() error {
					if sqlcRow == nil {
						return nil
					}
					if err := sqlcAssign(&vid, sqlcRow.ID); err != nil {
						return err
					}
					if err := sqlcAssign(&media, sqlcRow.Media); err != nil {
						return err
					}
					if err := sqlcAssign(&sourceDuration, sqlcRow.DurationSeconds); err != nil {
						return err
					}
					if err := sqlcAssign(&videoPath, sqlcRow.VideoPath); err != nil {
						return err
					}
					return nil
				}(); e != nil {
					return nil, nil, e
				}
				seen[vid] = true
				if media == "metadata" {
					unavailable[vid] = true
					issues = append(issues, map[string]any{"kind": "media", "severity": "error", "video_id": uuidString(vid), "message": "source is catalog-only and has no playable media", "action": "enqueue_download before preview or export"})
				}
				storedPath := ""
				if videoPath != nil {
					storedPath = strings.TrimSpace(*videoPath)
				}
				dur := 0.0
				if sourceDuration != nil {
					dur = *sourceDuration
				}
				asset, resolveErr := frames.Resolve(uuidString(vid), storedPath, dur)
				if resolveErr != nil || asset.File == "" {
					unavailable[vid] = true
					issues = append(issues, map[string]any{"kind": "media", "severity": "error", "video_id": uuidString(vid), "message": "source has no local media path", "action": "enqueue_download before preview or export"})
				}
				needsCropProbe := false
				for _, s := range snap.Document.Segments {
					if s.VideoID == uuidString(vid) && s.Layout != nil && s.Layout.Mode == stitch.TeaserLayoutTwoSpeakers {
						needsCropProbe = true
						break
					}
				}
				if needsCropProbe && asset.File != "" && !a.SafeZone {
					if probe, probeErr := ffmpeg.Probe(ctx, asset.File); probeErr == nil && probe.Width > 0 && probe.Height > 0 {
						for _, s := range snap.Document.Segments {
							if s.VideoID == uuidString(vid) {
								issues = append(issues, teaserLayoutUpscaleIssues(s, probe.Width, probe.Height, snap.Document.Width, snap.Document.Height)...)
							}
						}
					}
				}
				for _, s := range snap.Document.Segments {
					if s.VideoID == uuidString(vid) && sourceDuration != nil && *sourceDuration > 0 && float64(s.SourceInUS+s.DurationUS)/1e6 > *sourceDuration+0.001 {
						issues = append(issues, map[string]any{"kind": "timing", "severity": "error", "segment_id": s.ID, "message": "segment source range exceeds video duration", "source_duration_seconds": *sourceDuration})
					}
				}
			}
			if e != nil {
				return nil, nil, e
			}
			for _, vid := range videoIDs {
				if !seen[vid] {
					unavailable[vid] = true
					issues = append(issues, map[string]any{"kind": "media", "severity": "error", "video_id": uuidString(vid), "message": "source video was not found"})
				}
			}
		}
		if dbc != nil {
			cache := map[string]speakeridentity.State{}
			for _, s := range snap.Document.Segments {
				state, err := speakerStateForCheck(ctx, dbc, s.VideoID, cache)
				if err != nil {
					return nil, nil, err
				}
				if issue, ok := staticBottomSpeakerIssue(s, state.Turns, state.Identities); ok {
					issues = append(issues, issue)
				}
			}
		}
		missing := len(unavailable)
		suggestPreview := true
		for _, s := range snap.Document.Segments {
			issue := segmentPreviewURLIssue(s)
			if issue == nil {
				continue
			}
			issues = append(issues, issue)
			suggestPreview = false
		}
		out := map[string]any{"project_id": a.ProjectID, "revision": snap.Revision, "duration_seconds": stitchDocumentDurationSeconds(snap.Document), "issues": issues, "source_media_missing": missing, "structural_checks": []string{"document validation", "canvas dimensions", "segment timing", "caption presence", "source media readiness", "static speaker crop", "playable source URL"}, "analysis_limitations": []string{"No visual speaker detection was performed", "No audio quality or loudness analysis was performed", "Use stitch_preview or stitch_frame and inspect the rendered media for those checks"}, "next_tools": teaserCheckNextTools(suggestPreview)}
		out["next_calls"] = teaserCheckNextCalls(a.ProjectID, snap.Revision, duration, suggestPreview)
		safeZoneStatus := ""
		if a.SafeZone {
			checked, boxes := teaserCachedFaceBoxes(ctx, dbc, snap.Document)
			zone := teaserSafeZoneResult(snap.Document, checked, boxes)
			for k, v := range zone {
				out[k] = v
			}
			safeZoneStatus = "passed"
			if ok, exists := zone["ok"].(bool); exists && !ok {
				safeZoneStatus = "failed"
				issues = append(issues, safeZoneGeometryIssues(zone)...)
				out["issues"] = issues
			}
		}
		structural := teaserStructureStatus(issues)
		visual := map[string]any{"status": "unchecked", "note": "Visual coverage was not read. Pass verify_visual to compare stored face observations. A missing observation within 2.5 seconds stays unchecked. A face outside the crop is a framing failure. This does not decode frames or create observations."}
		if a.SafeZone {
			visual = teaserVisualCoverage(ctx, dbc, snap.Document)
		}
		if a.VerifyVisual && dbc != nil {
			visual = stitch.VisualCoverage(ctx, dbc.Queries(ctx), snap.Document, true)
		}
		audioEvidence := map[string]any{"status": "unchecked"}
		if dbc != nil && dbc.Pool != nil {
			var raw []byte
			if err := func() error {
				v, err := sqlcQueries(dbc).TeaserCheckTeaser2Args(ctx, a.ProjectID, snap.Revision)
				if err != nil {
					return err
				}
				if err = sqlcAssign(&raw, v); err != nil {
					return err
				}
				return nil
			}(); err == nil {
				var evidence struct {
					Audio  map[string]any `json:"audio_verification"`
					Visual map[string]any `json:"visual_verification"`
				}
				if json.Unmarshal(raw, &evidence) == nil {
					if evidence.Audio != nil {
						audioEvidence = evidence.Audio
					}
					if !a.VerifyVisual && evidence.Visual != nil {
						visual = evidence.Visual
					}
				}
			}
		}
		editorial := map[string]any{"status": "unchecked"}
		layout := map[string]any{"status": "unchecked"}
		if err := youtube.ValidateShortsLayout(snap.Document); err != nil {
			layout = map[string]any{"status": "failed", "reason": err.Error()}
		} else {
			layout["status"] = "passed"
		}
		if dbc != nil && dbc.Pool != nil {
			if err := youtube.ValidateShortsEditorialReadiness(ctx, dbc, snap.Document, stitch.RenderOptions{Scope: "all"}); err != nil {
				editorial["reason"] = err.Error()
				if !errors.Is(err, youtube.ErrEditorialUnchecked) {
					editorial["status"] = "failed"
				}
			} else {
				editorial["status"] = "passed"
			}
		}
		checks := map[string]any{"structure": map[string]any{"status": structural}, "visual": visual, "rendered_audio": audioEvidence, "layout": layout, "editorial": editorial}
		if safeZoneStatus != "" {
			checks["safe_zone"] = map[string]any{"status": safeZoneStatus}
		}
		out["checks"] = checks
		out["analysis_limitations"] = []string{"Visual coverage reads stored face observations for every layout span. It does not decode frames, run the face detector, or create observations. A missing observation within 2.5 seconds stays unchecked and is not a framing failure. A face outside the crop is reported as a framing failure. Neither result blocks export or publication. A pass means indexed source-frame boxes fall inside the crop. It does not identify the speaker or prove the encoded picture.", "Audio verification checks censor replacement intervals. A failed rendered-audio check still blocks publication. Editorial evidence is reported and a missing judgment does not block publication."}
		readiness := "unchecked"
		if structural == "passed" && audioEvidence["status"] == "passed" && layout["status"] == "passed" {
			readiness = "passed"
		}
		if structural == "failed" || audioEvidence["status"] == "failed" || layout["status"] == "failed" {
			readiness = "failed"
		}
		out["readiness"] = readiness
		return jsonResult(out)
	}
}

func previewFailureIssue(detail, jobID, assetURL string) map[string]any {
	issue := map[string]any{"kind": "preview", "severity": "error", "message": "preview cannot be played", "detail": detail, "action": "the preview player has no file it can open"}
	if jobID != "" {
		issue["job_id"] = jobID
	}
	if assetURL != "" {
		issue["asset_url"] = assetURL
	}
	return issue
}

func segmentPreviewURLIssue(s stitch.Segment) map[string]any {
	switch s.Type {
	case "title", "gap":
		return nil
	}
	raw := ""
	switch {
	case strings.TrimSpace(s.VideoID) != "":
		raw = "/api/videos/" + strings.TrimSpace(s.VideoID) + "/stream"
	case strings.TrimSpace(s.ExportJobID) != "":
		raw = "/api/stitch/" + strings.TrimSpace(s.ExportJobID) + "/stream"
	}
	if previewPlayerURLOpenable(raw) {
		return nil
	}
	issue := previewFailureIssue("preview URL cannot be opened by the player", "", raw)
	if s.ID != "" {
		issue["segment_id"] = s.ID
	}
	return issue
}

// previewPlayerURLOpenable is the URL a stitch preview <video> can open.
// Unsigned same-origin video streams work with a browser session. A signed
// stitch URL is a frame still and is rejected for video.
func previewPlayerURLOpenable(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Path == "" || !strings.HasSuffix(u.Path, "/stream") {
		return false
	}
	if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Query().Get("sig") != "" || u.Query().Get("exp") != "" {
		return false
	}
	return previewFileIsVideo(u.Path)
}

func previewFileIsVideo(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".vtt", ".srt":
		return false
	default:
		return true
	}
}

// teaserPreviewSpan returns a short direct-render range for visual verification.
func teaserPreviewSpan(durationSeconds float64) (start, end int64, ok bool) {
	if !finiteNumber(durationSeconds) || durationSeconds <= 0 {
		return 0, 0, false
	}
	end = stitch.SourceTimeUS(durationSeconds)
	if end > 4_000_000 {
		end = 4_000_000
	}
	if end <= 0 {
		return 0, 0, false
	}
	return 0, end, true
}

func teaserCheckNextTools(suggestPreview bool) []string {
	if suggestPreview {
		return []string{"stitch_preview", "stitch_frame"}
	}
	return []string{"stitch_frame"}
}

func teaserCheckNextCalls(projectID string, revision int64, durationSeconds float64, suggestPreview bool) []map[string]any {
	calls := []map[string]any{}
	if suggestPreview {
		if _, end, ok := teaserPreviewSpan(durationSeconds); ok {
			start := int64(0)
			calls = append(calls, map[string]any{"tool": "stitch_preview", "arguments": map[string]any{"project_id": projectID, "revision": revision, "caption_mode": "burn", "start_us": start, "end_us": end}})
		}
	}
	frameTime := int64(durationSeconds * 500000)
	calls = append(calls, map[string]any{"tool": "stitch_frame", "arguments": map[string]any{"project_id": projectID, "revision": revision, "operation_key": fmt.Sprintf("check-frame:%s:%d:%d", projectID, revision, frameTime), "frame_time_us": frameTime, "format": "png", "quality": "high", "caption_mode": "burn"}})
	return calls
}

func numberField(m map[string]any, key string) (float64, bool) {
	v, ok := m[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case json.Number:
		x, e := n.Float64()
		return x, e == nil
	default:
		return 0, false
	}
}
func finiteNumber(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func positiveTeaserSpan(start, end float64) bool {
	return finiteNumber(start) && finiteNumber(end) && end > start
}

func teaserCreateSpan(index int, start, end, total float64) (float64, error) {
	if !finiteNumber(start) || !finiteNumber(end) || start < 0 || end <= start || end-start > teaserSegmentMaxSeconds {
		return total, fmt.Errorf("segment %d has invalid or unbounded range (limit %.0f seconds)", index, teaserSegmentMaxSeconds)
	}
	total += end - start
	if total > teaserTotalMaxSeconds {
		return total, fmt.Errorf("teaser duration must be at most %.0f seconds", teaserTotalMaxSeconds)
	}
	return total, nil
}

// teaserCheckMaxSeconds is 1800 for a portrait canvas. A landscape project
// keeps the 180-second work limit even when it is already longer than that.
func teaserCheckMaxSeconds(doc stitch.Document) float64 {
	if doc.Height > doc.Width {
		return teaserLongMaxSeconds
	}
	return teaserMaxSeconds
}

func teaserTimingIssues(doc stitch.Document, tags []string) []map[string]any {
	duration := stitchDocumentDurationSeconds(doc)
	if duration <= 0 {
		return []map[string]any{{"kind": "timing", "severity": "error", "message": "teaser has no positive timeline duration"}}
	}
	issues := []map[string]any{}
	limit := teaserCheckMaxSeconds(doc)
	if duration > limit {
		issues = append(issues, map[string]any{"kind": "timing", "severity": "error", "message": fmt.Sprintf("teaser duration exceeds Rewind's %.0f-second work limit", limit), "duration_seconds": duration, "action": "trim or remove segments"})
	}
	if issue, ok := lolcowTeaserIssue(doc.Title, tags, duration); ok {
		issues = append(issues, issue)
	}
	return issues
}

func lolcowTeaserIssue(title string, tags []string, duration float64) (map[string]any, bool) {
	if !(duration > lolcowWarnSeconds) || !mentionsLolcow(title, tags) {
		return nil, false
	}
	return map[string]any{"kind": "timing", "severity": "warning", "message": "a lolcow moment is longer than 10 minutes", "duration_seconds": duration, "action": "trim the moment to under 10 minutes"}, true
}

func mentionsLolcow(title string, tags []string) bool {
	if strings.Contains(strings.ToLower(title), "lolcow") {
		return true
	}
	for _, tag := range tags {
		if strings.Contains(strings.ToLower(tag), "lolcow") {
			return true
		}
	}
	return false
}
func stitchDocumentDurationSeconds(d stitch.Document) float64 {
	var end int64
	for _, s := range d.Segments {
		if s.StartUS+s.DurationUS > end {
			end = s.StartUS + s.DurationUS
		}
	}
	return float64(end) / 1e6
}

// teaserParentProject chooses the stitch project a new teaser hangs under.
// parent_project_id on the request wins. When it is omitted, source_project_id
// on the request is next. Otherwise the source project on the segments is used
// when every non-empty value agrees. No source, or disagreeing segments, leaves
// the parent unset.
func teaserParentProject(a *createTeaserArgs, ranges []teaserRange) (parent *pgtype.UUID, explicit bool, err error) {
	if a == nil {
		return nil, false, nil
	}
	if id := strings.TrimSpace(a.ParentProjectID); id != "" {
		parsed, e := parseUUID(id)
		if e != nil {
			return nil, true, fmt.Errorf("parent_project_id: %w", e)
		}
		return &parsed, true, nil
	}
	if id := strings.TrimSpace(a.SourceProjectID); id != "" {
		parsed, e := parseUUID(id)
		if e != nil {
			return nil, false, fmt.Errorf("source project: %w", e)
		}
		return &parsed, false, nil
	}
	inferred := ""
	for _, r := range ranges {
		for _, raw := range []string{r.SourceProjectID, r.ParentProjectID} {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			if inferred == "" {
				inferred = raw
				continue
			}
			if inferred != raw {
				return nil, false, nil
			}
		}
	}
	if inferred == "" {
		return nil, false, nil
	}
	parsed, e := parseUUID(inferred)
	if e != nil {
		return nil, false, fmt.Errorf("source project: %w", e)
	}
	return &parsed, false, nil
}

// teaserSafeZoneResult is the read-only safe_zone payload. faces_unchecked is
// added when faces were not read. It does not by itself set ok to false.
func teaserSafeZoneResult(doc stitch.Document, facesChecked bool, boxes [][4]float64) map[string]any {
	report := stitch.CheckTeaserSafeZone(doc, facesChecked, boxes)
	return formatTeaserSafeZone(report, facesChecked)
}

// teaserStructureStatus ignores safe-zone geometry. Those hits are their own issues.
func teaserStructureStatus(issues []map[string]any) string {
	for _, issue := range issues {
		if issue["severity"] == "error" && issue["kind"] != "safe_zone" {
			return "failed"
		}
	}
	return "passed"
}

// safeZoneGeometryIssues turns each geometry hit into an actionable issue.
// An empty problem list with a failed report still produces one issue.
func safeZoneGeometryIssues(zone map[string]any) []map[string]any {
	shots, _ := zone["shots"].([]map[string]any)
	issues := []map[string]any{}
	for _, shot := range shots {
		problems, _ := shot["problems"].([]map[string]any)
		for _, problem := range problems {
			layer, _ := problem["layer"].(string)
			kind, _ := problem["kind"].(string)
			issues = append(issues, map[string]any{
				"kind":       "safe_zone",
				"severity":   "error",
				"message":    safeZoneProblemMessage(layer, kind),
				"layer":      layer,
				"zone":       kind,
				"shot_index": shot["shot_index"],
				"start":      shot["start"],
				"end":        shot["end"],
				"action":     "move this layer out of the bottom 25% and the right 15% of the 1080x1920 frame",
			})
		}
	}
	if len(issues) == 0 {
		if ok, exists := zone["ok"].(bool); exists && !ok {
			issues = append(issues, map[string]any{
				"kind":     "safe_zone",
				"severity": "error",
				"message":  "teaser geometry is outside the safe zone",
				"action":   "move captions and overlays out of the bottom 25% and the right 15% of the 1080x1920 frame",
			})
		}
	}
	return issues
}

func safeZoneProblemMessage(layer, kind string) string {
	if layer == "" {
		layer = "layer"
	}
	switch kind {
	case "bottom", "right":
		return layer + " enters the " + kind + " no-go"
	case "":
		return layer + " is outside the safe zone"
	default:
		return layer + " enters the safe zone (" + kind + ")"
	}
}

func formatTeaserSafeZone(report stitch.SafeReport, facesChecked bool) map[string]any {
	warnings := append([]string{}, report.Warnings...)
	if !facesChecked {
		warnings = appendUniqueString(warnings, "faces_unchecked")
	}
	if warnings == nil {
		warnings = []string{}
	}
	shots := make([]map[string]any, 0, len(report.Shots))
	geometry := false
	for _, sh := range report.Shots {
		problems := make([]map[string]any, 0, len(sh.Problems))
		for _, p := range sh.Problems {
			problems = append(problems, map[string]any{"layer": p.Layer, "kind": p.Kind, "box": p.Box})
			geometry = true
		}
		if !sh.OK && (facesChecked || len(sh.Problems) > 0) {
			geometry = true
		}
		shots = append(shots, map[string]any{"shot_index": sh.ShotIndex, "start": sh.Start, "end": sh.End, "ok": sh.OK, "problems": problems})
	}
	ok := !geometry
	if facesChecked && !report.OK {
		ok = false
	}
	if !facesChecked && !geometry {
		ok = true
	}
	return map[string]any{"ok": ok, "warnings": warnings, "shots": shots}
}

func appendUniqueString(vals []string, v string) []string {
	for _, s := range vals {
		if s == v {
			return vals
		}
	}
	return append(vals, v)
}

// teaserCachedFaceBoxes reads stored face boxes once. It does not grab frames
// or wait on a detector. Any error leaves faces unchecked.
func teaserCachedFaceBoxes(ctx context.Context, dbc *db.DatabaseConnection, doc stitch.Document) (bool, [][4]float64) {
	if dbc == nil || dbc.Pool == nil {
		return false, nil
	}
	var video string
	var start, end float64
	found := false
	for _, s := range doc.Segments {
		if strings.TrimSpace(s.VideoID) == "" || s.DurationUS <= 0 {
			continue
		}
		video = s.VideoID
		start = float64(s.SourceInUS) / 1e6
		end = float64(s.SourceInUS+s.DurationUS) / 1e6
		found = true
		break
	}
	if !found {
		return false, nil
	}
	id, err := parseUUID(video)
	if err != nil {
		slog.Warn("check_teaser faces were not read", "error", err)
		return false, nil
	}
	rows, err := dbc.Queries(ctx).ListVideoFaces(ctx, &db.ListVideoFacesParams{VideoID: id, StartTs: &start, EndTs: &end, PageLimit: 16})
	if err != nil {
		slog.Warn("check_teaser faces were not read", "video_id", video, "error", err)
		return false, nil
	}
	boxes := make([][4]float64, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		box, ok := teaserFaceBox(row.Box, int(row.Width), int(row.Height))
		if !ok {
			// Stored boxes are source pixels unless the frame is already 1080x1920.
			// Anything else is not a canvas box, so the check stays unchecked.
			return false, nil
		}
		boxes = append(boxes, box)
	}
	return true, boxes
}

// teaserFaceBox returns [x, y, w, h] on the 1080x1920 teaser frame.
func teaserFaceBox(raw []byte, w, h int) ([4]float64, bool) {
	if w != poster.FrameW || h != poster.FrameH {
		return [4]float64{}, false
	}
	if crop, ok := poster.ParseFaceBox(raw, w, h); ok && crop.W > 0 && crop.H > 0 {
		return [4]float64{float64(crop.X), float64(crop.Y), float64(crop.W), float64(crop.H)}, true
	}
	var vals []float64
	if json.Unmarshal(raw, &vals) == nil && len(vals) == 4 && vals[2] > 0 && vals[3] > 0 {
		return [4]float64{vals[0], vals[1], vals[2], vals[3]}, true
	}
	return [4]float64{}, false
}
