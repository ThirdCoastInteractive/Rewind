package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/catalog"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/search"
	"thirdcoast.systems/rewind/internal/showseg"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/internal/waveform"
	"thirdcoast.systems/rewind/pkg/captions"
)

type transcriptSearchV2Args struct {
	VideoID        string     `json:"video_id,omitempty" jsonschema:"Restrict to one known video UUID, including guest appearances; may combine with channel or creator filters"`
	QueryGroups    [][]string `json:"query_groups,omitempty" jsonschema:"Required topic groups; alternatives within each group are ANY, groups are ALL within context_seconds. Example: [[Callen,Callan],[Tesla,test lid]]. Exclusive with query/queries."`
	MatchScope     string     `json:"match_scope,omitempty" jsonschema:"cue (default) or window. Window matches terms across nearby transcript cues within context_seconds."`
	PassageOffset  int        `json:"passage_offset,omitempty" jsonschema:"Within-video continuation from next_passage_offset"`
	Offset         int32      `json:"offset,omitempty" jsonschema:"Video candidate offset from next_offset"`
	Query          string     `json:"query,omitempty" jsonschema:"Words or quoted phrase; words within a query must all match. Use queries for alternatives, not OR syntax."`
	Queries        []string   `json:"queries,omitempty" jsonschema:"Up to 8 alternative queries, matched with ANY semantics; e.g. Adam, quoted Adam Sellers, hot tub. Supply query or queries, not both."`
	CreatorID      string     `json:"creator_id,omitempty"`
	ChannelID      string     `json:"channel_id,omitempty"`
	Limit          int32      `json:"limit,omitempty"`
	ContextSeconds float64    `json:"context_seconds,omitempty"`
	Phrase         bool       `json:"phrase,omitempty" jsonschema:"When true, the query is an exact case-insensitive substring of the cue text, not a tsquery."`
	Speaker        string     `json:"speaker,omitempty" jsonschema:"Optional speaker label or stored person/display name. Empty means no speaker filter."`
	DateFrom       string     `json:"date_from,omitempty" jsonschema:"Inclusive upload date YYYY-MM-DD. Omit when empty."`
	DateTo         string     `json:"date_to,omitempty" jsonschema:"Inclusive upload date YYYY-MM-DD. Omit when empty."`
}

func searchTranscriptsV2(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *transcriptSearchV2Args) (*mcpsdk.CallToolResult, any, error) {
	return searchTranscriptPage(dbc, false)
}

