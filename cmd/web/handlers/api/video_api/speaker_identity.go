package video_api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type speakerIdentitySaveInput struct {
	VoiceEligibility       string `json:"voice_eligibility"`
	VoiceEligibilitySignal string `json:"voiceEligibility"`
	Speaker                string `json:"speaker"`
	SpeakerSignal          string `json:"identitySpeaker"`
	DisplayName            string `json:"display_name"`
	DisplayNameSignal      string `json:"identityDisplayName"`
	PersonID               string `json:"person_id"`
	PersonIDSignal         string `json:"identityPersonID"`
	PersonColor            string `json:"person_color"`
	PersonColorSignal      string `json:"identityPersonColor"`
	CreatorID              string `json:"creator_id"`
	CreatorIDSignal        string `json:"identityCreatorID"`
	WikiTree               string `json:"wiki_tree"`
	WikiTreeSignal         string `json:"identityWikiTree"`
	WikiSlug               string `json:"wiki_slug"`
	WikiSlugSignal         string `json:"identityWikiSlug"`
	SourceFingerprint      string `json:"source_fingerprint"`
	SourceSignal           string `json:"identitySourceFingerprint"`
	TurnHash               string `json:"turn_hash"`
	TurnHashSignal         string `json:"identityTurnHash"`
}

// HandleSpeakerIdentitySave stores a confirmed identity for one current diarized speaker.
func HandleSpeakerIdentitySave(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		q := dbc.Queries(c.Request().Context())
		video, err := common.RequireVideo(c, q, videoID, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}

		var in speakerIdentitySaveInput
		isDatastar := strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true")
		if isDatastar {
			if err := datastar.ReadSignals(c.Request(), &in); err != nil {
				return speakerIdentityRespond(c, true, http.StatusBadRequest, "Invalid identity form data.")
			}
		} else if err := c.Bind(&in); err != nil {
			return speakerIdentityRespond(c, c.QueryParam("render") == "1", http.StatusBadRequest, "Invalid identity form data.")
		}
		normalizeSpeakerIdentityInput(&in)
		return applySpeakerIdentity(c, dbc, video, userID, in, isDatastar || c.QueryParam("render") == "1", c.QueryParam("dialog") == "1")
	}
}

func applySpeakerIdentity(c echo.Context, dbc *db.DatabaseConnection, video *db.Video, userID pgtype.UUID, in speakerIdentitySaveInput, render bool, dialog bool) error {
	// The browser-provided provenance must also identify the media currently in local storage.
	currentMediaFingerprint := currentLocalAudioFingerprint(video)
	if currentMediaFingerprint == "" || currentMediaFingerprint != strings.TrimSpace(in.SourceFingerprint) {
		return speakerIdentityRespond(c, render, http.StatusConflict,
			"The audio source changed. Reload the transcript before confirming this speaker.")
	}

	var personID pgtype.UUID
	if strings.TrimSpace(in.PersonID) != "" {
		if err := personID.Scan(strings.TrimSpace(in.PersonID)); err != nil || !personID.Valid {
			return speakerIdentityRespond(c, render, http.StatusBadRequest, "Choose an existing person.")
		}
	}
	videoID := video.ID
	state, savedColor, err := saveSpeakerPersonIdentity(c.Request().Context(), dbc, speakeridentity.SaveInput{
		VideoID: videoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash,
		Speaker: in.Speaker, DisplayName: in.DisplayName,
		WikiTree: in.WikiTree, WikiSlug: in.WikiSlug, ActorID: userID,
		VoiceEligibility: in.VoiceEligibility, PersonID: personID, ExpectedTenantID: video.TenantID,
	}, in.PersonColor)
	if err != nil {
		switch {
		case errors.Is(err, errPersonColorFormat), errors.Is(err, errPersonColorTaken):
			status, message := speakerPersonColorStatus(err)
			return speakerIdentityRespond(c, render, status, message)
		case errors.Is(err, speakeridentity.ErrStale):
			return speakerIdentityRespond(c, render, http.StatusConflict,
				"Diarization changed. Reload the transcript and confirm the current speaker label.")
		case errors.Is(err, speakeridentity.ErrInvalidSpeaker):
			return speakerIdentityRespond(c, render, http.StatusConflict,
				"That speaker label is no longer present. Reload the transcript before saving.")
		case errors.Is(err, speakeridentity.ErrInvalidReference):
			return speakerIdentityRespond(c, render, http.StatusBadRequest,
				"Choose an existing person. The wiki page must exist in this video’s tenant.")
		case errors.Is(err, speakeridentity.ErrInvalidInput):
			return speakerIdentityRespond(c, render, http.StatusBadRequest,
				"Check the speaker name and wiki page fields and try again.")
		default:
			return speakerIdentityRespond(c, render, http.StatusInternalServerError, "Could not save the speaker identity.")
		}
	}
	if render {
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		signals := speakerIdentitySavedSignals(state, in.Speaker)
		signals["identityPersonID"] = strings.TrimSpace(in.PersonID)
		signals["identityPersonColor"] = savedColor
		if err := speakerIdentitySignalPatchOnSSE(sse, signals); err != nil {
			return err
		}
		if dialog {
			return patchSpeakerIdentityDialogSaved(sse)
		}
		return patchSpeakerIdentitySurfaces(c, dbc, sse, in.Speaker)
	}
	return c.JSON(http.StatusOK, state)
}

