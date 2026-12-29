package video_api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const (
	audioSpeakerLabelsID           = "audio-speaker-labels"
	audioSpeakerMergeFormID        = "audio-speaker-merge"
	audioSpeakerMergeConfirmFormID = "audio-speaker-merge-confirm"
	audioSpeakerRediarizeFormID    = "audio-speaker-rediarize"
	audioSpeakerMergePreviewID     = "audio-speaker-merge-preview"
	audioSpeakerActionNoticeID     = "audio-speaker-action-notice"
	audioSpeakerActionErrorID      = "audio-speaker-action-error"
)

// speakerActionError is a message that can be shown on the speaker label fragment.
type speakerActionError struct {
	Message string
}

func (e speakerActionError) Error() string {
	return e.Message
}

// speakerLabelAction is the preview, confirm, and notice state for one fragment redraw.
type speakerLabelAction struct {
	From        string
	Into        string
	Preview     string
	Notice      string
	Error       string
	MaxSpeakers string
}

type speakerActionScope struct {
	Speaker  string
	Page     string
	Identity string
}

type speakerActionTag struct {
	DisplayName string
	PersonID    pgtype.UUID
	CreatorID   pgtype.UUID
	WikiTree    string
	WikiSlug    string
}

type speakerActionPlan struct {
	From        string
	Into        string
	PersonMoved bool
	Saves       []speakeridentity.SaveInput
}

// RegisterSpeakerActions mounts merge and run-again speaker routes on the API group.
func RegisterSpeakerActions(apiGroup *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	if apiGroup == nil {
		return
	}
	apiGroup.POST("/videos/:id/speakers/merge", HandleSpeakerMerge(sm, dbc))
	apiGroup.POST("/videos/:id/speakers/rediarize", HandleSpeakerRediarize(sm, dbc))
}

// HandleSpeakerMerge previews a speaker merge, then merges on the confirm post.
// The first post does not write. Turns stay; only the label names change.
func HandleSpeakerMerge(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		actorID, video, scope, action, err := beginSpeakerAction(c, sm, dbc)
		if err != nil || video == nil {
			return err
		}
		from := strings.TrimSpace(c.FormValue("from"))
		into := strings.TrimSpace(c.FormValue("into"))
		action.From = from
		action.Into = into
		view, loadErr := loadSpeakerActionView(c.Request().Context(), dbc, video, scope)
		if loadErr != nil {
			slog.Error("load speakers for merge", "error", loadErr, "video_id", video.ID.String())
			action.Error = "Could not load speakers."
			return patchAudioSpeakerLabels(c, templates.AudioAnalysisView{VideoID: video.ID.String(), CanEdit: true}, action)
		}
		if from == "" || into == "" {
			action.Error = "Choose two speakers."
			return patchAudioSpeakerLabels(c, view, action)
		}
		fromLabel, intoLabel, line, mergeErr := mergeSpeakerLabels(c.Request().Context(), dbc, video.ID, actorID, from, into, speakerMergeConfirmed(c.FormValue("confirm")))
		if fromLabel != "" {
			action.From = fromLabel
		}
		if intoLabel != "" {
			action.Into = intoLabel
		}
		if mergeErr != nil {
			action.Error = mergeErr.Error()
			return patchAudioSpeakerLabels(c, view, action)
		}
		if !speakerMergeConfirmed(c.FormValue("confirm")) {
			action.Preview = line
			return patchAudioSpeakerLabels(c, view, action)
		}
		refreshed, refreshErr := loadSpeakerActionView(c.Request().Context(), dbc, video, scope)
		if refreshErr != nil {
			slog.Error("reload speakers after merge", "error", refreshErr, "video_id", video.ID.String())
		} else {
			view = refreshed
		}
		action.Notice = line
		return patchAudioSpeakerLabels(c, view, action)
	}
}