func searchTranscriptPage(dbc *db.DatabaseConnection, compact bool) func(context.Context, *mcpsdk.CallToolRequest, *transcriptSearchV2Args) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *transcriptSearchV2Args) (*mcpsdk.CallToolResult, any, error) {
		dateFrom, dateTo, err := parseUploadDateBounds(args.DateFrom, args.DateTo)
		if err != nil {
			return nil, nil, err
		}
		var phrases []string
		var phraseGroups [][]string
		var compiled []search.Result
		var groups [][]search.Result
		tsquery := ""
		if args.Phrase {
			phrases, phraseGroups, err = collectTranscriptPhrases(args.Query, args.Queries, args.QueryGroups)
		} else if len(args.QueryGroups) > 0 {
			if args.Query != "" || len(args.Queries) > 0 {
				return nil, nil, fmt.Errorf("use query_groups or query/queries, not both")
			}
			groups, compiled, tsquery, err = compileTopicGroups(args.QueryGroups)
		} else {
			compiled, tsquery, err = compileClipQueries(args.Query, args.Queries)
		}
		if err != nil {
			return nil, nil, err
		}
		if args.MatchScope != "" && args.MatchScope != "cue" && args.MatchScope != "window" {
			return nil, nil, fmt.Errorf("match_scope must be cue or window")
		}
		if args.Offset < 0 || args.PassageOffset < 0 {
			return nil, nil, fmt.Errorf("continuation offsets must be nonnegative")
		}
		limit := args.Limit
		if limit <= 0 || limit > 100 {
			limit = 25
		}
		contextSeconds := args.ContextSeconds
		if contextSeconds <= 0 {
			contextSeconds = 60
		}
		if contextSeconds > 300 {
			return nil, nil, fmt.Errorf("context_seconds must be at most 300; use get_transcript for longer context")
		}
		creatorID, err := optionalUUID(args.CreatorID)
		if err != nil {
			return nil, nil, err
		}
		channelID, err := optionalUUID(args.ChannelID)
		if err != nil {
			return nil, nil, err
		}
		videoIDFilter, err := optionalUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		tenantID, _, err := workspaceTenant(ctx)
		if err != nil {
			return nil, nil, err
		}
		rows, err := dbc.Queries(ctx).SearchTranscripts(ctx, &db.SearchTranscriptsParams{
			Phrase: args.Phrase, Tsquery: tsquery, PhraseTexts: allPhraseTexts(phrases, phraseGroups),
			VideoID: videoIDFilter, CreatorID: creatorID, ChannelID: channelID, TenantID: tenantID,
			DateFrom: dateFrom, DateTo: dateTo, PageLimit: 200, PageOffset: args.Offset,
		})
		if err != nil {
			return nil, nil, err
		}
		ids := make([]pgtype.UUID, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.VideoID)
		}
		windowRows, err := dbc.Queries(ctx).ListContextWindowsForVideos(ctx, ids)
		if err != nil {
			return nil, nil, err
		}
		byVideo := map[pgtype.UUID][]*db.ListContextWindowsForVideoRow{}
		for _, w := range windowRows {
			byVideo[w.VideoID] = append(byVideo[w.VideoID], (*db.ListContextWindowsForVideoRow)(w))
		}
		passages := make([]map[string]any, 0, limit)
		for rowIndex, row := range rows {
			transcript, err := dbc.Queries(ctx).GetVideoTranscriptByLanguage(ctx, &db.GetVideoTranscriptByLanguageParams{VideoID: row.VideoID, Lang: row.Lang})
			if err != nil {
				return nil, nil, err
			}
			cues, err := decodeTranscriptCues(transcript.Cues)
			if err != nil {
				return nil, nil, fmt.Errorf("video %s transcript: %w", uuidString(row.VideoID), err)
			}
			if len(cues) == 0 {
				continue
			}
			labels := showseg.LabelRanges(cues, nil)
			var speaking []bool
			if strings.TrimSpace(args.Speaker) != "" {
				speakerState, err := speakeridentity.LoadForTranscript(ctx, dbc.Queries(ctx), row.VideoID)
				if err != nil {
					return nil, nil, err
				}
				cues, speaking = speakerSearchCues(cues, speakerState, args.Speaker)
			}
			windows := byVideo[row.VideoID]
			hits := make([]passageCandidate, 0)
			for i, cue := range cues {
				if speaking != nil && !speaking[i] {
					continue
				}
				windowStart, windowEnd := cueWindowBounds(cues, i, contextSeconds/2)
				windowCues := cues[windowStart:windowEnd]
				var evidence string
				if args.Phrase {
					if !cueMatchesPhrase(cue.Text, phrases, phraseGroups) {
						continue
					}
					evidence = cue.Text
				} else {
					// A multi-cue quotation must stop at a change in voice.
					end := min(i+3, len(cues))
					if speaking != nil {
						for j := i + 1; j < end; j++ {
							if !speaking[j] {
								end = j
								break
							}
						}
					}
					evidence = matchedClipEvidence(cues[:end], i, compiled)
					if len(groups) > 0 || args.MatchScope == "window" {
						matchedWindow := windowCues
						if speaking != nil {
							matchedWindow = nil

							for j, c := range windowCues {
								if speaking[windowStart+j] {
									matchedWindow = append(matchedWindow, c)
								}
							}
						}
						text := captions.PlainText(matchedWindow)
						if !matchesTopicGroups(text, groups, compiled) {
							continue
						}
						// Anchor on a cue contributing a topic, not an arbitrary earlier cue.
						anchor := false
						for _, query := range compiled {
							if query.Match(cue.Text) {
								anchor = true
								break
							}
						}
						if !anchor && (len(groups) > 0 || speaking != nil) {
							continue
						}
						evidence = text
					}
					if evidence == "" {
						continue
					}
				}
				start, end := windowCues[0].Start, windowCues[len(windowCues)-1].End
				hits = append(hits, passageCandidate{
					Timestamp:     cue.Start,
					ContextStart:  start,
					ContextEnd:    end,
					MatchEvidence: evidence,
					Cues:          windowCues,
					Windows:       containingSpans(windows, cue.Start, labels),
				})
			}
			hits = skipNearbyPassages(collapsePassages(hits))
			// The persisted duration can belong to a much older MP4 snapshot.
			// Refresh only candidate videos whose cues reach that boundary, once
			// per transcript rather than once per proposed clip.
			if compact && len(hits) > 0 && (row.DurationSeconds == nil || cues[len(cues)-1].End+0.25 >= float64(*row.DurationSeconds)) {
				video, err := dbc.Queries(ctx).GetVideoByID(ctx, row.VideoID)
				if err != nil {
					return nil, nil, err
				}
				if video.IngestOpen {
					if video.PlayableThrough == nil || *video.PlayableThrough < 1 {
						continue
					}
					seconds := int32(*video.PlayableThrough)
					row.DurationSeconds = &seconds
				}
			}
			videoID := uuidString(row.VideoID)
			for hitIndex, hit := range hits {
				if rowIndex == 0 && hitIndex < args.PassageOffset {
					continue
				}
				if len(passages) >= int(limit) {
					return clipSearchResult(passages, args.Offset+int32(rowIndex), hitIndex, true)
				}
				entry := map[string]any{
					"video_id": videoID, "title": row.Title, "uploader": row.Uploader, "upload_date": formatUploadDate(row.UploadDate),
					"timestamp": hit.Timestamp, "web_path": fmt.Sprintf("/videos/%s?t=%.3f", videoID, hit.Timestamp),
					"context_start": hit.ContextStart, "context_end": hit.ContextEnd, "cues": hit.Cues,
					"match_evidence": hit.MatchEvidence, "context_windows": contextWindowViews(windowsIntersecting(windows, hit.ContextStart, hit.ContextEnd), labels),
					"media_status": map[bool]string{true: "catalog-only", false: "playable"}[row.Media == "metadata"],
				}
				if !compact && row.Media != "metadata" {
					entry["boundary_candidates"] = boundaryPair(videoID, hit.ContextStart, hit.ContextEnd, 5)
				}
				if compact {
					entry = compactClipCandidate(row, hit, windows, labels)
				}
				entry["speaker_attribution"] = "unverified; uploader is channel ownership, not speaker identity"
				entry["transcript_coverage"] = json.RawMessage(transcript.Coverage)
				entry["transcript_complete"] = len(transcript.Coverage) == 0
				passages = append(passages, entry)
			}
		}
		return clipSearchResult(passages, args.Offset+int32(len(rows)), 0, len(rows) == 200)
	}
}

