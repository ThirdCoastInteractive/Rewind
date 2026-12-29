package content

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/voicematch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// PersonVoicePreviewQuery carries an explicitly requested preview from the person page URL.
type PersonVoicePreviewQuery struct {
	VideoID, Speaker, SourceFingerprint, TurnHash, Eligibility string
	RangeStartSeconds, RangeEndSeconds                         float64
}

const personVoiceChoicesSQL = `
SELECT v.id::text, v.title, i.speaker, st.source_fingerprint, st.turn_hash, st.turns
FROM video_speaker_identities i
JOIN videos v ON v.id=i.video_id AND v.deleted_at IS NULL
JOIN speaker_turns st ON st.video_id=i.video_id AND st.source_fingerprint=i.source_fingerprint AND st.turn_hash=i.turn_hash
WHERE i.person_id=$1 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2
ORDER BY v.created_at DESC, v.id, i.speaker LIMIT 100`

// LoadPersonVoicePanels builds bounded enrollment, sample-reel, and review views for one tenant-scoped person.
func LoadPersonVoicePanels(ctx context.Context, dbc *db.DatabaseConnection, personID, tenantID pgtype.UUID, actor *plugin.Actor, preview PersonVoicePreviewQuery, notice, message string, reviewOffsets ...int) (templates.PersonVoicePanelView, templates.PersonReviewPanelView, error) {
	voice := templates.PersonVoicePanelView{PersonID: personID.String(), RangeStartInput: "0", Options: []templates.PersonVoiceEnrollOption{}, Samples: []templates.PersonVoiceSample{}, Notice: notice, Error: message}
	review := templates.PersonReviewPanelView{PersonID: personID.String(), Items: []templates.PersonVoiceReview{}}
	if preview.VideoID != "" {
		voice.SelectedSelection = preview.VideoID + "|" + preview.Speaker
		voice.RangeStartInput = strconv.FormatFloat(preview.RangeStartSeconds, 'f', 1, 64)
		voice.RangeEndInput = strconv.FormatFloat(preview.RangeEndSeconds, 'f', 1, 64)
	}
	rows, err := sqlcQueries(dbc.Pool).PersonVoiceChoicesArgs(ctx, personID, tenantID)
	if err != nil {
		return voice, review, err
	}
	for _, sqlcRow := range rows {
		var option templates.PersonVoiceEnrollOption
		var turnsRaw []byte
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&option.VideoID, sqlcRow.VID); err != nil {
				return err
			}
			if err := sqlcAssign(&option.Title, sqlcRow.Title); err != nil {
				return err
			}
			if err := sqlcAssign(&option.Speaker, sqlcRow.Speaker); err != nil {
				return err
			}
			if err := sqlcAssign(&option.SourceFingerprint, sqlcRow.SourceFingerprint); err != nil {
				return err
			}
			if err := sqlcAssign(&option.TurnHash, sqlcRow.TurnHash); err != nil {
				return err
			}
			if err := sqlcAssign(&turnsRaw, sqlcRow.Turns); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return voice, review, err
		}
		var turns []analysistimeline.Turn
		if json.Unmarshal(turnsRaw, &turns) != nil {
			continue
		}
		_, seconds, _ := voicematch.MeasureSpeaker(turns, option.Speaker)
		spans := voicematch.PickSpeakerReel(turns, option.Speaker, 5, nil)
		option.SpeechSeconds = seconds
		for _, turn := range turns {
			if turn.End > option.DurationSeconds {
				option.DurationSeconds = turn.End
			}
		}
		if preview.VideoID == option.VideoID && preview.Speaker == option.Speaker {
			option.RangeStartSeconds, option.RangeEndSeconds = preview.RangeStartSeconds, preview.RangeEndSeconds
		} else {
			option.RangeStartSeconds, option.RangeEndSeconds = 0, option.DurationSeconds
		}
		guards := plugin.Guards()
		if guards != nil && !guards.Allow(ctx, actor, plugin.ActionVideoRead, option.VideoID) {
			continue
		}
		option.CanWrite = guards == nil || guards.Allow(ctx, actor, plugin.ActionVideoWrite, option.VideoID)
		option.Eligibility = "consented"
		option.SelectionKey = option.VideoID + "|" + option.Speaker
		voice.Options = append(voice.Options, option)
		for _, span := range spans {
			if len(voice.Samples) >= 5 {
				break
			}
			end := span.End
			if end-span.Start > 8 {
				end = span.Start + 8
			}
			if end <= span.Start {
				continue
			}
			voice.Samples = append(voice.Samples, templates.PersonVoiceSample{VideoID: option.VideoID, Title: option.Title, Speaker: option.Speaker, Start: span.Start, End: end, AudioURL: personVoiceAudioURL(option.VideoID, span.Start, end)})
		}
		if len(voice.Options) >= 50 && len(voice.Samples) >= 5 {
			break
		}
	}
	if err != nil {
		return voice, review, err
	}
	if preview.VideoID != "" {
		voice.PreviewVideoID, voice.PreviewSpeaker, voice.PreviewEligibility = preview.VideoID, preview.Speaker, preview.Eligibility
		voice.PreviewStartSeconds, voice.PreviewEndSeconds = preview.RangeStartSeconds, preview.RangeEndSeconds
		video, parseErr := pgtype.UUID{}, error(nil)
		parseErr = video.Scan(preview.VideoID)
		person := personID
		eligibility := preview.Eligibility
		if eligibility == "" {
			eligibility = "consented"
		}
		guards := plugin.Guards()
		if parseErr == nil && (guards == nil || guards.Allow(ctx, actor, plugin.ActionVideoRead, preview.VideoID)) {
			result, prepErr := voicematch.PrepareEnrollment(ctx, dbc, voicematch.EnrollmentInput{VideoID: video, ExpectedPersonID: person, ExpectedTenantID: tenantID, Speaker: preview.Speaker, SourceFingerprint: preview.SourceFingerprint, TurnHash: preview.TurnHash, Eligibility: eligibility, RangeStartSeconds: preview.RangeStartSeconds, RangeEndSeconds: preview.RangeEndSeconds})
			if prepErr == nil {
				voice.PreviewVideoID, voice.PreviewSpeaker, voice.PreviewEligibility = preview.VideoID, preview.Speaker, eligibility
				voice.PreviewStartSeconds, voice.PreviewEndSeconds = result.StartSeconds, result.EndSeconds
				voice.PreviewSamples, voice.PreviewSpeechSeconds, voice.PreviewAlreadySaved = result.Samples, result.SpeechSeconds, result.AlreadySaved
				if result.Status != voicematch.StatusWouldEnroll && result.Status != "already_saved" {
					voice.Error = fmt.Sprintf("This range has %d clean samples and %.1f seconds of speech; at least %d samples and %.1f seconds are required.", result.Samples, result.SpeechSeconds, result.MinimumSamples, result.MinimumSpeechSeconds)
				}
				voice.PreviewStatus = result.Status
				voice.PreviewStartSeconds, voice.PreviewEndSeconds = result.StartSeconds, result.EndSeconds
				voice.PreviewReady = result.Status == voicematch.StatusWouldEnroll || result.Status == "already_saved"
			} else {
				voice.Error = enrollmentPublicError(prepErr)
			}
		} else {
			voice.Error = "The enrollment preview is invalid. Choose a current speaker again."
		}
	}
	store := voicematch.NewDBStore(dbc)
	reviewOffset := 0
	if len(reviewOffsets) > 0 && reviewOffsets[0] >= 0 && reviewOffsets[0] <= 100000 {
		reviewOffset = reviewOffsets[0]
	}
	page, err := store.ListReviews(ctx, tenantID.String(), personID.String(), 50, reviewOffset)
	if err != nil {
		return voice, review, err
	}
	review.NextOffset = page.NextOffset
	review.Offset = reviewOffset
	review.PendingCount, err = store.CountReviews(ctx, tenantID.String(), personID.String())
	if err != nil {
		return voice, review, err
	}
	assignmentRows, err := sqlcQueries(dbc.Pool).PeopleVoiceLoadPersonVoicePanels(ctx)
	if err != nil {
		return voice, review, err
	}
	for _, sqlcRow := range assignmentRows {
		var p templates.PersonDirectory
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&p.ID, sqlcRow.PID); err != nil {
				return err
			}
			if err := sqlcAssign(&p.Name, sqlcRow.Name); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return voice, review, err
		}
		review.AssignablePeople = append(review.AssignablePeople, p)
	}
	if err != nil {
		return voice, review, err
	}
	ids := make([]pgtype.UUID, 0, len(page.Items))
	for _, item := range page.Items {
		id := pgtype.UUID{}
		if id.Scan(item.VideoID) == nil {
			ids = append(ids, id)
		}
	}
	titles := map[string]string{}
	if len(ids) > 0 {
		videoRows, queryErr := sqlcQueries(dbc.Pool).PeopleVoiceLoadPersonVoicePanels2Args(ctx, tenantID, ids)
		if queryErr != nil {
			return voice, review, queryErr
		}
		for _, sqlcRow := range videoRows {
			var id, title string
			if scanErr := func() error {
				if sqlcRow == nil {
					return nil
				}
				if err := sqlcAssign(&id, sqlcRow.ID); err != nil {
					return err
				}
				if err := sqlcAssign(&title, sqlcRow.Title); err != nil {
					return err
				}
				return nil
			}(); scanErr != nil {
				return voice, review, scanErr
			}
			titles[id] = title
		}
		if queryErr != nil {
			return voice, review, queryErr
		}
	}
	guards := plugin.Guards()
	for _, item := range page.Items {
		if guards != nil && !guards.Allow(ctx, actor, plugin.ActionVideoRead, item.VideoID) {
			continue
		}
		card := templates.PersonVoiceReview{VideoID: item.VideoID, VideoTitle: titles[item.VideoID], Speaker: item.Speaker, PersonID: item.PersonID, PersonName: item.PersonName, RowID: personReviewRowID(item.VideoID, item.Speaker), SourceFingerprint: item.SourceFingerprint, TurnHash: item.TurnHash, Score: item.Score, Margin: item.Margin, SpeechSeconds: item.SpeechSeconds, RunnerUpName: item.RunnerUpName, RunnerUpScore: item.RunnerUpScore, CanWrite: guards == nil || guards.Allow(ctx, actor, plugin.ActionVideoWrite, item.VideoID)}
		if card.VideoTitle == "" {
			card.VideoTitle = "Video " + item.VideoID[:8]
		}
		for _, span := range item.Snippets {
			card.Snippets = append(card.Snippets, templates.PersonVoiceSample{VideoID: item.VideoID, Title: card.VideoTitle, Speaker: item.Speaker, Start: span.Start, End: span.End, AudioURL: personVoiceAudioURL(item.VideoID, span.Start, span.End)})
		}
		review.Items = append(review.Items, card)
	}
	return voice, review, nil
}

