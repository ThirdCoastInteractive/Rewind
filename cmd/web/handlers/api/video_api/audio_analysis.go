package video_api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

const audioAnalysisPageSize = 100

// errSpeakerTurnsOutside means every stored turn starts at or after the video duration.
var errSpeakerTurnsOutside = errors.New("every saved turn falls outside this video")

// HandleAudioAnalysis returns generated speaker turns and sound events for one video.
func HandleAudioAnalysis(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		video, err := common.RequireVideo(c, dbc.Queries(ctx), videoID, plugin.ActionVideoRead)
		if err != nil {
			return err
		}
		_, writeErr := common.RequireVideo(c, dbc.Queries(ctx), videoID, plugin.ActionVideoWrite)
		view, err := buildAudioAnalysisView(ctx, dbc, video, c.QueryParam("speaker"), c.QueryParam("page"), c.QueryParam("identity_speaker"), writeErr == nil)
		if err != nil {
			return err
		}
		view.HiddenOpen = c.QueryParam("hidden_open") == "1"

		if c.QueryParam("render") == "1" {
			sse := datastar.NewSSE(c.Response(), c.Request())
			if err := patchAudioAnalysis(sse, view); err != nil {
				return err
			}
			if c.QueryParam("identity_switch") == "1" {
				return patchAudioIdentitySignals(sse, view)
			}
			return nil
		}
		return c.JSON(http.StatusOK, view)
	}
}