func cueWindowBounds(cues []captions.Cue, index int, radius float64) (int, int) {
	lo, hi := cues[index].Start-radius, cues[index].End+radius
	start, end := index, index+1
	for start > 0 && cues[start-1].End >= lo {
		start--
	}
	for end < len(cues) && cues[end].Start <= hi {
		end++
	}
	return start, end
}

type contextSpan struct {
	ID    string
	Start float64
	End   float64
}

type passageCandidate struct {
	Timestamp     float64
	ContextStart  float64
	ContextEnd    float64
	MatchEvidence string
	Cues          []captions.Cue
	Windows       []contextSpan
}

func containingWindow(hit passageCandidate) *contextSpan {
	var best *contextSpan
	for i := range hit.Windows {
		w := &hit.Windows[i]
		if hit.Timestamp < w.Start || hit.Timestamp > w.End {
			continue
		}
		if best == nil || (w.End-w.Start) < (best.End-best.Start) {
			best = w
		}
	}
	return best
}

func collapseKey(hit passageCandidate) string {
	w := containingWindow(hit)
	if w == nil {
		return ""
	}
	if w.ID != "" {
		return w.ID
	}
	return fmt.Sprintf("%g:%g", w.Start, w.End)
}

// collapsePassages merges hits whose timestamps fall in the same Context Window
// [start,end] into one candidate. Hits with no containing window stay independent.
func collapsePassages(hits []passageCandidate) []passageCandidate {
	if len(hits) <= 1 {
		return append([]passageCandidate(nil), hits...)
	}
	index := make(map[string]int)
	out := make([]passageCandidate, 0, len(hits))
	for _, hit := range hits {
		key := collapseKey(hit)
		if key == "" {
			out = append(out, hit)
			continue
		}
		if i, ok := index[key]; ok {
			out[i] = mergePassageCandidates(out[i], hit)
			continue
		}
		index[key] = len(out)
		out = append(out, hit)
	}
	return out
}

func mergePassageCandidates(a, b passageCandidate) passageCandidate {
	if b.Timestamp < a.Timestamp {
		a.Timestamp = b.Timestamp
	}
	if b.ContextStart < a.ContextStart {
		a.ContextStart = b.ContextStart
	}
	if b.ContextEnd > a.ContextEnd {
		a.ContextEnd = b.ContextEnd
	}
	if a.MatchEvidence == "" {
		a.MatchEvidence = b.MatchEvidence
	}
	a.Cues = mergeCues(a.Cues, b.Cues)
	a.Windows = mergeSpans(a.Windows, b.Windows)
	return a
}

