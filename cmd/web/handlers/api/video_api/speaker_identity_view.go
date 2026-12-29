package video_api

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func verifiedSpeakerIdentity(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, expectedSource string) (speakeridentity.State, bool, string, string) {
	return verifySpeakerState(ctx, dbc, video, expectedSource, speakeridentity.Load)
}

func verifiedTranscriptIdentity(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, expectedSource string) (speakeridentity.State, bool, string, string) {
	return verifySpeakerState(ctx, dbc, video, expectedSource, speakeridentity.LoadForTranscript)
}

func verifySpeakerState(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, expectedSource string, load func(context.Context, *db.Queries, pgtype.UUID) (speakeridentity.State, error)) (speakeridentity.State, bool, string, string) {
	var empty speakeridentity.State
	if dbc == nil || video == nil || !video.ID.Valid {
		return empty, false, "unverified", "Speaker identities are unavailable."
	}
	current := currentLocalAudioFingerprint(video)
	if current == "" {
		return empty, false, "unverified", "Speaker identities are hidden because the archived media cannot be verified locally."
	}
	state, err := load(ctx, dbc.Queries(ctx), video.ID)
	if err != nil {
		return empty, false, "invalid", "Could not load speaker identities: " + err.Error()
	}
	if state.SourceFingerprint == "" {
		if len(state.Turns) == 0 {
			return state, false, "missing", "No current speaker diarization is available."
		}
		return state, false, "unverified", "Speaker identities are hidden because the diarization source is unverified."
	}
	if state.SourceFingerprint != current || (expectedSource != "" && expectedSource != state.SourceFingerprint) {
		return state, false, "stale", "Speaker identities are hidden because the diarization source is stale."
	}
	return state, true, "succeeded", ""
}

func speakerIdentitySourceVerified(stored, current, expected string) bool {
	return strings.TrimSpace(stored) != "" &&
		strings.TrimSpace(current) != "" &&
		stored == current &&
		(strings.TrimSpace(expected) == "" || expected == stored)
}

func speakerBadge(state speakeridentity.State, raw string, colors map[string]string) components.SpeakerBadge {
	label := normalizeAudioSpeaker(raw)
	identity, mapped := state.Identities[strings.TrimSpace(raw)]
	badge := components.SpeakerBadge{Speaker: label}
	if mapped {
		badge.DisplayName = strings.TrimSpace(identity.DisplayName)
		if badge.DisplayName == "" {
			badge.DisplayName = strings.TrimSpace(identity.CreatorName)
		}
		if badge.DisplayName == "" {
			badge.DisplayName = strings.TrimSpace(identity.WikiTitle)
		}
		badge.PersonID = strings.TrimSpace(identity.PersonID)
		if color := strings.TrimSpace(colors[badge.PersonID]); color != "" {
			badge.Color = color
		}
		badge.CreatorURL = strings.TrimSpace(identity.CreatorURL)
		badge.WikiURL = strings.TrimSpace(identity.WikiURL)
		badge.IsVoiceMatch = identity.IsAuto
		badge.MatchScore = identity.MatchScore
	}
	return badge
}

func speakerBadges(state speakeridentity.State, labels []string, colors map[string]string) []components.SpeakerBadge {
	seen := make(map[string]struct{}, len(labels))
	out := make([]components.SpeakerBadge, 0, len(labels))
	for _, label := range labels {
		label = normalizeAudioSpeaker(label)
		if _, ok := seen[label]; ok {
			continue
		}
		seen[label] = struct{}{}
		out = append(out, speakerBadge(state, label, colors))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Speaker) < strings.ToLower(out[j].Speaker)
	})
	return out
}