func buildAudioAnalysisView(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, speakerFilter, pageRaw, identitySpeaker string, canEdit bool) (templates.AudioAnalysisView, error) {
	videoID := video.ID
	view := templates.AudioAnalysisView{
		IngestOpen: video.IngestOpen,
		VideoID:    videoID.String(), SpeakerStatus: "missing", AudioStatus: "missing",
		SpeakerTurns: []templates.AudioSpeakerTurn{}, SpeakerLabels: []string{}, Events: []templates.AudioSoundEvent{},
		Identities: map[string]components.SpeakerBadge{}, Page: 1, PageCount: 1,
		VoiceProfiles:              map[string]templates.AudioVoiceProfile{},
		CanManageSpeakerVisibility: canEdit,
	}
	currentFingerprint := currentLocalAudioFingerprint(video)
	q := dbc.Queries(ctx)
	speakerRow, err := q.GetSpeakerTurns(ctx, videoID)
	speakerSourceFingerprint := ""
	speakerTurns := []templates.AudioSpeakerTurn{}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		view.SpeakerStatus = "missing"
	case err != nil:
		view.SpeakerStatus = "invalid"
		view.SpeakerError = "Could not load speaker analysis: " + err.Error()
	default:
		view.SpeakerModel = speakerRow.Model
		speakerSourceFingerprint = speakerRow.SourceFingerprint
		view.VisibilitySourceFingerprint = speakerRow.SourceFingerprint
		view.VisibilityTurnHash = speakerRow.TurnHash
		view.CanManageSpeakerVisibility = canEdit && audioSpeakerVisibilityScopeValid(view.VisibilitySourceFingerprint, view.VisibilityTurnHash)
		limit := video.DurationSeconds
		if video.IngestOpen && video.PlayableThrough != nil {
			seconds := int32(math.Ceil(*video.PlayableThrough))
			limit = &seconds
		}
		decoded, decodeErr := decodeAudioSpeakerTurns(speakerRow.Turns, limit)
		if errors.Is(decodeErr, errSpeakerTurnsOutside) {
			view.SpeakerStatus = "missing"
			view.SpeakerError = decodeErr.Error()
		} else if decodeErr != nil {
			view.SpeakerStatus = "invalid"
			view.SpeakerError = decodeErr.Error()
		} else {
			speakerTurns = decoded
			view.SpeakerStatus, view.SpeakerError = analysisFreshness(speakerRow.SourceFingerprint, currentFingerprint)
		}
	}

	allLabels := audioSpeakerLabels(speakerTurns)
	hiddenSpeakers, err := q.ListHiddenAudioSpeakers(ctx, &db.ListHiddenAudioSpeakersParams{
		VideoID: videoID, SourceFingerprint: view.VisibilitySourceFingerprint, TurnHash: view.VisibilityTurnHash,
	})
	if err != nil {
		return view, fmt.Errorf("load hidden speakers: %w", err)
	}
	view.HiddenSpeakers = hiddenSpeakers
	hiddenSet := make(map[string]struct{}, len(hiddenSpeakers))
	for _, speaker := range hiddenSpeakers {
		hiddenSet[strings.ToLower(normalizeAudioSpeaker(speaker))] = struct{}{}
	}
	visibleTurns := filterHiddenAudioSpeakerTurns(speakerTurns, hiddenSet)
	view.SpeakerLabels = audioSpeakerLabels(visibleTurns)
	view.SpeakerCount = len(view.SpeakerLabels)
	view.TurnCount = len(visibleTurns)
	speakerFilter = resetHiddenAudioSpeakerFilter(speakerFilter, hiddenSet)
	view.SelectedSpeaker, err = requestedAudioSpeaker(speakerFilter, view.SpeakerLabels)
	if err != nil {
		return view, echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	page, pageErr := requestedAudioPage(pageRaw)
	if pageErr != nil {
		return view, echo.NewHTTPError(http.StatusBadRequest, "page must be a positive integer")
	}
	view.SpeakerTurns, view.Page, view.PageCount = pageAudioSpeakerTurns(visibleTurns, view.SelectedSpeaker, page)
	attachPagedSpeakerTurnText(ctx, dbc, videoID, view.SpeakerTurns)

	identitySpeaker = strings.TrimSpace(identitySpeaker)
	if identitySpeaker == "" && len(allLabels) > 0 {
		identitySpeaker = allLabels[0]
	}
	if identitySpeaker != "" {
		identitySpeaker = normalizeAudioSpeaker(identitySpeaker)
		known := false
		for _, label := range allLabels {
			if strings.EqualFold(label, identitySpeaker) {
				known = true
				break
			}
		}
		if !known {
			return view, echo.NewHTTPError(http.StatusBadRequest, "speaker must match an available speaker label")
		}
	}
	view.IdentitySpeaker = identitySpeaker
	if view.SpeakerStatus == "succeeded" {
		identityState, verified, _, identityErr := verifiedSpeakerIdentity(ctx, dbc, video, speakerSourceFingerprint)
		view.IdentityError = identityErr
		if verified {
			view.SourceFingerprint = identityState.SourceFingerprint
			view.TurnHash = identityState.TurnHash
			personIDs, personErr := loadSpeakerIdentityPersonIDs(ctx, dbc, videoID, identityState.SourceFingerprint, identityState.TurnHash)
			if personErr != nil && view.IdentityError == "" {
				view.IdentityError = "Could not load speaker identity choices: " + personErr.Error()
			}
			if personIDs == nil {
				personIDs = map[string]string{}
			}
			personColorIDs := append([]string{}, personIDValues(personIDs)...)
			for _, identity := range identityState.Identities {
				personColorIDs = append(personColorIDs, identity.PersonID)
			}
			colors, colorErr := loadSpeakerPersonColors(ctx, dbc, personColorIDs)
			if colorErr != nil && view.IdentityError == "" {
				view.IdentityError = "Could not load speaker colors: " + colorErr.Error()
			}
			if colors == nil {
				colors = map[string]string{}
			}
			for _, label := range allLabels {
				view.Identities[label] = speakerBadge(identityState, label, colors)
				personID := personIDs[label]
				if personID == "" {
					continue
				}
				profile, found, profileErr := loadSpeakerVoiceProfile(ctx, dbc, videoID, label)
				if profileErr != nil {
					view.VoiceProfileError = "Could not load voice reference status."
				} else if found {
					profile.PersonID = personID
					profile.CreatorID = personID
					view.VoiceProfiles[label] = profile
					if strings.EqualFold(label, identitySpeaker) {
						view.IdentityEligibility = profile.Eligibility
						view.IdentityHasVoiceProfile = true
					}
				}
			}
			for i := range view.SpeakerTurns {
				view.SpeakerTurns[i].Identity = speakerBadge(identityState, view.SpeakerTurns[i].Speaker, colors)
			}
			if identitySpeaker != "" {
				personID := personIDs[identitySpeaker]
				view.IdentityPersonID = personID
				view.IdentityCreatorID = personID
				view.IdentityPersonColor = strings.TrimSpace(colors[personID])
				identity, mapped := identityState.Identities[identitySpeaker]
				view.CanEnrollVoiceProfile = personID != "" && (!mapped || !identity.IsAuto)
				if mapped {
					view.IdentityDisplayName = identity.DisplayName
					view.IdentityWikiTree = identity.WikiTree
					view.IdentityWikiSlug = identity.WikiSlug
					view.IdentityWikiSelection = identity.WikiTree + "|" + identity.WikiSlug
				} else {
					view.IdentityWikiSelection = "|"
				}
			}
			view.CanEdit = canEdit
			if view.CanEdit {
				if view.IdentitySpeaker != "" {
					view.PersonColorSwatches = personSwatchesForIdentity(ctx, dbc)
				}
				people, peopleErr := listSpeakerIdentityPeople(ctx, dbc, view.IdentityPersonID)
				if peopleErr != nil {
					view.IdentityError = "Could not load speaker identity choices: " + peopleErr.Error()
				} else {
					view.PersonOptions = people
					fillIdentityWikiFromPerson(&view)
				}
				wiki, wikiErr := speakerIdentityWikiOptions(ctx, dbc, video, "", view.IdentityWikiTree, view.IdentityWikiSlug)
				if wikiErr != nil {
					view.IdentityError = "Could not load speaker identity choices: " + wikiErr.Error()
				} else {
					view.WikiOptions = wiki
				}
			}
		}
	} else if view.SpeakerStatus == "stale" || view.SpeakerStatus == "unverified" {
		view.IdentityError = "Speaker identities are hidden because the speaker analysis is stale or unverified."
	}

	set, err := q.GetLatestAudioEventSet(ctx, videoID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		view.AudioStatus = "missing"
	case err != nil:
		view.AudioStatus = "invalid"
		view.AudioError = "Could not load audio-event analysis: " + err.Error()
	default:
		view.AudioModel = set.ModelDigest
		view.AudioStatus, view.AudioError, view.Events, view.CoverageStart, view.CoverageEnd = loadAudioEventView(ctx, q, set, currentFingerprint)
	}
	if jobs, jobErr := q.ListMLJobsForVideo(ctx, videoID); jobErr == nil {
		states := make([]analysisJobState, 0, len(jobs))
		for _, job := range jobs {
			if job == nil {
				continue
			}
			states = append(states, analysisJobState{Kind: job.Kind, Status: job.Status, LastError: job.LastError})
		}
		view.SpeakerStatus, view.SpeakerError = analysisStatusWithJob(view.SpeakerStatus, view.SpeakerError, plugin.KindDiarize, states)
		view.AudioStatus, view.AudioError = analysisStatusWithJob(view.AudioStatus, view.AudioError, plugin.KindAudioEvents, states)
	}
	var duration float64
	if video.IngestOpen && video.PlayableThrough != nil {
		duration = *video.PlayableThrough
	} else if video.DurationSeconds != nil && *video.DurationSeconds > 0 {
		duration = float64(*video.DurationSeconds)
	}
	names := map[string]string{}
	for label, badge := range view.Identities {
		if name := strings.TrimSpace(badge.DisplayName); name != "" {
			names[label] = name
		}
	}
	// Timeline grouping uses only the same verified identities shown on the raw
	// turn list. Keep every original cluster label and timestamp intact.
	// pageAudioSpeakerTurns copied the turn values, so the page needs the color too.
	assignSpeakerTurnIdentityAndColor(visibleTurns, view.Identities)
	assignSpeakerTurnIdentityAndColor(view.SpeakerTurns, view.Identities)
	windows, truncated := loadSpeechSentimentWindows(ctx, dbc, videoID)
	view.Duration = duration
	view.Lanes, view.SentimentNote = templates.BuildAudioLanes(duration, visibleTurns, names, view.Events, windows)
	view.SpeakerStats = templates.BuildSpeakerStats(visibleTurns, names)
	view.EventStats = templates.BuildEventStats(view.Events)
	view.Tone = templates.BuildAudioTone(windows)
	view.Moments = templates.BuildAudioMoments(view.Events, windows)
	if truncated && view.SentimentNote == "" {
		view.SentimentNote = "Sentiment marks are sampled across the full video."
	}
	return view, nil
}