func mergeCues(a, b []captions.Cue) []captions.Cue {
	out := append(append([]captions.Cue{}, a...), b...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		return out[i].End < out[j].End
	})
	n := 0
	for _, c := range out {
		if n > 0 && out[n-1].Start == c.Start && out[n-1].End == c.End {
			continue
		}
		out[n] = c
		n++
	}
	return out[:n]
}

func mergeSpans(a, b []contextSpan) []contextSpan {
	out := append([]contextSpan{}, a...)
	seen := make(map[string]bool, len(a)+len(b))
	for _, w := range a {
		seen[spanKey(w)] = true
	}
	for _, w := range b {
		k := spanKey(w)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, w)
	}
	return out
}

func spanKey(w contextSpan) string {
	if w.ID != "" {
		return w.ID
	}
	return fmt.Sprintf("%g:%g", w.Start, w.End)
}

func skipNearbyPassages(hits []passageCandidate) []passageCandidate {
	lastEnd := -1.0
	out := make([]passageCandidate, 0, len(hits))
	for _, hit := range hits {
		if hit.Timestamp < lastEnd && containingWindow(hit) == nil {
			continue
		}
		if hit.ContextEnd > lastEnd {
			lastEnd = hit.ContextEnd
		}
		out = append(out, hit)
	}
	return out
}

func containingSpans(rows []*db.ListContextWindowsForVideoRow, ts float64, labels []showseg.RangeLabel) []contextSpan {
	out := make([]contextSpan, 0)
	for _, w := range rows {
		if w == nil || ts < w.StartTs || ts > w.EndTs || isAdWindow(w, labels) {
			continue
		}
		out = append(out, contextSpan{ID: uuidString(w.ID), Start: w.StartTs, End: w.EndTs})
	}
	return out
}

func isAdWindow(w *db.ListContextWindowsForVideoRow, labels []showseg.RangeLabel) bool {
	if w == nil {
		return false
	}
	return showseg.SpanKind(w.Title, w.Summary, w.StartTs, w.EndTs, labels) == "ad_read"
}

func contextWindowViews(rows []*db.ListContextWindowsForVideoRow, labels []showseg.RangeLabel) []*db.ListContextWindowsForVideoRow {
	out := make([]*db.ListContextWindowsForVideoRow, 0, len(rows))
	for _, w := range rows {
		if isAdWindow(w, labels) {
			continue
		}
		out = append(out, w)
	}
	return out
}

func spanCitesAd(span *contextSpan, windows []*db.ListContextWindowsForVideoRow, labels []showseg.RangeLabel) bool {
	if span == nil {
		return false
	}
	for _, w := range windows {
		if !isAdWindow(w, labels) {
			continue
		}
		id := uuidString(w.ID)
		if span.ID != "" && id != "" && span.ID == id {
			return true
		}
		if w.StartTs == span.Start && w.EndTs == span.End {
			return true
		}
	}
	return false
}

func windowsIntersecting(rows []*db.ListContextWindowsForVideoRow, start, end float64) []*db.ListContextWindowsForVideoRow {
	out := make([]*db.ListContextWindowsForVideoRow, 0)
	for _, w := range rows {
		if w != nil && w.EndTs >= start && w.StartTs <= end {
			out = append(out, w)
		}
	}
	return out
}

type contextRangeArgs struct {
	VideoID string   `json:"video_id"`
	Start   *jsnum.F `json:"start,omitempty"`
	End     *jsnum.F `json:"end,omitempty"`
}

func getContextWindows(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *contextRangeArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *contextRangeArgs) (*mcpsdk.CallToolResult, any, error) {
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireWorkspaceVideo(ctx, dbc.Queries(ctx), id); err != nil {
			return nil, nil, err
		}
		var start, end *float64
		if args.Start != nil {
			s := float64(*args.Start)
			start = &s
		}
		if args.End != nil {
			e := float64(*args.End)
			end = &e
		}
		rows, err := dbc.Queries(ctx).ListContextWindowsForVideo(ctx, &db.ListContextWindowsForVideoParams{VideoID: id, StartTs: start, EndTs: end})
		if err != nil {
			return nil, nil, err
		}
		labels, err := rangeLabels(ctx, dbc.Queries(ctx), id)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(nestContextWindows(rows, labels))
	}
}