func personReviewRowID(videoID, speaker string) string {
	key := sha256.Sum256([]byte(videoID + "\x00" + speaker))
	return "person-review-row-" + hex.EncodeToString(key[:8])
}

func resolvePersonVoiceSelection(ctx context.Context, dbc *db.DatabaseConnection, personID, tenantID pgtype.UUID, in *personVoiceFormInput) error {
	parts := strings.SplitN(in.Selection, "|", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
		return voicematch.ErrInvalidInput
	}
	var video pgtype.UUID
	if err := video.Scan(parts[0]); err != nil {
		return voicematch.ErrInvalidInput
	}
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).PeopleVoiceResolvePersonVoiceSelectionArgs(ctx, video, strings.TrimSpace(parts[1]), personID, tenantID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&in.VideoID, v.VID); err != nil {
			return err
		}
		if err = sqlcAssign(&in.Speaker, v.Speaker); err != nil {
			return err
		}
		if err = sqlcAssign(&in.SourceFingerprint, v.SourceFingerprint); err != nil {
			return err
		}
		if err = sqlcAssign(&in.TurnHash, v.TurnHash); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return voicematch.ErrStale
	}
	return nil
}

func finiteRangeValue(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func personVoiceAudioURL(videoID string, start, end float64) string {
	return "/api/videos/" + url.PathEscape(videoID) + "/stream#t=" + strconv.FormatFloat(start, 'f', 2, 64) + "," + strconv.FormatFloat(end, 'f', 2, 64)
}

// HandlePersonVoicePreview validates an enrollment without changing profiles or queueing work.
func HandlePersonVoicePreview(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := appearanceActor(c, sm, true); err != nil {
			return err
		}
		personID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		in, err := personVoiceForm(c)
		if err != nil {
			return personVoicePatch(c, dbc, personID, PersonVoicePreviewQuery{}, "", "Choose a current speaker and eligibility.", "person-voice")
		}
		tenant := peopleTenant(c)
		if in.Selection != "" {
			if err = resolvePersonVoiceSelection(c.Request().Context(), dbc, personID, tenant, &in); err != nil {
				return personVoicePatch(c, dbc, personID, PersonVoicePreviewQuery{}, "", enrollmentPublicError(err), "person-voice")
			}
		}
		videoID := pgtype.UUID{}
		if err = videoID.Scan(in.VideoID); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid video")
		}
		if _, err = common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite); err != nil {
			return err
		}
		eligibility := in.Eligibility
		if eligibility == "" {
			eligibility = "consented"
		}
		input := voicematch.EnrollmentInput{VideoID: videoID, ExpectedPersonID: personID, ExpectedTenantID: tenant, Speaker: in.Speaker, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Eligibility: eligibility, RangeStartSeconds: in.RangeStartSeconds, RangeEndSeconds: in.RangeEndSeconds}
		preview := PersonVoicePreviewQuery{VideoID: in.VideoID, Speaker: in.Speaker, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Eligibility: eligibility, RangeStartSeconds: in.RangeStartSeconds, RangeEndSeconds: in.RangeEndSeconds}
		result, err := voicematch.PrepareEnrollment(c.Request().Context(), dbc, input)
		if err != nil {
			return personVoicePatch(c, dbc, personID, preview, "", enrollmentPublicError(err), "person-voice")
		}
		voice, review, err := LoadPersonVoicePanels(c.Request().Context(), dbc, personID, tenant, common.ActorFrom(c), preview, "Preview is ready. No data has been saved.", "")
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not refresh voice preview")
		}
		voice.PreviewSamples, voice.PreviewSpeechSeconds, voice.PreviewAlreadySaved = result.Samples, result.SpeechSeconds, result.AlreadySaved
		if result.Status != voicematch.StatusWouldEnroll && result.Status != "already_saved" {
			voice.Error = fmt.Sprintf("This range has %d clean samples and %.1f seconds of speech; at least %d samples and %.1f seconds are required.", result.Samples, result.SpeechSeconds, result.MinimumSamples, result.MinimumSpeechSeconds)
		}
		voice.PreviewStatus = result.Status
		voice.PreviewStartSeconds, voice.PreviewEndSeconds = result.StartSeconds, result.EndSeconds
		voice.PreviewReady = result.Status == voicematch.StatusWouldEnroll || result.Status == "already_saved"
		return renderPersonVoicePanels(c, voice, review, "person-voice")
	}
}