// HandleSpeakerRediarize queues speaker detection again for one archived video.
// An empty cap uses 20. Any other whole number is clamped to 1..20.
func HandleSpeakerRediarize(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, video, scope, action, err := beginSpeakerAction(c, sm, dbc)
		if err != nil || video == nil {
			return err
		}
		rawCap := strings.TrimSpace(c.FormValue("max_speakers"))
		action.MaxSpeakers = rawCap
		view, loadErr := loadSpeakerActionView(c.Request().Context(), dbc, video, scope)
		if loadErr != nil {
			slog.Error("load speakers for rediarize", "error", loadErr, "video_id", video.ID.String())
			action.Error = "Could not load speakers."
			return patchAudioSpeakerLabels(c, templates.AudioAnalysisView{VideoID: video.ID.String(), CanEdit: true}, action)
		}
		n, notice, queueErr := queueSpeakerRediarize(c.Request().Context(), dbc, video, rawCap)
		if queueErr != nil {
			action.Error = queueErr.Error()
			if n > 0 {
				action.MaxSpeakers = strconv.Itoa(n)
			}
			return patchAudioSpeakerLabels(c, view, action)
		}
		action.MaxSpeakers = strconv.Itoa(n)
		action.Notice = notice
		return patchAudioSpeakerLabels(c, view, action)
	}
}

func beginSpeakerAction(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection) (pgtype.UUID, *db.Video, speakerActionScope, speakerLabelAction, error) {
	actorID, _, err := common.RequireSessionUser(c, sm)
	if err != nil {
		return pgtype.UUID{}, nil, speakerActionScope{}, speakerLabelAction{}, err
	}
	videoID, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return pgtype.UUID{}, nil, speakerActionScope{}, speakerLabelAction{}, err
	}
	if dbc == nil || dbc.Pool == nil {
		return pgtype.UUID{}, nil, speakerActionScope{}, speakerLabelAction{}, echo.NewHTTPError(http.StatusInternalServerError, "database unavailable")
	}
	video, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite)
	if err != nil {
		return pgtype.UUID{}, nil, speakerActionScope{}, speakerLabelAction{}, err
	}
	return actorID, video, readSpeakerActionScope(c), speakerLabelAction{}, nil
}

func readSpeakerActionScope(c echo.Context) speakerActionScope {
	page := strings.TrimSpace(c.FormValue("page"))
	if page == "" {
		page = "1"
	}
	return speakerActionScope{
		Speaker:  strings.TrimSpace(c.FormValue("speaker")),
		Page:     page,
		Identity: strings.TrimSpace(c.FormValue("identity_speaker")),
	}
}

func loadSpeakerActionView(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, scope speakerActionScope) (templates.AudioAnalysisView, error) {
	view, err := buildAudioAnalysisView(ctx, dbc, video, scope.Speaker, scope.Page, scope.Identity, true)
	if err == nil {
		return view, nil
	}
	return buildAudioAnalysisView(ctx, dbc, video, "", "1", "", true)
}

func patchAudioSpeakerLabels(c echo.Context, view templates.AudioAnalysisView, action speakerLabelAction) error {
	return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(
		audioSpeakerLabelsFragment(view, action),
		datastar.WithSelectorID(audioSpeakerLabelsID),
	)
}

func speakerMergeConfirmed(raw string) bool {
	return strings.TrimSpace(raw) == "1"
}