func speakerRangeLabels(turns []analysistimeline.Turn, start, end float64) []string {
	labels := speakeridentity.SpeakersInRange(turns, start, end)
	seen := make(map[string]struct{}, len(labels)+1)
	for i := range labels {
		labels[i] = normalizeAudioSpeaker(labels[i])
		seen[labels[i]] = struct{}{}
	}
	for _, turn := range turns {
		if strings.TrimSpace(turn.Speaker) == "" && turn.Start < end && turn.End > start {
			seen["anonymous"] = struct{}{}
			break
		}
	}
	out := make([]string, 0, len(seen))
	for label := range seen {
		out = append(out, label)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out
}

// speakerStateColors loads people.color for the people named on state.
// A lookup error leaves the hashed swatch in place.
func speakerStateColors(ctx context.Context, dbc *db.DatabaseConnection, state speakeridentity.State) map[string]string {
	if dbc == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(state.Identities))
	ids := make([]string, 0, len(state.Identities))
	for _, identity := range state.Identities {
		id := strings.TrimSpace(identity.PersonID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	colors, err := loadSpeakerPersonColors(ctx, dbc, ids)
	if err != nil || len(colors) == 0 {
		return nil
	}
	return colors
}

func transcriptSpeakerBadges(cues []components.TranscriptCue, state speakeridentity.State, colors map[string]string) []components.TranscriptCue {
	timelineCues := make([]analysistimeline.Cue, 0, len(cues))
	for i, cue := range cues {
		timelineCues = append(timelineCues, analysistimeline.Cue{ID: i, Start: cue.Start, End: cue.End, Text: cue.Text})
	}
	attributed := speakeridentity.AttributeSpeakers(timelineCues, state.Turns)
	out := append([]components.TranscriptCue(nil), cues...)
	for i, cue := range attributed {
		out[i].Speakers = speakerBadges(state, cue.Speakers, colors)
	}
	return out
}

// transcriptIdentityRefreshPage keeps identity-save patches within the same
// row budget as the transcript's initial render. The transcript can contain
// thousands of cues, but one speaker edit should never put them all in the DOM.
func transcriptIdentityRefreshPage(cues []components.TranscriptCue, turns []analysistimeline.Turn) transcriptPage {
	return transcriptWindow(cues, turns, 0, transcriptPageSizeDefault)
}

func contextSpeakerBadges(rows []*db.ListContextWindowsForVideoRow, state speakeridentity.State, colors map[string]string) map[string][]components.SpeakerBadge {
	out := make(map[string][]components.SpeakerBadge, len(rows))
	for _, row := range rows {
		if row == nil || !row.ID.Valid {
			continue
		}
		labels := speakerRangeLabels(state.Turns, row.StartTs, row.EndTs)
		if len(labels) > 0 {
			out[row.ID.String()] = speakerBadges(state, labels, colors)
		}
	}
	return out
}

func contextSpeakerNames(rows []*db.ListContextWindowsForVideoRow, state speakeridentity.State) map[string][]string {
	out := make(map[string][]string, len(rows))
	for _, row := range rows {
		if row == nil || !row.ID.Valid {
			continue
		}
		for _, label := range speakerRangeLabels(state.Turns, row.StartTs, row.EndTs) {
			name := strings.TrimSpace(state.Label(label).DisplayName)
			if name != "" {
				out[row.ID.String()] = append(out[row.ID.String()], name)
			}
		}
	}
	return out
}

const speakerIdentityWikiOptionsLimit int32 = 60

func speakerIdentityOptions(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, selectedCreatorID, selectedTree, selectedSlug string) ([]templates.AudioCreatorOption, []templates.AudioWikiOption, error) {
	if dbc == nil || video == nil || !video.ID.Valid {
		return nil, nil, fmt.Errorf("video or database is unavailable")
	}
	q := dbc.Queries(ctx)
	creators, err := q.ListCreators(ctx)
	if err != nil {
		return nil, nil, err
	}
	creatorOptions := make([]templates.AudioCreatorOption, 0, len(creators))
	for _, creator := range creators {
		if creator != nil && creator.ID.Valid {
			creatorOptions = append(creatorOptions, templates.AudioCreatorOption{ID: creator.ID.String(), Name: creator.Name})
		}
	}
	if selectedCreatorID = strings.TrimSpace(selectedCreatorID); selectedCreatorID != "" {
		found := false
		for _, option := range creatorOptions {
			if option.ID == selectedCreatorID {
				found = true
				break
			}
		}
		if !found {
			var id pgtype.UUID
			if id.Scan(selectedCreatorID) == nil && id.Valid {
				if historical, getErr := q.GetCreator(ctx, id); getErr == nil && historical != nil {
					creatorOptions = append(creatorOptions, templates.AudioCreatorOption{ID: historical.ID.String(), Name: historical.Name + " (archived identity)"})
				}
			}
		}
	}
	wikiOptions, err := speakerIdentityWikiOptions(ctx, dbc, video, "", selectedTree, selectedSlug)
	return creatorOptions, wikiOptions, err
}

func speakerIdentityWikiOptions(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, query, selectedTree, selectedSlug string) ([]templates.AudioWikiOption, error) {
	if dbc == nil || video == nil || !video.ID.Valid {
		return nil, fmt.Errorf("video or database is unavailable")
	}
	q := dbc.Queries(ctx)
	tenant, err := q.GetSpeakerIdentityVideoTenant(ctx, video.ID)
	if err != nil {
		return nil, err
	}
	rows, err := q.SearchSpeakerIdentityWikiOptions(ctx, &db.SearchSpeakerIdentityWikiOptionsParams{
		TenantID: tenant, Query: strings.TrimSpace(query), SelectedTree: strings.TrimSpace(selectedTree),
		SelectedSlug: strings.TrimSpace(selectedSlug), PageLimit: speakerIdentityWikiOptionsLimit,
	})
	if err != nil {
		return nil, err
	}
	options := make([]templates.AudioWikiOption, 0, len(rows))
	for _, row := range rows {
		if row != nil {
			options = append(options, templates.AudioWikiOption{Tree: row.Tree, Slug: row.Slug, Title: row.Title})
		}
	}
	return options, nil
}

func patchSpeakerIdentitySurfaces(c echo.Context, dbc *db.DatabaseConnection, sse *datastar.ServerSentEventGenerator, identitySpeaker string) error {
	videoID, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	video, err := common.RequireVideo(c, dbc.Queries(ctx), videoID, plugin.ActionVideoRead)
	if err != nil {
		return err
	}
	audioView, err := buildAudioAnalysisView(ctx, dbc, video, "", "1", identitySpeaker, true)
	if err != nil {
		return err
	}
	if err := patchAudioAnalysis(sse, audioView); err != nil {
		return err
	}
	if err := patchAudioIdentitySignals(sse, audioView); err != nil {
		return err
	}
	if err := sse.PatchElements(transcriptIndexRevElement(), datastar.WithSelectorID("transcript-index-rev")); err != nil {
		return err
	}
	contextView, err := buildContextWindowView(ctx, dbc, video, videoID, c.QueryParam("start"), c.QueryParam("end"), c.QueryParam("q"))
	if err != nil {
		return err
	}
	return patchContextWindows(sse, videoID.String(), contextView.Rows, contextView.TopicChips, contextView.Neighbors, contextView.SpeakerAttribution)
}

func patchAudioIdentitySignals(sse *datastar.ServerSentEventGenerator, view templates.AudioAnalysisView) error {
	patch, err := json.Marshal(map[string]any{
		"identitySpeaker":           view.IdentitySpeaker,
		"identityDisplayName":       view.IdentityDisplayName,
		"identityCreatorID":         view.IdentityCreatorID,
		"identityPersonID":          view.IdentityPersonID,
		"identityPersonColor":       view.IdentityPersonColor,
		"identityWikiTree":          view.IdentityWikiTree,
		"identityWikiSlug":          view.IdentityWikiSlug,
		"identityWikiSelection":     view.IdentityWikiSelection,
		"identityWikiQuery":         "",
		"identitySourceFingerprint": view.SourceFingerprint,
		"identityTurnHash":          view.TurnHash,
		"speakerIdentityError":      view.IdentityError,
		"voiceProfileError":         view.VoiceProfileError,
		"voiceProfileNotice":        "",
		"voiceEligibility":          view.IdentityEligibility,
		"voiceEligibilityDirty":     false,
		"identityDirty":             false,
	})
	if err != nil {
		return err
	}
	return sse.PatchSignals(patch)
}

func patchAudioAnalysis(sse *datastar.ServerSentEventGenerator, view templates.AudioAnalysisView) error {
	return sse.PatchElementTempl(templates.WatchAudioAnalysis(view))
}

func patchTranscriptList(sse *datastar.ServerSentEventGenerator, cues []components.TranscriptCue, status string) error {
	return sse.PatchElementTempl(components.TranscriptList(cues, status), datastar.WithSelectorID("transcript-list-inner"))
}

func patchContextWindows(sse *datastar.ServerSentEventGenerator, videoID string, rows []*db.ListContextWindowsForVideoRow, topicChips map[string][]templates.TopicChip, neighbors []templates.TopicNeighbor, attribution components.SpeakerAttribution) error {
	return sse.PatchElementTempl(templates.WatchContextWindows(videoID, rows, topicChips, neighbors, attribution))
}