func filterHiddenAudioSpeakerTurns(turns []templates.AudioSpeakerTurn, hidden map[string]struct{}) []templates.AudioSpeakerTurn {
	visible := make([]templates.AudioSpeakerTurn, 0, len(turns))
	for _, turn := range turns {
		speaker := strings.ToLower(normalizeAudioSpeaker(turn.Speaker))
		if _, isHidden := hidden[speaker]; isHidden {
			continue
		}
		visible = append(visible, turn)
	}
	return visible
}

func resetHiddenAudioSpeakerFilter(filter string, hidden map[string]struct{}) string {
	if _, isHidden := hidden[strings.ToLower(normalizeAudioSpeaker(filter))]; isHidden {
		return ""
	}
	return filter
}

type analysisJobState struct {
	Kind, Status, LastError string
}

// analysisStatusWithJob replaces a missing or stale result with the live job
// state so the page shows that opening the video already queued the work.
func analysisStatusWithJob(current, detail, kind string, jobs []analysisJobState) (string, string) {
	if current == "succeeded" || (current == "invalid" && strings.TrimSpace(detail) != "") {
		return current, detail
	}
	rank := map[string]int{"processing": 5, "queued": 4, "retry_wait": 3, "waiting_assets": 2, "waiting_model": 1}
	bestStatus := ""
	bestRank := 0
	failed := ""
	seenFailed := false
	for _, job := range jobs {
		if job.Kind != kind {
			continue
		}
		if r := rank[job.Status]; r > bestRank {
			bestRank = r
			bestStatus = job.Status
		}
		if !seenFailed && job.Status == "failed" {
			seenFailed = true
			failed = strings.TrimSpace(job.LastError)
		}
	}
	if bestStatus != "" {
		return bestStatus, ""
	}
	if seenFailed {
		if failed == "" {
			failed = "The last attempt failed."
		}
		return "failed", failed
	}
	return current, detail
}