func mergeSpeakerLabels(ctx context.Context, dbc *db.DatabaseConnection, videoID, actor pgtype.UUID, fromRaw, intoRaw string, confirm bool) (string, string, string, error) {
	q := dbc.Queries(ctx)
	state, err := speakeridentity.Load(ctx, q, videoID)
	if err != nil {
		slog.Error("load speaker merge", "error", err, "video_id", videoID.String())
		return "", "", "", speakerActionError{Message: "Could not merge those speakers."}
	}
	if strings.TrimSpace(state.SourceFingerprint) == "" || strings.TrimSpace(state.TurnHash) == "" {
		return "", "", "", speakerActionError{Message: "No speaker turns are saved for this video."}
	}
	fromLabel, fromOK := canonicalVideoSpeaker(state.Turns, fromRaw)
	intoLabel, intoOK := canonicalVideoSpeaker(state.Turns, intoRaw)
	if !fromOK || !intoOK {
		return fromLabel, intoLabel, "", speakerActionError{Message: "That speaker is not on this video."}
	}
	if strings.EqualFold(fromLabel, intoLabel) {
		return fromLabel, intoLabel, "", speakerActionError{Message: "Those are the same speaker."}
	}
	rows, err := q.ListVideoSpeakerIdentities(ctx, &db.ListVideoSpeakerIdentitiesParams{
		VideoID: videoID, SourceFingerprint: state.SourceFingerprint, TurnHash: state.TurnHash,
	})
	if err != nil {
		slog.Error("list speaker merge tags", "error", err, "video_id", videoID.String())
		return fromLabel, intoLabel, "", speakerActionError{Message: "Could not merge those speakers."}
	}
	tags := speakerTagsFromRows(rows)
	plan := planVideoSpeakerMerge(fromLabel, intoLabel, tags)
	fromName := speakerChoiceName(speakerTagFor(tags, fromLabel).DisplayName, fromLabel)
	intoName := speakerChoiceName(speakerTagFor(tags, intoLabel).DisplayName, intoLabel)
	personName := strings.TrimSpace(speakerTagFor(tags, fromLabel).DisplayName)
	if !confirm {
		return fromLabel, intoLabel, speakerMergeLine(false, fromName, intoName, plan.PersonMoved, personName), nil
	}
	if !actor.Valid {
		return fromLabel, intoLabel, "", speakerActionError{Message: "Sign in again before merging speakers."}
	}
	for _, in := range plan.Saves {
		in.VideoID = videoID
		in.SourceFingerprint = state.SourceFingerprint
		in.TurnHash = state.TurnHash
		in.ActorID = actor
		if _, err = speakeridentity.Save(ctx, dbc, in); err != nil {
			slog.Error("save speaker merge", "error", err, "video_id", videoID.String(), "speaker", in.Speaker)
			return fromLabel, intoLabel, "", speakerActionError{Message: speakerIdentityMergeMessage(err)}
		}
	}
	return fromLabel, intoLabel, speakerMergeLine(true, fromName, intoName, plan.PersonMoved, personName), nil
}

func speakerIdentityMergeMessage(err error) string {
	switch {
	case errors.Is(err, speakeridentity.ErrStale):
		return "Diarization changed. Reload speakers and try again."
	case errors.Is(err, speakeridentity.ErrInvalidSpeaker):
		return "That speaker is not on this video."
	case errors.Is(err, speakeridentity.ErrInvalidReference):
		return "The linked person could not be kept. Reload speakers and try again."
	case errors.Is(err, speakeridentity.ErrInvalidInput):
		return "Those speakers could not be merged."
	default:
		return "Could not merge those speakers."
	}
}

func canonicalVideoSpeaker(turns []analysistimeline.Turn, speaker string) (string, bool) {
	speaker = strings.TrimSpace(speaker)
	if speaker == "" {
		return "", false
	}
	for _, turn := range turns {
		label := strings.TrimSpace(turn.Speaker)
		if label == "" {
			continue
		}
		if strings.EqualFold(label, speaker) {
			return label, true
		}
		if normalizeAudioSpeaker(label) == "anonymous" && normalizeAudioSpeaker(speaker) == "anonymous" {
			return label, true
		}
	}
	return "", false
}

func speakerTagsFromRows(rows []*db.ListVideoSpeakerIdentitiesRow) map[string]speakerActionTag {
	tags := map[string]speakerActionTag{}
	for _, row := range rows {
		label, tag, ok := speakerTagFromRow(row)
		if ok {
			tags[label] = tag
		}
	}
	return tags
}

func speakerTagFromRow(row *db.ListVideoSpeakerIdentitiesRow) (string, speakerActionTag, bool) {
	if row == nil {
		return "", speakerActionTag{}, false
	}
	label := strings.TrimSpace(row.Speaker)
	if label == "" {
		return "", speakerActionTag{}, false
	}
	tag := speakerActionTag{
		DisplayName: strings.TrimSpace(row.DisplayName),
		PersonID:    row.PersonID,
		CreatorID:   row.CreatorID,
	}
	if row.WikiTree != nil {
		tag.WikiTree = strings.TrimSpace(*row.WikiTree)
	}
	if row.WikiSlug != nil {
		tag.WikiSlug = strings.TrimSpace(*row.WikiSlug)
	}
	if tag.DisplayName == "" && row.PersonName != nil {
		tag.DisplayName = strings.TrimSpace(*row.PersonName)
	}
	return label, tag, true
}