func speakerIdentityRespond(c echo.Context, render bool, status int, message string) error {
	if !render {
		return c.JSON(status, map[string]string{"error": message})
	}
	return speakerIdentitySignalPatch(c, map[string]any{"speakerIdentityError": message})
}

func speakerIdentitySignalPatch(c echo.Context, payload map[string]any) error {
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return speakerIdentitySignalPatchOnSSE(sse, payload)
}

func speakerIdentitySignalPatchOnSSE(sse *datastar.ServerSentEventGenerator, payload map[string]any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return sse.PatchSignals(body)
}

func speakerIdentitySavedSignals(state speakeridentity.State, speaker string) map[string]any {
	speaker = strings.TrimSpace(speaker)
	saved := state.Identities[speaker]
	return map[string]any{
		"speakerIdentityError":      "",
		"identitySpeaker":           speaker,
		"identityDisplayName":       saved.DisplayName,
		"identityCreatorID":         saved.CreatorID,
		"identityWikiTree":          saved.WikiTree,
		"identityWikiSlug":          saved.WikiSlug,
		"identityWikiSelection":     saved.WikiTree + "|" + saved.WikiSlug,
		"identitySourceFingerprint": state.SourceFingerprint,
		"identityTurnHash":          state.TurnHash,
		"identityDirty":             false,
	}
}

func normalizeSpeakerIdentityInput(in *speakerIdentitySaveInput) {
	in.VoiceEligibility = strings.TrimSpace(firstNonEmpty(in.VoiceEligibility, in.VoiceEligibilitySignal))
	in.Speaker = firstNonEmpty(in.Speaker, in.SpeakerSignal)
	in.DisplayName = firstNonEmpty(in.DisplayName, in.DisplayNameSignal)
	in.PersonID = firstNonEmpty(in.PersonID, in.PersonIDSignal)
	in.PersonColor = firstNonEmpty(in.PersonColor, in.PersonColorSignal)
	in.CreatorID = firstNonEmpty(in.CreatorID, in.CreatorIDSignal)
	in.WikiTree = firstNonEmpty(in.WikiTree, in.WikiTreeSignal)
	in.WikiSlug = firstNonEmpty(in.WikiSlug, in.WikiSlugSignal)
	in.SourceFingerprint = firstNonEmpty(in.SourceFingerprint, in.SourceSignal)
	in.TurnHash = firstNonEmpty(in.TurnHash, in.TurnHashSignal)
}

func saveSpeakerPersonIdentity(ctx context.Context, dbc *db.DatabaseConnection, in speakeridentity.SaveInput, rawColor string) (speakeridentity.State, string, error) {
	if dbc == nil || dbc.Pool == nil {
		return speakeridentity.State{}, "", speakeridentity.ErrInvalidInput
	}
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return speakeridentity.State{}, "", err
	}
	defer tx.Rollback(ctx)
	if err := speakeridentity.SavePersonInTx(ctx, tx, in); err != nil {
		return speakeridentity.State{}, "", err
	}
	color, err := saveSpeakerPersonColor(ctx, db.New(tx), in.PersonID, rawColor)
	if err != nil {
		return speakeridentity.State{}, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return speakeridentity.State{}, "", err
	}
	state, err := speakeridentity.Load(ctx, dbc.Queries(ctx), in.VideoID)
	return state, color, err
}

var (
	errPersonColorFormat = errors.New("person color format")
	errPersonColorTaken  = errors.New("person color taken")
)

func canonicalPersonColor(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) != 7 || raw[0] != '#' {
		return "", errPersonColorFormat
	}
	for _, r := range raw[1:] {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		default:
			return "", errPersonColorFormat
		}
	}
	return strings.ToLower(raw), nil
}

func speakerPersonColorStatus(err error) (int, string) {
	switch {
	case errors.Is(err, errPersonColorFormat):
		return http.StatusBadRequest, "Enter a color like #rrggbb."
	case errors.Is(err, errPersonColorTaken):
		return http.StatusConflict, "That color is already used by someone else."
	case errors.Is(err, speakeridentity.ErrInvalidReference):
		return http.StatusBadRequest, "Choose an existing person."
	default:
		return http.StatusInternalServerError, "Could not save the speaker identity."
	}
}

// An empty color leaves the person's current color unchanged.
func saveSpeakerPersonColor(ctx context.Context, q *db.Queries, personID pgtype.UUID, raw string) (string, error) {
	color, err := canonicalPersonColor(raw)
	if err != nil || color == "" || !personID.Valid {
		return "", err
	}
	if q == nil {
		return "", errors.New("video or database is unavailable")
	}
	taken, err := q.SpeakerIdentitySaveSpeakerPersonColor(ctx, &db.SpeakerIdentitySaveSpeakerPersonColorParams{ID: personID, Color: &color})
	if err != nil {
		return "", err
	}
	if taken {
		return "", errPersonColorTaken
	}
	tag, err := q.SpeakerIdentitySaveSpeakerPersonColor2(ctx, &db.SpeakerIdentitySaveSpeakerPersonColor2Params{ID: personID, Color: &color})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return "", errPersonColorTaken
		}
		return "", err
	}
	if tag == 0 {
		return "", speakeridentity.ErrInvalidReference
	}
	return color, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