// HandlePersonVoiceApply saves and queues one exact, previewed manual speaker reference.
func HandlePersonVoiceApply(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		actorID, _, err := appearanceActor(c, sm, true)
		if err != nil {
			return err
		}
		personID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		in, err := personVoiceForm(c)
		if err != nil {
			return personVoicePatch(c, dbc, personID, PersonVoicePreviewQuery{}, "", "Choose a current speaker and eligibility.", "person-voice")
		}
		videoID := pgtype.UUID{}
		if err = videoID.Scan(in.VideoID); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid video")
		}
		if _, err = common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite); err != nil {
			return err
		}
		tenant := peopleTenant(c)
		eligibility := in.Eligibility
		if eligibility == "" {
			eligibility = "consented"
		}
		input := voicematch.EnrollmentInput{VideoID: videoID, ExpectedPersonID: personID, ExpectedTenantID: tenant, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Speaker: in.Speaker, Eligibility: eligibility, ActorID: actorID, RangeStartSeconds: in.RangeStartSeconds, RangeEndSeconds: in.RangeEndSeconds}
		preview := PersonVoicePreviewQuery{VideoID: in.VideoID, Speaker: in.Speaker, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Eligibility: eligibility, RangeStartSeconds: in.RangeStartSeconds, RangeEndSeconds: in.RangeEndSeconds}
		prepared, prepErr := voicematch.PrepareEnrollment(c.Request().Context(), dbc, input)
		if prepErr != nil {
			return personVoicePatch(c, dbc, personID, preview, "", enrollmentPublicError(prepErr), "person-voice")
		}
		if prepared.Status != voicematch.StatusWouldEnroll {
			return personVoicePatch(c, dbc, personID, preview, "", fmt.Sprintf("Enrollment not queued: %d speaker samples and %.1f speech seconds; at least %d samples and %.1f seconds are required (status: %s).", prepared.Samples, prepared.SpeechSeconds, prepared.MinimumSamples, prepared.MinimumSpeechSeconds, prepared.Status), "person-voice")
		}
		input.SampleSpans = prepared.SampleSpans
		if _, err = voicematch.Enroll(c.Request().Context(), dbc, input); err != nil {
			return personVoicePatch(c, dbc, personID, preview, "", enrollmentPublicError(err), "person-voice")
		}
		return personVoicePatch(c, dbc, personID, PersonVoicePreviewQuery{}, "Voice reference saved and queued.", "", "person-voice")
	}
}