func speakerTagFor(tags map[string]speakerActionTag, label string) speakerActionTag {
	if tags == nil {
		return speakerActionTag{}
	}
	if tag, ok := tags[label]; ok {
		return tag
	}
	for key, tag := range tags {
		if strings.EqualFold(strings.TrimSpace(key), label) {
			return tag
		}
	}
	return speakerActionTag{}
}

// planVideoSpeakerMerge keeps into. A person moves only when into has none and from has one.
// The from label is cleared by an empty identity save. Turns are not part of the plan.
func planVideoSpeakerMerge(fromLabel, intoLabel string, tags map[string]speakerActionTag) speakerActionPlan {
	fromTag := speakerTagFor(tags, fromLabel)
	intoTag := speakerTagFor(tags, intoLabel)
	plan := speakerActionPlan{From: fromLabel, Into: intoLabel}
	if !intoTag.PersonID.Valid && fromTag.PersonID.Valid {
		display := strings.TrimSpace(intoTag.DisplayName)
		if display == "" {
			display = strings.TrimSpace(fromTag.DisplayName)
		}
		plan.PersonMoved = true
		plan.Saves = append(plan.Saves, speakeridentity.SaveInput{
			Speaker:     intoLabel,
			DisplayName: display,
			CreatorID:   intoTag.CreatorID,
			PersonID:    fromTag.PersonID,
			WikiTree:    intoTag.WikiTree,
			WikiSlug:    intoTag.WikiSlug,
		})
	}
	plan.Saves = append(plan.Saves, speakeridentity.SaveInput{Speaker: fromLabel})
	return plan
}

func speakerChoiceName(display, label string) string {
	display = strings.TrimSpace(display)
	label = strings.TrimSpace(label)
	if display == "" || strings.EqualFold(display, label) {
		return label
	}
	return display + " (" + label + ")"
}

func speakerMergeLine(done bool, fromName, intoName string, personMoved bool, personName string) string {
	verb := "Merge"
	move := "moves"
	if done {
		verb = "Merged"
		move = "moved"
	}
	line := fmt.Sprintf("%s %s into %s. %s stays. The %s name is cleared. Turns stay.", verb, fromName, intoName, intoName, fromName)
	if !personMoved {
		return line
	}
	personName = strings.TrimSpace(personName)
	if personName == "" {
		return line + " The linked person " + move + " onto " + intoName + "."
	}
	return line + " " + personName + " " + move + " onto " + intoName + "."
}

func queueSpeakerRediarize(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, rawCap string) (int, string, error) {
	if video == nil || !video.ID.Valid || video.Media == "metadata" {
		return 0, "", speakerActionError{Message: "Video not found."}
	}
	n, err := parseSpeakerCap(rawCap)
	if err != nil {
		return 0, "", err
	}
	q := dbc.Queries(ctx)
	jobs, err := q.ListMLJobsForVideo(ctx, video.ID)
	if err != nil {
		slog.Error("list diarize jobs", "error", err, "video_id", video.ID.String())
		return n, "", speakerActionError{Message: "Could not queue speaker detection."}
	}
	if speakerDiarizeQueued(jobs) {
		return n, "", speakerActionError{Message: "Speaker detection is already queued."}
	}
	path := ""
	if video.VideoPath != nil {
		path = strings.TrimSpace(*video.VideoPath)
	}
	if path == "" {
		return n, "", speakerActionError{Message: "No video file to scan for speakers."}
	}
	if !diarize.Enabled(ctx) {
		return n, "", speakerActionError{Message: "Speaker detection is turned off."}
	}
	if err = speakerPluginReady(); err != nil {
		return n, "", err
	}
	if err = diarize.EnqueueAgainWithMax(ctx, q, video.ID.String(), path, n); err != nil {
		slog.Error("rediarize", "error", err, "video_id", video.ID.String())
		return n, "", speakerActionError{Message: rediarizeMessage(err)}
	}
	return n, speakerRediarizeNotice(n), nil
}