// speechSentimentCap is how many stored score windows the analysis panel
// holds. The timeline draws at most 240 marks. A video over the cap is
// sampled across its whole duration. Cutting off at the first rows made an
// eight-hour episode look like tone stopped after a few hours.
const speechSentimentCap = 8000

// keepSentimentSample matches the speech_scores filter in
// loadSpeechSentimentWindows. n and total are 1-based row numbers.
func keepSentimentSample(n, total, cap int) bool {
	if cap < 1 || total <= cap {
		return true
	}
	if n == 1 || n == total {
		return true
	}
	stride := (total + cap - 1) / cap
	if stride < 1 {
		stride = 1
	}
	return n%stride == 0
}

func loadSpeechSentimentWindows(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) ([]templates.AudioSentimentWindow, bool) {
	rows, err := sqlcQueries(dbc.Pool).AudioAnalysisLoadSpeechSentimentWindowsArgs(ctx, videoID, speechSentimentCap)
	if err != nil {
		slog.Error("load speech sentiment windows", "error", err)
		return nil, false
	}
	var out []templates.AudioSentimentWindow
	truncated := false
	for _, sqlcRow := range rows {
		var start, end, score float64
		var total int
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&start, sqlcRow.StartTs); err != nil {
				return err
			}
			if err := sqlcAssign(&end, sqlcRow.EndTs); err != nil {
				return err
			}
			if err := sqlcAssign(&score, sqlcRow.Sentiment); err != nil {
				return err
			}
			if err := sqlcAssign(&total, sqlcRow.Total); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return out, false
		}
		if total > speechSentimentCap {
			truncated = true
		}
		out = append(out, templates.AudioSentimentWindow{Start: start, End: end, Score: score})
	}
	if err != nil {
		return out, false
	}
	return out, truncated
}