type personVoiceFormInput struct {
	VideoID, Speaker, SourceFingerprint, TurnHash, Eligibility, AssignedPersonID, Selection string
	RangeStartSeconds, RangeEndSeconds                                                      float64
	ReviewOffset                                                                            int
}

func personVoiceForm(c echo.Context) (personVoiceFormInput, error) {
	if err := c.Request().ParseForm(); err != nil {
		return personVoiceFormInput{}, err
	}
	in := personVoiceFormInput{
		VideoID: strings.TrimSpace(c.FormValue("video_id")), Speaker: strings.TrimSpace(c.FormValue("speaker")),
		SourceFingerprint: strings.TrimSpace(c.FormValue("source_fingerprint")), TurnHash: strings.TrimSpace(c.FormValue("turn_hash")),
		Eligibility: strings.TrimSpace(c.FormValue("eligibility")), AssignedPersonID: strings.TrimSpace(c.FormValue("assigned_person_id")), Selection: strings.TrimSpace(c.FormValue("selection")),
	}
	if raw := strings.TrimSpace(c.FormValue("review_offset")); raw != "" {
		offset, err := strconv.Atoi(raw)
		if err != nil || offset < 0 || offset > 100000 {
			return in, voicematch.ErrInvalidInput
		}
		in.ReviewOffset = offset
	}
	startRaw, endRaw := strings.TrimSpace(c.FormValue("range_start_seconds")), strings.TrimSpace(c.FormValue("range_end_seconds"))
	if startRaw != "" || endRaw != "" {
		start, e1 := strconv.ParseFloat(startRaw, 64)
		end, e2 := strconv.ParseFloat(endRaw, 64)
		if e1 != nil || e2 != nil || !finiteRangeValue(start) || !finiteRangeValue(end) || start < 0 || end <= start {
			return in, voicematch.ErrInvalidInput
		}
		in.RangeStartSeconds, in.RangeEndSeconds = start, end
	}
	if in.Selection == "" && (in.VideoID == "" || in.Speaker == "" || in.SourceFingerprint == "" || in.TurnHash == "") {
		return in, voicematch.ErrInvalidInput
	}
	return in, nil
}