func speakerRediarizeNotice(n int) string {
	return fmt.Sprintf("Speaker detection queued with a cap of %d.", n)
}

func rediarizeMessage(err error) string {
	if err == nil {
		return ""
	}
	switch err.Error() {
	case "speaker detection is turned off":
		return "Speaker detection is turned off."
	case "no video file to scan for speakers":
		return "No video file to scan for speakers."
	case "ml plugin not registered", "ml plugin does not support explicit requeue":
		return "Speaker detection is not available."
	default:
		return "Could not queue speaker detection."
	}
}

func speakerPluginReady() error {
	jobs := plugin.Jobs()
	if jobs == nil {
		return speakerActionError{Message: "Speaker detection is not available."}
	}
	if _, ok := jobs.(plugin.MLRequeuer); !ok {
		return speakerActionError{Message: "Speaker detection is not available."}
	}
	return nil
}

func speakerDiarizeQueued(jobs []*db.MlJob) bool {
	for _, job := range jobs {
		if job != nil && job.Kind == plugin.KindDiarize && (job.Status == "queued" || job.Status == "processing") {
			return true
		}
	}
	return false
}

// parseSpeakerCap maps an empty cap to 20 and clamps every other whole number to 1..20.
func parseSpeakerCap(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return diarize.MaxSpeakers, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, speakerActionError{Message: "Speaker cap must be a whole number from 1 to 20."}
	}
	return clampSpeakerCap(n), nil
}

// clampSpeakerCap maps an omitted cap to 20 and keeps every other value inside 1..20.
func clampSpeakerCap(n int) int {
	if n == 0 {
		return diarize.MaxSpeakers
	}
	if n < 1 {
		return 1
	}
	if n > diarize.MaxSpeakers {
		return diarize.MaxSpeakers
	}
	return n
}

func speakerFormSubmit(formID string) string {
	return "@post(el.action, {contentType:'form',selector:'#" + formID + "',filterSignals:{include:/^$/},retry:'never'})"
}

func speakerActionURL(videoID, action string) string {
	return "/api/videos/" + url.PathEscape(videoID) + "/speakers/" + action
}