func decodeAudioSpeakerTurns(raw []byte, duration *int32) ([]templates.AudioSpeakerTurn, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || !strings.HasPrefix(trimmed, "[") {
		return nil, fmt.Errorf("speaker analysis contains invalid turn data")
	}
	var input []diarize.Turn
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, fmt.Errorf("speaker analysis contains invalid turn data: %w", err)
	}
	original := len(input)
	input = diarize.ClampTurns(input, duration)
	if original > 0 && len(input) == 0 {
		return nil, errSpeakerTurnsOutside
	}
	validation := analysistimeline.Timeline{Turns: make([]analysistimeline.Turn, 0, len(input))}
	out := make([]templates.AudioSpeakerTurn, 0, len(input))
	for _, turn := range input {
		validation.Turns = append(validation.Turns, analysistimeline.Turn{Start: turn.Start, End: turn.End, Speaker: turn.Speaker})
		out = append(out, templates.AudioSpeakerTurn{Start: turn.Start, End: turn.End, Speaker: normalizeAudioSpeaker(turn.Speaker)})
	}
	if err := analysistimeline.Validate(&validation); err != nil {
		return nil, fmt.Errorf("speaker analysis contains invalid turn data: %w", err)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Start == out[j].Start {
			return out[i].End < out[j].End
		}
		return out[i].Start < out[j].Start
	})
	return out, nil
}

func requestedAudioSpeaker(raw string, labels []string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	selected := normalizeAudioSpeaker(raw)
	for _, label := range labels {
		if strings.EqualFold(label, selected) {
			return selected, nil
		}
	}
	return "", fmt.Errorf("speaker must match an available speaker label")
}

func normalizeAudioSpeaker(value string) string {
	value = strings.TrimSpace(value)
	switch strings.ToLower(value) {
	case "", "anonymous", "unknown", "unidentified", "speaker_unknown":
		return "anonymous"
	default:
		return value
	}
}

func audioSpeakerLabels(turns []templates.AudioSpeakerTurn) []string {
	seen := make(map[string]struct{}, len(turns))
	for _, turn := range turns {
		seen[normalizeAudioSpeaker(turn.Speaker)] = struct{}{}
	}
	labels := make([]string, 0, len(seen))
	for label := range seen {
		labels = append(labels, label)
	}
	sort.Slice(labels, func(i, j int) bool { return strings.ToLower(labels[i]) < strings.ToLower(labels[j]) })
	return labels
}

func requestedAudioPage(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if strings.TrimSpace(raw) == "" {
		return 1, nil
	}
	page, err := strconv.Atoi(raw)
	if err != nil || page < 1 {
		return 0, fmt.Errorf("page must be positive")
	}
	return page, nil
}

func pageAudioSpeakerTurns(turns []templates.AudioSpeakerTurn, speaker string, page int) ([]templates.AudioSpeakerTurn, int, int) {
	if strings.TrimSpace(speaker) != "" {
		speaker = normalizeAudioSpeaker(speaker)
	}
	filtered := make([]templates.AudioSpeakerTurn, 0, len(turns))
	for _, turn := range turns {
		turn.Speaker = normalizeAudioSpeaker(turn.Speaker)
		if speaker == "" || strings.EqualFold(turn.Speaker, speaker) {
			filtered = append(filtered, turn)
		}
	}
	pageCount := (len(filtered) + audioAnalysisPageSize - 1) / audioAnalysisPageSize
	if pageCount < 1 {
		pageCount = 1
	}
	if page < 1 {
		page = 1
	}
	if page > pageCount {
		page = pageCount
	}
	start := (page - 1) * audioAnalysisPageSize
	if start >= len(filtered) {
		return []templates.AudioSpeakerTurn{}, page, pageCount
	}
	end := start + audioAnalysisPageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	return filtered[start:end], page, pageCount
}

