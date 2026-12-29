package video_api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/internal/voicematch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type voiceProfileEnrollInput struct {
	Speaker           string `json:"speaker"`
	SpeakerSignal     string `json:"identitySpeaker"`
	Eligibility       string `json:"eligibility"`
	EligibilitySignal string `json:"voiceEligibility"`
	SourceFingerprint string `json:"source_fingerprint"`
	SourceSignal      string `json:"identitySourceFingerprint"`
	TurnHash          string `json:"turn_hash"`
	TurnHashSignal    string `json:"identityTurnHash"`
}

type voiceProfileToggleInput struct {
	Speaker           string `json:"speaker"`
	SpeakerSignal     string `json:"identitySpeaker"`
	Enabled           bool   `json:"enabled"`
	EnabledSignal     bool   `json:"voiceEnabled"`
	SourceFingerprint string `json:"source_fingerprint"`
	SourceSignal      string `json:"identitySourceFingerprint"`
	TurnHash          string `json:"turn_hash"`
	TurnHashSignal    string `json:"identityTurnHash"`
}

type voiceMatchInput struct {
	SourceFingerprint string `json:"source_fingerprint"`
	SourceSignal      string `json:"identitySourceFingerprint"`
	TurnHash          string `json:"turn_hash"`
	TurnHashSignal    string `json:"identityTurnHash"`
}

// HandleVoiceProfileEnroll enrolls one manually mapped speaker as a voice reference.
func HandleVoiceProfileEnroll(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		actorID, video, err := requireVoiceProfileWrite(c, sm, dbc)
		if err != nil {
			return err
		}
		var in voiceProfileEnrollInput
		if err := readVoiceProfileInput(c, &in); err != nil {
			return voiceProfileRespond(c, http.StatusBadRequest, "Invalid voice reference form data.", "")
		}
		in.Speaker = strings.TrimSpace(in.Speaker)
		in.Eligibility = strings.TrimSpace(in.Eligibility)
		in.Speaker = firstNonEmpty(in.Speaker, in.SpeakerSignal)
		in.Eligibility = firstNonEmpty(in.Eligibility, in.EligibilitySignal)
		in.SourceFingerprint = firstNonEmpty(in.SourceFingerprint, in.SourceSignal)
		in.TurnHash = firstNonEmpty(in.TurnHash, in.TurnHashSignal)
		in.Speaker = strings.TrimSpace(in.Speaker)
		in.Eligibility = strings.TrimSpace(in.Eligibility)
		in.SourceFingerprint = strings.TrimSpace(in.SourceFingerprint)
		in.TurnHash = strings.TrimSpace(in.TurnHash)
		if !speakerIdentitySourceVerified(in.SourceFingerprint, currentLocalAudioFingerprint(video), in.SourceFingerprint) {
			return voiceProfileRespond(c, http.StatusConflict, "The local audio changed. Reload speaker analysis before enrolling.", "")
		}
		_, verified, status, _ := verifiedSpeakerIdentity(c.Request().Context(), dbc, video, in.SourceFingerprint)
		if !verified || status != "succeeded" {
			return voiceProfileRespond(c, http.StatusConflict, "Current speaker analysis is unavailable. Reload it before enrolling.", "")
		}
		state, err := speakeridentity.Load(c.Request().Context(), dbc.Queries(c.Request().Context()), video.ID)
		if err != nil || !voiceRequestMatchesVersion(in.SourceFingerprint, in.TurnHash, state.SourceFingerprint, state.TurnHash) {
			return voiceProfileRespond(c, http.StatusConflict, "Diarization changed. Reload the current speaker label before enrolling.", "")
		}
		_, err = voicematch.Enroll(c.Request().Context(), dbc, voicematch.EnrollmentInput{
			VideoID: video.ID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash,
			Speaker: in.Speaker, Eligibility: in.Eligibility, ActorID: actorID,
		})
		if err != nil {
			return voiceProfileServiceError(c, err)
		}
		if voiceProfileRender(c) {
			sse := datastar.NewSSE(c.Response(), c.Request())
			if err := patchSpeakerIdentitySurfaces(c, dbc, sse, in.Speaker); err != nil {
				return err
			}
			return sse.PatchSignals([]byte(`{"voiceProfileError":"","voiceProfileNotice":"Voice reference queued. It becomes usable only with at least 12 seconds of clean speech."}`))
		}
		return c.JSON(http.StatusAccepted, map[string]string{"status": "queued"})
	}
}