type windowView struct {
	*db.ListContextWindowsForVideoRow
	ContentKind string `json:"content_kind"`
}

type nestedContextWindow struct {
	*db.ListContextWindowsForVideoRow
	ContentKind string       `json:"content_kind"`
	Shorts      []windowView `json:"shorts"`
}

func nestContextWindows(rows []*db.ListContextWindowsForVideoRow, labels []showseg.RangeLabel) []nestedContextWindow {
	children := map[[16]byte][]*db.ListContextWindowsForVideoRow{}
	var parents []*db.ListContextWindowsForVideoRow
	for _, r := range rows {
		if r == nil {
			continue
		}
		if r.Kind == "short" && r.ParentID.Valid {
			children[r.ParentID.Bytes] = append(children[r.ParentID.Bytes], r)
			continue
		}
		if r.Kind == "short" {
			continue
		}
		parents = append(parents, r)
	}
	out := make([]nestedContextWindow, 0, len(parents))
	for _, p := range parents {
		rawShorts := children[p.ID.Bytes]
		shorts := make([]windowView, 0, len(rawShorts))
		for _, sh := range rawShorts {
			shorts = append(shorts, windowView{ListContextWindowsForVideoRow: sh, ContentKind: windowContentKind(sh, labels)})
		}
		out = append(out, nestedContextWindow{ListContextWindowsForVideoRow: p, ContentKind: windowContentKind(p, labels), Shorts: shorts})
	}
	return out
}

func windowContentKind(w *db.ListContextWindowsForVideoRow, labels []showseg.RangeLabel) string {
	if isAdWindow(w, labels) {
		return "ad_read"
	}
	return "talk"
}

type boundaryArgs struct {
	VideoID       string  `json:"video_id"`
	Start         jsnum.F `json:"start"`
	End           jsnum.F `json:"end"`
	RadiusSeconds jsnum.F `json:"radius_seconds,omitempty"`
}

func suggestClipBoundaries(_ *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *boundaryArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(_ context.Context, _ *mcpsdk.CallToolRequest, args *boundaryArgs) (*mcpsdk.CallToolResult, any, error) {
		if _, err := parseUUID(args.VideoID); err != nil {
			return nil, nil, err
		}
		radius := float64(args.RadiusSeconds)
		if radius <= 0 {
			radius = 5
		}
		return jsonResult(boundaryPair(args.VideoID, float64(args.Start), float64(args.End), radius))
	}
}

func boundaryPair(videoID string, start, end, radius float64) map[string]any {
	data, err := os.ReadFile(filepath.Join("/downloads", videoID, "waveform", "peaks.i16"))
	if err != nil {
		return map[string]any{"quality": "cue", "start": []any{map[string]any{"time_seconds": start}}, "end": []any{map[string]any{"time_seconds": end}}}
	}
	peaks := waveform.DecodeI16LE(data)
	return map[string]any{"quality": "waveform", "start": waveform.Suggest(peaks, .1, start, radius, 30, 3), "end": waveform.Suggest(peaks, .1, end, radius, 30, 3)}
}

type createContextArgs struct {
	VideoID     string          `json:"video_id"`
	Start       float64         `json:"start"`
	End         float64         `json:"end"`
	Title       string          `json:"title"`
	Summary     string          `json:"summary,omitempty"`
	Topics      []string        `json:"topics,omitempty"`
	Entities    []string        `json:"entities,omitempty"`
	Evidence    json.RawMessage `json:"evidence,omitempty"`
	SourceQuery string          `json:"source_query,omitempty"`
}

func createContextWindowMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *createContextArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *createContextArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		video, err := dbc.Queries(ctx).GetVideoByID(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if err := contextwindow.ValidateForVideo(args.Start, args.End, args.Title, video); err != nil {
			return nil, nil, err
		}
		evidence := args.Evidence
		if len(evidence) == 0 {
			evidence = json.RawMessage(`[]`)
		}
		if args.Topics == nil {
			args.Topics = []string{}
		}
		if args.Entities == nil {
			args.Entities = []string{}
		}
		row, err := dbc.Queries(ctx).CreateContextWindow(ctx, &db.CreateContextWindowParams{VideoID: id, StartTs: args.Start, EndTs: args.End, Title: strings.TrimSpace(args.Title), Summary: args.Summary, Topics: args.Topics, Entities: args.Entities, Origin: "mcp", SourceQuery: args.SourceQuery, TranscriptCueEvidence: evidence, BoundaryQuality: "cue", CreatedBy: tokenFrom(ctx).UserID})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(row)
	}
}