func analysisFreshness(sourceFingerprint, currentFingerprint string) (string, string) {
	if strings.TrimSpace(sourceFingerprint) == "" {
		return "unverified", "No source fingerprint was recorded for this analysis."
	}
	if strings.TrimSpace(currentFingerprint) == "" {
		return "unverified", "Current archived media is not available locally to verify this analysis."
	}
	if sourceFingerprint != currentFingerprint {
		return "stale", "The archived media changed after this analysis was generated."
	}
	return "succeeded", ""
}

func loadAudioEventView(ctx context.Context, q *db.Queries, set *db.GetLatestAudioEventSetRow, currentFingerprint string) (string, string, []templates.AudioSoundEvent, float64, float64) {
	empty := []templates.AudioSoundEvent{}
	if set.Status != "succeeded" {
		return "invalid", "The latest audio-event analysis did not succeed.", empty, 0, 0
	}
	var coverage audioevents.Coverage
	if err := json.Unmarshal(set.Coverage, &coverage); err != nil {
		return "invalid", "Audio-event analysis contains invalid coverage data.", empty, 0, 0
	}
	rows, err := q.ListMediaEventsForSet(ctx, set.ID)
	if err != nil {
		return "invalid", "Could not load audio events: " + err.Error(), empty, coverage.Start, coverage.End
	}
	events := make([]templates.AudioSoundEvent, 0, len(rows))
	validation := audioevents.Result{Fingerprint: set.ModelDigest, SourceFingerprint: set.SourceFingerprint, Coverage: coverage}
	for _, row := range rows {
		event := templates.AudioSoundEvent{Start: row.StartTs, End: row.EndTs, Kind: row.Kind, ScorePeak: row.ScorePeak, ScoreMean: row.ScoreMean}
		events = append(events, event)
		validation.Events = append(validation.Events, audioevents.Event{Start: row.StartTs, End: row.EndTs, Kind: row.Kind, ScorePeak: row.ScorePeak, ScoreMean: row.ScoreMean})
	}
	if err := audioevents.Validate(validation); err != nil {
		return "invalid", "Audio-event analysis contains invalid data: " + err.Error(), empty, coverage.Start, coverage.End
	}
	status, message := analysisFreshness(set.SourceFingerprint, currentFingerprint)
	return status, message, events, coverage.Start, coverage.End
}

func currentLocalAudioFingerprint(video *db.Video) string {
	if video == nil || !video.ID.Valid {
		return ""
	}
	videoID := video.ID.String()
	paths := make([]string, 0, 1)
	stored := ""
	if video.VideoPath != nil {
		stored = strings.TrimSpace(*video.VideoPath)
		if filepath.IsAbs(stored) || filepath.VolumeName(stored) != "" {
			paths = append(paths, stored)
		}
	}
	blob := plugin.Blobs()
	if blob != nil {
		keys := streamKeys(videoID, stored)
		for _, key := range plugin.MasterKeys(videoID) {
			keys = append(keys, key)
		}
		for _, key := range keys {
			if path, ok := blob.LocalPath(key); ok {
				paths = append(paths, path)
			}
		}
	}
	seen := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		path = filepath.Clean(path)
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if video.IngestOpen && filepath.Clean(stored) == path {
			return diarize.LiveFingerprint(path)
		}
		fingerprint, err := audioevents.FingerprintFile(path)
		if err == nil && fingerprint != "" {
			return fingerprint
		}
	}
	return ""
}