func audioSpeakerLabelsFragment(view templates.AudioAnalysisView, action speakerLabelAction) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		h := &htmlWriter{w: w}
		h.s(`<div id="` + audioSpeakerLabelsID + `" class="space-y-2"><div class="flex flex-wrap items-center justify-between gap-2">`)
		h.s(`<div class="flex flex-wrap gap-2" aria-label="Speaker labels">`)
		for _, label := range view.SpeakerLabels {
			h.s(`<div class="flex items-center gap-1">`)
			if badge, ok := view.Identities[label]; ok {
				chip := badge
				if view.CanEdit && speakerActionLinked(chip) {
					chip.UnlinkAction = speakerUnlinkAction(view.VideoID, label)
				}
				if h.err == nil {
					h.err = components.SpeakerBadges([]components.SpeakerBadge{chip}).Render(ctx, h.w)
				}
			} else {
				h.s(`<span class="border border-white/20 px-2 py-1 text-xs font-sans text-muted">`)
				h.esc(speakerActionRawLabel(label))
				h.s(`</span>`)
			}
			if view.CanEdit {
				h.s(`<button type="button" class="ghost-btn-sm" data-attr:disabled="$identityDirty" data-on:click="`)
				h.attr(speakerRenameAction(view.VideoID, label))
				h.s(`" aria-label="`)
				h.attr("Rename " + speakerActionDisplay(view, label))
				h.s(`">Rename</button>`)
			}
			if view.CanManageSpeakerVisibility {
				h.s(`<button type="button" class="ghost-btn-sm" data-attr:disabled="$speakerVisibilitySaving || $identityDirty || $voiceEligibilityDirty" data-indicator:speaker-visibility-saving data-on:click="`)
				h.attr(speakerVisibilityAction(view.VideoID, label, view.VisibilitySourceFingerprint, view.VisibilityTurnHash, true))
				h.s(`" aria-label="`)
				h.attr("Hide " + speakerActionDisplay(view, label) + " from summary and timeline")
				h.s(`">Hide</button>`)
			}
			h.s(`</div>`)
		}
		h.s(`</div>`)
		h.s(`<label class="flex flex-col gap-1 text-xs text-muted"><span>Filter turns</span>`)
		h.s(`<select class="border border-white/20 bg-black px-2 py-1 text-xs font-sans text-white" data-bind="audioSpeaker" data-attr:disabled="$identityDirty || $voiceEligibilityDirty" data-on:change="`)
		h.attr(speakerFilterAction(view.VideoID))
		h.s(`">`)
		h.s(`<option value="" `)
		if strings.TrimSpace(view.SelectedSpeaker) == "" {
			h.s(`selected`)
		}
		h.s(`>All speakers</option>`)
		for _, label := range view.SpeakerLabels {
			h.s(`<option value="`)
			h.attr(label)
			h.s(`"`)
			if label == view.SelectedSpeaker {
				h.s(` selected`)
			}
			h.s(`>`)
			h.esc(speakerActionDisplay(view, label))
			h.s(`</option>`)
		}
		h.s(`</select></label>`)
		if view.CanEdit {
			h.s(`<div class="flex flex-wrap items-center gap-2">`)
			h.s(`<button type="button" class="ghost-btn-sm" data-attr:disabled="$identityDirty" data-indicator:voice-matching data-on:click="`)
			h.attr(speakerVoiceMatchAction(view.VideoID))
			h.s(`">Match voices</button>`)
			if len(view.SpeakerLabels) > 1 {
				writeSpeakerMergeForm(h, view, action)
			}
			writeSpeakerRediarizeForm(h, view, action)
			h.s(`</div>`)
		}
		h.s(`</div>`)
		if action.Preview != "" {
			h.s(`<div class="flex flex-wrap items-center gap-2"><p id="` + audioSpeakerMergePreviewID + `" class="text-xs text-muted" role="status">`)
			h.esc(action.Preview)
			h.s(`</p>`)
			writeSpeakerMergeConfirm(h, view, action)
			h.s(`</div>`)
		}
		if action.Notice != "" {
			h.s(`<p id="` + audioSpeakerActionNoticeID + `" class="text-xs text-emerald-200" role="status">`)
			h.esc(action.Notice)
			h.s(`</p>`)
		}
		if action.Error != "" {
			h.s(`<p id="` + audioSpeakerActionErrorID + `" class="text-xs text-red-200" role="alert">`)
			h.esc(action.Error)
			h.s(`</p>`)
		}
		h.s(`</div>`)
		return h.err
	})
}

func writeSpeakerMergeForm(h *htmlWriter, view templates.AudioAnalysisView, action speakerLabelAction) {
	h.s(`<form id="` + audioSpeakerMergeFormID + `" method="post" action="`)
	h.attr(speakerActionURL(view.VideoID, "merge"))
	h.s(`" class="flex flex-wrap items-center gap-2" data-on:submit__prevent="`)
	h.attr(speakerFormSubmit(audioSpeakerMergeFormID))
	h.s(`"><label class="flex items-center gap-1 text-xs text-muted">`)
	h.s(`<select name="from" aria-label="Speaker to clear" class="border border-white/20 bg-black px-2 py-1 text-xs font-sans text-white">`)
	writeSpeakerOptions(h, view, action.From, 0)
	h.s(`</select><span>into</span>`)
	h.s(`<select name="into" aria-label="Speaker that stays" class="border border-white/20 bg-black px-2 py-1 text-xs font-sans text-white">`)
	writeSpeakerOptions(h, view, action.Into, 1)
	h.s(`</select></label>`)
	h.s(`<button type="submit" class="ghost-btn-sm" data-attr:disabled="$identityDirty || $voiceEligibilityDirty" data-indicator:speaker-merging>Merge into…</button>`)
	writeSpeakerActionScope(h, view)
	h.s(`</form>`)
}