type updateContextArgs struct {
	ContextWindowID string   `json:"context_window_id"`
	Start           *float64 `json:"start,omitempty"`
	End             *float64 `json:"end,omitempty"`
	Title           *string  `json:"title,omitempty"`
	Summary         *string  `json:"summary,omitempty"`
	Topics          []string `json:"topics,omitempty"`
	Entities        []string `json:"entities,omitempty"`
}

func updateContextWindowMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *updateContextArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *updateContextArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(a.ContextWindowID)
		if err != nil {
			return nil, nil, err
		}
		row, err := contextwindow.Edit(ctx, dbc, id, contextwindow.Patch{Start: a.Start, End: a.End, Title: a.Title, Summary: a.Summary, Topics: a.Topics, Entities: a.Entities})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(row)
	}
}

type indexCatalogArgs struct {
	ID      string `json:"channel_id"`
	Refresh bool   `json:"refresh,omitempty"`
}

func indexChannelCatalogMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *indexCatalogArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *indexCatalogArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		resolved, err := lookupChannel(ctx, dbc.Queries(ctx), args.ID)
		if err != nil {
			return nil, nil, err
		}
		if resolved.Row == nil {
			return nil, nil, fmt.Errorf("channel row required")
		}
		rows, err := catalog.IndexChannel(ctx, dbc.Queries(ctx), resolved.Row, tokenFrom(ctx).UserID, args.Refresh)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(rows)
	}
}

type indexCreatorCatalogArgs struct {
	CreatorID string `json:"creator_id"`
	Refresh   bool   `json:"refresh,omitempty"`
}

func indexCreatorCatalogMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *indexCreatorCatalogArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *indexCreatorCatalogArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(args.CreatorID)
		if err != nil {
			return nil, nil, err
		}
		rows, err := catalog.IndexCreator(ctx, dbc.Queries(ctx), id, tokenFrom(ctx).UserID, args.Refresh)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(rows)
	}
}

type planSegmentInput struct {
	VideoID            string  `json:"video_id"`
	Start              float64 `json:"start"`
	End                float64 `json:"end"`
	ContextWindowID    string  `json:"context_window_id,omitempty" jsonschema:"Existing context window UUID. Omit when none was returned; never send the string null."`
	MatchEvidence      any     `json:"match_evidence,omitempty" jsonschema:"JSON evidence object copied from candidate.segment.match_evidence; preserve text, timestamp, and language."`
	SelectionRationale string  `json:"selection_rationale,omitempty"`
}
type savePlanArgs struct {
	Title             string             `json:"title"`
	CreatorID         string             `json:"creator_id,omitempty"`
	Query             string             `json:"query"`
	Segments          []planSegmentInput `json:"segments"`
	SortChronological bool               `json:"sort_chronological,omitempty" jsonschema:"Order segments by upload date then timestamp"`
	MergeNearby       bool               `json:"merge_nearby,omitempty" jsonschema:"Merge same-video segments within 15 seconds"`
}

func optionalUUID(value string) (pgtype.UUID, error) {
	if strings.TrimSpace(value) == "" {
		return pgtype.UUID{}, nil
	}
	return parseUUID(value)
}

// Even a bounded context query labels ranges from the full stored transcript.
// A day-long stream with word timestamps can exceed 8 MiB.
const maxTranscriptCueBytes = 32 << 20

func decodeTranscriptCues(raw []byte) ([]captions.Cue, error) {
	if len(raw) > maxTranscriptCueBytes {
		return nil, fmt.Errorf("transcript cues exceed %d bytes", maxTranscriptCueBytes)
	}
	var cues []captions.Cue
	if err := json.Unmarshal(raw, &cues); err != nil {
		return nil, err
	}
	return cues, nil
}

// matchedCueEvidence anchors a match to its first contributing cue, before adding surrounding context.
func matchedCueEvidence(cues []captions.Cue, index int, compiled search.Result) string {
	for end := index + 1; end <= len(cues) && end <= index+3; end++ {
		text := captions.PlainText(cues[index:end])
		if !compiled.Match(text) {
			continue
		}
		if end > index+1 && compiled.Match(captions.PlainText(cues[index+1:end])) {
			return ""
		}
		return text
	}
	return ""
}