// HandlePersonVoiceReviewDecision confirms, reassigns, or rejects one exact versioned candidate.
func HandlePersonVoiceReviewDecision(sm *auth.SessionManager, dbc *db.DatabaseConnection, action string) echo.HandlerFunc {
	return func(c echo.Context) error {
		actorID, _, err := appearanceActor(c, sm, true)
		if err != nil {
			return err
		}
		personID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		in, err := personVoiceForm(c)
		if err != nil {
			return personReviewPatch(c, dbc, personID, "", "Review form is incomplete.")
		}
		videoID := pgtype.UUID{}
		if err = videoID.Scan(in.VideoID); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid video")
		}
		if _, err = common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite); err != nil {
			return err
		}
		targetPerson := personID
		if action == "assign" {
			if err = targetPerson.Scan(in.AssignedPersonID); err != nil {
				return personReviewPatch(c, dbc, personID, "", "Choose a valid person for this speaker.")
			}
		}
		decision := voicematch.ReviewDecision{TenantID: peopleTenant(c).String(), VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Speaker: in.Speaker, PersonID: targetPerson.String(), ActorID: actorID.String()}
		store := voicematch.NewDBStore(dbc)
		switch action {
		case "confirm":
			_, err = store.ConfirmReview(c.Request().Context(), decision)
		case "assign":
			_, err = store.AssignReview(c.Request().Context(), decision)
		case "reject":
			err = store.RejectReview(c.Request().Context(), decision)
		default:
			return echo.NewHTTPError(http.StatusBadRequest, "invalid review action")
		}
		if err != nil {
			return personReviewPatch(c, dbc, personID, "", reviewPublicError(err))
		}
		notice := "Voice candidate rejected for this source version."
		if action == "confirm" {
			notice = "Voice match confirmed as this person."
		}
		if action == "assign" {
			notice = "Speaker assigned to the selected person."
		}
		return personReviewDecisionPatch(c, dbc, personID, in.VideoID, in.Speaker, in.ReviewOffset, notice)
	}
}