func writeSpeakerMergeConfirm(h *htmlWriter, view templates.AudioAnalysisView, action speakerLabelAction) {
	h.s(`<form id="` + audioSpeakerMergeConfirmFormID + `" method="post" action="`)
	h.attr(speakerActionURL(view.VideoID, "merge"))
	h.s(`" class="flex flex-wrap items-center gap-2" data-on:submit__prevent="`)
	h.attr(speakerFormSubmit(audioSpeakerMergeConfirmFormID))
	h.s(`"><input type="hidden" name="from" value="`)
	h.attr(action.From)
	h.s(`"/><input type="hidden" name="into" value="`)
	h.attr(action.Into)
	h.s(`"/><input type="hidden" name="confirm" value="1"/>`)
	writeSpeakerActionScope(h, view)
	h.s(`<button type="submit" class="ghost-btn-sm" data-attr:disabled="$identityDirty || $voiceEligibilityDirty" data-indicator:speaker-merging>Merge</button></form>`)
}

func writeSpeakerRediarizeForm(h *htmlWriter, view templates.AudioAnalysisView, action speakerLabelAction) {
	h.s(`<form id="` + audioSpeakerRediarizeFormID + `" method="post" action="`)
	h.attr(speakerActionURL(view.VideoID, "rediarize"))
	h.s(`" class="flex flex-wrap items-center gap-2" data-on:submit__prevent="`)
	h.attr(speakerFormSubmit(audioSpeakerRediarizeFormID))
	h.s(`"><label class="flex items-center gap-1 text-xs text-muted"><span>Up to</span>`)
	h.s(`<input name="max_speakers" type="number" min="1" max="20" inputmode="numeric" placeholder="20" aria-label="Speaker cap from 1 to 20" class="w-16 border border-white/20 bg-black px-2 py-1 text-xs text-white" value="`)
	h.attr(action.MaxSpeakers)
	h.s(`"/></label>`)
	h.s(`<button type="submit" class="ghost-btn-sm" data-attr:disabled="$identityDirty || $voiceEligibilityDirty" data-indicator:speaker-rediarize>Run speakers again</button>`)
	writeSpeakerActionScope(h, view)
	h.s(`</form>`)
}

func writeSpeakerOptions(h *htmlWriter, view templates.AudioAnalysisView, chosen string, defaultIndex int) {
	chosen = strings.TrimSpace(chosen)
	for i, label := range view.SpeakerLabels {
		h.s(`<option value="`)
		h.attr(label)
		h.s(`"`)
		selected := false
		if chosen != "" {
			selected = strings.EqualFold(label, chosen)
		} else {
			selected = i == defaultIndex
		}
		if selected {
			h.s(` selected`)
		}
		h.s(`>`)
		h.esc(speakerActionDisplay(view, label))
		h.s(`</option>`)
	}
}

func writeSpeakerActionScope(h *htmlWriter, view templates.AudioAnalysisView) {
	page := view.Page
	if page < 1 {
		page = 1
	}
	h.s(`<input type="hidden" name="speaker" value="`)
	h.attr(view.SelectedSpeaker)
	h.s(`" data-bind="audioSpeaker"/>`)
	h.s(`<input type="hidden" name="page" value="`)
	h.attr(strconv.Itoa(page))
	h.s(`"/>`)
	h.s(`<input type="hidden" name="identity_speaker" value="`)
	h.attr(view.IdentitySpeaker)
	h.s(`" data-bind="identitySpeaker"/>`)
}

func speakerActionLinked(badge components.SpeakerBadge) bool {
	if strings.TrimSpace(badge.PersonID) != "" || badge.IsVoiceMatch {
		return true
	}
	if strings.TrimSpace(badge.CreatorURL) != "" || strings.TrimSpace(badge.WikiURL) != "" {
		return true
	}
	name := strings.TrimSpace(badge.DisplayName)
	return name != "" && !strings.EqualFold(name, strings.TrimSpace(badge.Speaker))
}

func speakerActionDisplay(view templates.AudioAnalysisView, speaker string) string {
	if identity, ok := view.Identities[speaker]; ok {
		if displayName := strings.TrimSpace(identity.DisplayName); displayName != "" {
			return displayName
		}
	}
	return speakerActionRawLabel(speaker)
}