func loadSpeakerIdentityPersonIDs(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, sourceFingerprint, turnHash string) (map[string]string, error) {
	out := map[string]string{}
	if dbc == nil || dbc.Pool == nil || !videoID.Valid || strings.TrimSpace(sourceFingerprint) == "" || strings.TrimSpace(turnHash) == "" {
		return out, nil
	}
	rows, err := sqlcQueries(dbc.Pool).AudioAnalysisLoadSpeakerIdentityPersonIDsArgs(ctx, videoID, sourceFingerprint, turnHash)
	if err != nil {
		return nil, err
	}
	for _, sqlcRow := range rows {
		var speaker, personID string
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&speaker, sqlcRow.Speaker); err != nil {
				return err
			}
			if err := sqlcAssign(&personID, sqlcRow.PersonID); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		speaker = strings.TrimSpace(speaker)
		out[speaker] = personID
		out[normalizeAudioSpeaker(speaker)] = personID
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

const speakerPersonWikiTreeSQL = `COALESCE(NULLIF(p.wiki_tree, ''), (SELECT tree FROM wiki_pages WHERE person_id = p.id ORDER BY tree, slug LIMIT 1), '')`

const speakerPersonWikiSlugSQL = `COALESCE(NULLIF(p.wiki_slug, ''), (SELECT slug FROM wiki_pages WHERE person_id = p.id ORDER BY tree, slug LIMIT 1), '')`

const speakerPersonColorSQL = `COALESCE(p.color, '')`

const speakerIdentityPeopleColumns = `p.id::text, p.name, ` + speakerPersonWikiTreeSQL + `, ` + speakerPersonWikiSlugSQL + `, ` + speakerPersonColorSQL

func listSpeakerIdentityPeople(ctx context.Context, dbc *db.DatabaseConnection, selectedID string) ([]templates.AudioPersonOption, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, fmt.Errorf("video or database is unavailable")
	}
	rows, err := sqlcQueries(dbc.Pool).SpeakerIdentityPeople(ctx)
	if err != nil {
		return nil, err
	}
	options := make([]templates.AudioPersonOption, 0)
	selectedID = strings.TrimSpace(selectedID)
	found := selectedID == ""
	for _, sqlcRow := range rows {
		var option templates.AudioPersonOption
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&option.ID, sqlcRow.PID); err != nil {
				return err
			}
			if err := sqlcAssign(&option.Name, sqlcRow.Name); err != nil {
				return err
			}
			if err := sqlcAssign(&option.WikiTree, sqlcRow.Coalesce); err != nil {
				return err
			}
			if err := sqlcAssign(&option.WikiSlug, sqlcRow.Coalesce_2); err != nil {
				return err
			}
			if err := sqlcAssign(&option.Color, sqlcRow.Color); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		option.WikiTree, option.WikiSlug = speakeridentity.CompleteWikiLink(option.WikiTree, option.WikiSlug)
		if option.ID == selectedID {
			found = true
		}
		options = append(options, option)
	}
	if err != nil {
		return nil, err
	}
	if found {
		return options, nil
	}
	var selected pgtype.UUID
	if selected.Scan(selectedID) != nil || !selected.Valid {
		return options, nil
	}
	var option templates.AudioPersonOption
	err = func() error {
		v, err := sqlcQueries(dbc.Pool).SpeakerIdentityPersonByIDArgs(ctx, selected)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&option.ID, v.PID); err != nil {
			return err
		}
		if err = sqlcAssign(&option.Name, v.Name); err != nil {
			return err
		}
		if err = sqlcAssign(&option.WikiTree, v.Coalesce); err != nil {
			return err
		}
		if err = sqlcAssign(&option.WikiSlug, v.Coalesce_2); err != nil {
			return err
		}
		if err = sqlcAssign(&option.Color, v.Color); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return options, nil
	}
	if err != nil {
		return nil, err
	}
	option.WikiTree, option.WikiSlug = speakeridentity.CompleteWikiLink(option.WikiTree, option.WikiSlug)
	options = append(options, option)
	return options, nil
}

func personIDValues(personBySpeaker map[string]string) []string {
	if len(personBySpeaker) == 0 {
		return nil
	}
	values := make([]string, 0, len(personBySpeaker))
	for _, id := range personBySpeaker {
		values = append(values, id)
	}
	return values
}