func personVoicePatch(c echo.Context, dbc *db.DatabaseConnection, personID pgtype.UUID, preview PersonVoicePreviewQuery, notice, message, target string) error {
	voice, review, err := LoadPersonVoicePanels(c.Request().Context(), dbc, personID, peopleTenant(c), common.ActorFrom(c), preview, notice, message)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "could not refresh voice panel")
	}
	return renderPersonVoicePanels(c, voice, review, target)
}
func personReviewDecisionPatch(c echo.Context, dbc *db.DatabaseConnection, personID pgtype.UUID, videoID, speaker string, offset int, notice string) error {
	voice, review, err := LoadPersonVoicePanels(c.Request().Context(), dbc, personID, peopleTenant(c), common.ActorFrom(c), PersonVoicePreviewQuery{}, "", "", offset)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "could not refresh review panel")
	}
	review.Notice = notice
	if strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") && review.PendingCount > 0 {
		sse := datastar.NewSSE(c.Response(), c.Request())
		rowID := personReviewRowID(videoID, speaker)
		if err := sse.PatchElementTempl(templates.PersonReviewRowMarker(rowID), datastar.WithSelectorID(rowID), datastar.WithModeRemove()); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.PersonReviewCount(review.PendingCount), datastar.WithSelectorID("person-review-count")); err != nil {
			return err
		}
		return sse.PatchElementTempl(templates.PersonReviewNotice(notice), datastar.WithSelectorID("person-review-notice"))
	}
	return renderPersonVoicePanels(c, voice, review, "person-review")
}
func personReviewPatch(c echo.Context, dbc *db.DatabaseConnection, personID pgtype.UUID, notice, message string) error {
	voice, review, err := LoadPersonVoicePanels(c.Request().Context(), dbc, personID, peopleTenant(c), common.ActorFrom(c), PersonVoicePreviewQuery{}, "", "")
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "could not refresh review panel")
	}
	review.Notice, review.Error = notice, message
	return renderPersonVoicePanels(c, voice, review, "person-review")
}
func renderPersonVoicePanels(c echo.Context, voice templates.PersonVoicePanelView, review templates.PersonReviewPanelView, target string) error {
	if strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") {
		sse := datastar.NewSSE(c.Response(), c.Request())
		if target == "person-review" {
			return sse.PatchElementTempl(templates.PersonReviewPanel(review), datastar.WithSelectorID(target))
		}
		return sse.PatchElementTempl(templates.PersonVoicePanel(voice), datastar.WithSelectorID(target))
	}
	if target == "person-review" {
		return templates.PersonReviewPanel(review).Render(c.Request().Context(), c.Response())
	}
	return templates.PersonVoicePanel(voice).Render(c.Request().Context(), c.Response())
}

func enrollmentPublicError(err error) string {
	switch {
	case errors.Is(err, voicematch.ErrStale):
		return "The speaker mapping or diarization changed. Reload and prepare this enrollment again."
	case errors.Is(err, voicematch.ErrInvalidInput):
		return "Choose a valid eligibility and current speaker."
	case errors.Is(err, voicematch.ErrIneligible):
		return "A voice reference requires a current manual person mapping."
	default:
		return "Enrollment could not be prepared. Try again."
	}
}
func reviewPublicError(err error) string {
	if errors.Is(err, voicematch.ErrStale) {
		return "This proposal is stale. The current review list has been refreshed."
	}
	return "This review could not be saved. Check access and try again."
}