// HandleVoiceProfileEnabled changes matching eligibility for a current mapped creator profile.
func HandleVoiceProfileEnabled(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		actorID, video, err := requireVoiceProfileWrite(c, sm, dbc)
		if err != nil {
			return err
		}
		var in voiceProfileToggleInput
		if err := readVoiceProfileInput(c, &in); err != nil {
			return voiceProfileRespond(c, http.StatusBadRequest, "Invalid voice matching control.", "")
		}
		in.Speaker = strings.TrimSpace(in.Speaker)
		in.Speaker = firstNonEmpty(in.Speaker, in.SpeakerSignal)
		in.Enabled = in.Enabled || in.EnabledSignal
		in.Speaker = strings.TrimSpace(in.Speaker)
		in.SourceFingerprint = strings.TrimSpace(firstNonEmpty(in.SourceFingerprint, in.SourceSignal))
		in.TurnHash = strings.TrimSpace(firstNonEmpty(in.TurnHash, in.TurnHashSignal))
		if !speakerIdentitySourceVerified(in.SourceFingerprint, currentLocalAudioFingerprint(video), in.SourceFingerprint) {
			return voiceProfileRespond(c, http.StatusConflict, "The local audio changed. Reload speaker analysis before changing this profile.", "")
		}
		state, verified, status, _ := verifiedSpeakerIdentity(c.Request().Context(), dbc, video, in.SourceFingerprint)
		if !verified || status != "succeeded" || !voiceRequestMatchesVersion(in.SourceFingerprint, in.TurnHash, state.SourceFingerprint, state.TurnHash) {
			return voiceProfileRespond(c, http.StatusConflict, "Current speaker analysis changed. Reload it before changing this profile.", "")
		}
		profile, err := voicematch.Info(c.Request().Context(), dbc, video.ID, in.Speaker)
		if errors.Is(err, voicematch.ErrNoProfile) || err == nil && !profile.PersonID.Valid {
			return voiceProfileRespond(c, http.StatusConflict, "No voice profile is linked to this speaker.", "")
		}
		if err != nil {
			return voiceProfileServiceError(c, err)
		}
		personIDs, personErr := loadSpeakerIdentityPersonIDs(c.Request().Context(), dbc, video.ID, state.SourceFingerprint, state.TurnHash)
		if personErr != nil {
			return voiceProfileServiceError(c, personErr)
		}
		personID := strings.TrimSpace(personIDs[in.Speaker])
		if personID == "" || personID != profile.PersonID.String() {
			return voiceProfileRespond(c, http.StatusConflict, "Map this speaker to this person first.", "")
		}
		if err := voicematch.SetEnabled(c.Request().Context(), dbc, video.ID, actorID, profile.PersonID, in.Enabled); err != nil {
			return voiceProfileServiceError(c, err)
		}
		if voiceProfileRender(c) {
			return patchSpeakerIdentitySurfaces(c, dbc, datastar.NewSSE(c.Response(), c.Request()), in.Speaker)
		}
		return c.JSON(http.StatusOK, map[string]bool{"enabled": in.Enabled})
	}
}