func speakerActionRawLabel(label string) string {
	if strings.EqualFold(strings.TrimSpace(label), "anonymous") {
		return "Anonymous"
	}
	return label
}

func speakerRenameAction(videoID, speaker string) string {
	quoted := strconv.Quote(speaker)
	return fmt.Sprintf("if (!$identityDirty) { $identitySpeaker = %s; $audioSpeaker = %s; $audioPage = 1; $voiceEligibilityDirty = false; $identityEditorOpen = true; $identityDetailsOpen = false; $identityWikiQuery = ''; @get('/api/videos/%s/audio-analysis?render=1&speaker=' + encodeURIComponent($audioSpeaker) + '&page=1&identity_speaker=' + encodeURIComponent($identitySpeaker) + '&identity_switch=1') }", quoted, quoted, url.PathEscape(videoID))
}

func speakerVisibilityAction(videoID, speaker, sourceFingerprint, turnHash string, hidden bool) string {
	quotedSpeaker, err := json.Marshal(speaker)
	if err != nil {
		quotedSpeaker = []byte(`""`)
	}
	quotedSource, _ := json.Marshal(sourceFingerprint)
	quotedTurnHash, _ := json.Marshal(turnHash)
	return fmt.Sprintf("$audioVisibilitySpeaker = %s; $audioVisibilitySource = %s; $audioVisibilityTurnHash = %s; $audioVisibilityHidden = %t; $speakerVisibilitySaving = true; @post('/api/videos/%s/speaker-visibility?render=1')",
		quotedSpeaker, quotedSource, quotedTurnHash, hidden, url.PathEscape(videoID))
}

func speakerFilterAction(videoID string) string {
	return fmt.Sprintf("if (!$identityDirty && !$voiceEligibilityDirty) { $audioPage = 1; @get('/api/videos/%s/audio-analysis?render=1&speaker=' + encodeURIComponent($audioSpeaker) + '&page=1&identity_speaker=' + encodeURIComponent($identitySpeaker) + '&hidden_open=' + ($audioHiddenOpen ? '1' : '0')) }", url.PathEscape(videoID))
}

func speakerUnlinkAction(videoID, speaker string) string {
	return fmt.Sprintf("@post('/api/videos/%s/speaker-identities/unlink?render=1', {payload: {speaker_label: %s}})", url.PathEscape(videoID), strconv.Quote(speaker))
}

func speakerVoiceMatchAction(videoID string) string {
	id := strconv.Quote(videoID)
	path := url.PathEscape(videoID)
	return fmt.Sprintf("$voiceMatchQueued = true; @post('/api/videos/%s/voice-match?render=1'); (() => { const id = %s; const watch = window.__rewindAudioWatch || (window.__rewindAudioWatch = {}); const stop = () => { clearInterval(watch[id]); delete watch[id]; }; if (watch[id]) clearInterval(watch[id]); const until = Date.now() + 30 * 60 * 1000; watch[id] = setInterval(() => { const root = document.getElementById('video-audio-analysis'); if (!root || root.dataset.videoId !== id || Date.now() > until) { stop(); return; } if (document.hidden || $videoPanelTab != 'audio' || $identityDirty || $voiceEligibilityDirty || root.dataset.audioLive === '1') return; $voiceMatchQueued = false; $voiceProfileNotice = ''; @get('/api/videos/%s/audio-analysis?render=1&speaker=' + encodeURIComponent($audioSpeaker) + '&page=' + $audioPage + '&identity_speaker=' + encodeURIComponent($identitySpeaker)); }, 20000); if (!watch['c:' + id]) { watch['c:' + id] = true; const page = window.RewindPage; if (page && page.scope && page.scope.cleanup) page.scope.cleanup(stop); } })()", path, id, path)
}

type htmlWriter struct {
	w   io.Writer
	err error
}

func (h *htmlWriter) s(v string) {
	if h.err != nil {
		return
	}
	_, h.err = io.WriteString(h.w, v)
}

func (h *htmlWriter) esc(v string) { h.s(html.EscapeString(v)) }

func (h *htmlWriter) attr(v string) { h.s(html.EscapeString(v)) }