func collectPersonUUIDs(rawIDs []string) []pgtype.UUID {
	seen := make(map[string]struct{}, len(rawIDs))
	ids := make([]pgtype.UUID, 0, len(rawIDs))
	for _, raw := range rawIDs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if _, ok := seen[raw]; ok {
			continue
		}
		var id pgtype.UUID
		if id.Scan(raw) != nil || !id.Valid {
			continue
		}
		seen[raw] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func loadSpeakerPersonColors(ctx context.Context, dbc *db.DatabaseConnection, rawIDs []string) (map[string]string, error) {
	ids := collectPersonUUIDs(rawIDs)
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	if dbc == nil || dbc.Pool == nil {
		return nil, fmt.Errorf("video or database is unavailable")
	}
	rows, err := sqlcQueries(dbc.Pool).SpeakerPersonColorsArgs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, sqlcRow := range rows {
		var id, color string
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&id, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&color, sqlcRow.Color); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		out[strings.TrimSpace(id)] = strings.TrimSpace(color)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func assignSpeakerTurnIdentityAndColor(turns []templates.AudioSpeakerTurn, identities map[string]components.SpeakerBadge) {
	for i := range turns {
		badge := identities[turns[i].Speaker]
		turns[i].Identity = badge
		if color := strings.TrimSpace(badge.Color); color != "" {
			turns[i].Color = color
		}
	}
}

func fillIdentityWikiFromPerson(view *templates.AudioAnalysisView) {
	if view == nil || strings.TrimSpace(view.IdentityWikiTree) != "" || strings.TrimSpace(view.IdentityWikiSlug) != "" {
		return
	}
	personID := strings.TrimSpace(view.IdentityPersonID)
	if personID == "" {
		return
	}
	for _, option := range view.PersonOptions {
		if option.ID != personID {
			continue
		}
		tree := strings.TrimSpace(option.WikiTree)
		slug := strings.TrimSpace(option.WikiSlug)
		if tree == "" || slug == "" {
			return
		}
		view.IdentityWikiTree = tree
		view.IdentityWikiSlug = slug
		view.IdentityWikiSelection = tree + "|" + slug
		return
	}
}

func attachPagedSpeakerTurnText(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, turns []templates.AudioSpeakerTurn) {
	if len(turns) == 0 || dbc == nil {
		return
	}
	cues, err := loadTranscriptCues(ctx, dbc, videoID)
	if err != nil {
		slog.Error("load speaker turn transcript", "error", err)
		return
	}
	for i := range turns {
		turns[i].Text = speakerTurnCueText(turns[i].Start, turns[i].End, cues)
	}
}

func speakerTurnCueText(start, end float64, cues []components.TranscriptCue) string {
	parts := make([]string, 0, 4)
	for _, cue := range cues {
		if !(cue.End > start && cue.Start < end) {
			continue
		}
		text := strings.TrimSpace(cue.Text)
		if text == "" {
			continue
		}
		parts = append(parts, text)
	}
	return capSpeakerTurnText(strings.TrimSpace(strings.Join(parts, "\n")))
}

func capSpeakerTurnText(text string) string {
	runes := []rune(text)
	if len(runes) <= 800 {
		return text
	}
	return string(runes[:800]) + "…"
}

func loadSpeakerVoiceProfile(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, speaker string) (templates.AudioVoiceProfile, bool, error) {
	var profile templates.AudioVoiceProfile
	if dbc == nil || dbc.Pool == nil || !videoID.Valid || strings.TrimSpace(speaker) == "" {
		return profile, false, nil
	}
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).AudioAnalysisLoadSpeakerVoiceProfileArgs(ctx, videoID, strings.TrimSpace(speaker))
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&profile.Eligibility, v.Eligibility); err != nil {
			return err
		}
		if err = sqlcAssign(&profile.Enabled, v.Enabled); err != nil {
			return err
		}
		if err = sqlcAssign(&profile.ReferenceCount, v.Column3); err != nil {
			return err
		}
		if err = sqlcAssign(&profile.PendingReferences, v.Column4); err != nil {
			return err
		}
		if err = sqlcAssign(&profile.SpeechSeconds, v.Column5); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return templates.AudioVoiceProfile{}, false, nil
	}
	if err != nil {
		return templates.AudioVoiceProfile{}, false, err
	}
	return profile, true, nil
}