// HandleVoiceMatchQueue queues matching for current diarized speakers in one video.
func HandleVoiceMatchQueue(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, video, err := requireVoiceProfileWrite(c, sm, dbc)
		if err != nil {
			return err
		}
		var in voiceMatchInput
		if err := readVoiceProfileInput(c, &in); err != nil {
			return voiceProfileRespond(c, http.StatusBadRequest, "Invalid voice matching request.", "")
		}
		in.SourceFingerprint = strings.TrimSpace(in.SourceFingerprint)
		in.TurnHash = strings.TrimSpace(in.TurnHash)
		in.SourceFingerprint = firstNonEmpty(in.SourceFingerprint, in.SourceSignal)
		in.TurnHash = firstNonEmpty(in.TurnHash, in.TurnHashSignal)
		in.SourceFingerprint = strings.TrimSpace(in.SourceFingerprint)
		in.TurnHash = strings.TrimSpace(in.TurnHash)
		if !speakerIdentitySourceVerified(in.SourceFingerprint, currentLocalAudioFingerprint(video), in.SourceFingerprint) {
			return voiceProfileRespond(c, http.StatusConflict, "The local audio changed. Reload speaker analysis before matching.", "")
		}
		state, verified, status, _ := verifiedSpeakerIdentity(c.Request().Context(), dbc, video, in.SourceFingerprint)
		if !verified || status != "succeeded" || !voiceRequestMatchesVersion(in.SourceFingerprint, in.TurnHash, state.SourceFingerprint, state.TurnHash) {
			return voiceProfileRespond(c, http.StatusConflict, "Current speaker analysis is unavailable or changed. Reload it before matching.", "")
		}
		eligible, err := voicematch.HasEligibleProfiles(c.Request().Context(), dbc.Queries(c.Request().Context()), video.ID)
		if err != nil {
			return voiceProfileServiceError(c, err)
		}
		if !eligible {
			return voiceProfileRespond(c, http.StatusConflict, "No eligible voice references are ready yet. Enroll and process a clean reference first.", "")
		}
		if err := voicematch.Queue(c.Request().Context(), video.ID.String(), in.SourceFingerprint, in.TurnHash); err != nil {
			return voiceProfileServiceError(c, err)
		}
		if voiceProfileRender(c) {
			sse := datastar.NewSSE(c.Response(), c.Request())
			if err := sse.PatchSignals([]byte(`{"voiceMatchQueued":true,"voiceProfileError":""}`)); err != nil {
				return err
			}
			return nil
		}
		return c.JSON(http.StatusAccepted, map[string]string{"status": "queued"})
	}
}

func voiceRequestMatchesVersion(sourceFingerprint, turnHash, currentFingerprint, currentTurnHash string) bool {
	sourceFingerprint = strings.TrimSpace(sourceFingerprint)
	turnHash = strings.TrimSpace(turnHash)
	return sourceFingerprint != "" && turnHash != "" &&
		sourceFingerprint == strings.TrimSpace(currentFingerprint) &&
		turnHash == strings.TrimSpace(currentTurnHash)
}

func requireVoiceProfileWrite(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection) (pgtype.UUID, *db.Video, error) {
	userID, _, err := common.RequireSessionUser(c, sm)
	if err != nil {
		return pgtype.UUID{}, nil, err
	}
	videoID, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return pgtype.UUID{}, nil, err
	}
	video, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite)
	return userID, video, err
}

func readVoiceProfileInput(c echo.Context, out any) error {
	if strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") {
		return datastar.ReadSignals(c.Request(), out)
	}
	return c.Bind(out)
}

func voiceProfileRender(c echo.Context) bool {
	return strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") || c.QueryParam("render") == "1"
}

func voiceProfileRespond(c echo.Context, status int, message, signal string) error {
	if !voiceProfileRender(c) {
		return c.JSON(status, map[string]string{"error": message})
	}
	payload, err := json.Marshal(map[string]string{"voiceProfileError": message})
	if err != nil {
		return err
	}
	if signal != "" {
		payload = []byte(signal)
	}
	return datastar.NewSSE(c.Response(), c.Request()).PatchSignals(payload)
}

func voiceProfileServiceError(c echo.Context, err error) error {
	switch {
	case errors.Is(err, voicematch.ErrStale):
		return voiceProfileRespond(c, http.StatusConflict, "Speaker analysis changed. Reload it before trying again.", "")
	case errors.Is(err, voicematch.ErrInvalidInput):
		return voiceProfileRespond(c, http.StatusBadRequest, "Check the voice reference eligibility and speaker mapping.", "")
	case errors.Is(err, voicematch.ErrIneligible):
		return voiceProfileRespond(c, http.StatusBadRequest, "A reference can be enrolled only for a public figure or a person who has consented.", "")
	default:
		return voiceProfileRespond(c, http.StatusInternalServerError, "Voice matching could not be queued.", "")
	}
}
