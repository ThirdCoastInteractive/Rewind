package video_api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/people"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const speakerIdentityPersonNameRunes = 80

type speakerIdentityCreateInput struct {
	speakerIdentitySaveInput
	Name       string `json:"name"`
	NameSignal string `json:"identityNewPerson"`
}

// HandleSpeakerIdentityDialog fills the transcript speaker dialog for one label.
// It loads the identity form only, not the analysis timeline.
func HandleSpeakerIdentityDialog(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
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
		view, err := buildSpeakerIdentityDialogView(ctx, dbc, video, c.QueryParam("speaker"), writeErr == nil)
		if err != nil {
			return err
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := speakerIdentitySignalPatchOnSSE(sse, speakerIdentityDialogSignals(view, speakerIdentityDialogTicket(c.QueryParam("ticket")))); err != nil {
			return err
		}
		return sse.PatchElementTempl(templates.SpeakerIdentityDialogBody(view), datastar.WithSelectorID("speaker-identity-dialog-body"))
	}
}

// HandleSpeakerIdentityCreatePerson creates a person, or uses the existing one, and links the speaker.
func HandleSpeakerIdentityCreatePerson(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		video, err := common.RequireVideo(c, dbc.Queries(ctx), videoID, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}
		var in speakerIdentityCreateInput
		if err := datastar.ReadSignals(c.Request(), &in); err != nil {
			return speakerIdentityRespond(c, true, http.StatusBadRequest, "Invalid identity form data.")
		}
		normalizeSpeakerIdentityInput(&in.speakerIdentitySaveInput)
		name := people.NormalizeName(firstNonEmpty(in.Name, in.NameSignal))
		if name == "" || utf8.RuneCountInString(name) > speakerIdentityPersonNameRunes {
			return speakerIdentityRespond(c, true, http.StatusBadRequest, "Enter a name.")
		}
		personID, personName, wikiTree, wikiSlug, color, err := createSpeakerIdentityPerson(ctx, dbc, name)
		if err != nil {
			return speakerIdentityRespond(c, true, http.StatusBadRequest, speakerIdentityPersonMessage(err))
		}
		in.PersonID = personID
		if strings.TrimSpace(in.DisplayName) == "" {
			in.DisplayName = personName
		}
		if strings.TrimSpace(in.WikiTree) == "" && strings.TrimSpace(in.WikiSlug) == "" {
			in.WikiTree = wikiTree
			in.WikiSlug = wikiSlug
		}
		in.PersonColor = color
		return applySpeakerIdentity(c, dbc, video, userID, in.speakerIdentitySaveInput, true, true)
	}
}

func createSpeakerIdentityPerson(ctx context.Context, dbc *db.DatabaseConnection, name string) (id, personName, wikiTree, wikiSlug, color string, err error) {
	if dbc == nil {
		return "", "", "", "", "", errSpeakerIdentityCreate
	}
	store := people.NewStore(dbc)
	roster, err := store.List(ctx, people.ListFilter{})
	if err != nil {
		slog.Error("list people for speaker dialog", "error", err)
		return "", "", "", "", "", errSpeakerIdentityCreate
	}
	pages, err := store.CreatorPages(ctx)
	if err != nil {
		slog.Error("list creator pages for speaker dialog", "error", err)
		return "", "", "", "", "", errSpeakerIdentityCreate
	}
	plan, err := people.PlanCreate(ctx, name, nil, roster, pages)
	if err != nil {
		return "", "", "", "", "", errSpeakerIdentityCreate
	}
	switch plan.Status {
	case "ambiguous":
		return "", "", "", "", "", speakerIdentityAmbiguous(plan)
	case "duplicate":
		if plan.Person == nil || strings.TrimSpace(plan.Person.ID) == "" {
			return "", "", "", "", "", errSpeakerIdentityCreate
		}
		tree, slug := "", ""
		if plan.Person.WikiTree != "" && plan.Person.WikiSlug != "" {
			tree, slug = plan.Person.WikiTree, plan.Person.WikiSlug
		}
		return plan.Person.ID, firstNonEmpty(plan.Person.Name, name), tree, slug, "", nil
	default:
		if !plan.Write {
			return "", "", "", "", "", errSpeakerIdentityCreate
		}
		created, err := store.ApplyCreate(ctx, plan, false)
		if err != nil || created.ID == "" {
			slog.Error("create person from speaker dialog", "error", err)
			return "", "", "", "", "", errSpeakerIdentityCreate
		}
		color, err = people.ReadPersonColor(ctx, dbc.Pool, created.ID)
		if err != nil {
			slog.Error("read person color", "error", err, "person_id", created.ID)
		}
		return created.ID, firstNonEmpty(created.Name, name), created.WikiTree, created.WikiSlug, color, nil
	}
}

func speakerIdentityAmbiguous(plan people.CreatePlan) error {
	names := people.CandidateNames(plan.Candidates)
	if len(names) == 0 {
		return errSpeakerIdentityAmbiguous
	}
	return errors.New("More than one match: " + strings.Join(names, ", ") + ".")
}

func speakerIdentityPersonMessage(err error) string {
	if err == nil {
		return errSpeakerIdentityCreate.Error()
	}
	text := strings.TrimSpace(err.Error())
	switch text {
	case errSpeakerIdentityCreate.Error(), errSpeakerIdentityAmbiguous.Error():
		return text
	}
	const prefix = "More than one match: "
	if strings.HasPrefix(text, prefix) && len(text) < 400 && !strings.Contains(text, "\n") {
		return text
	}
	return errSpeakerIdentityCreate.Error()
}

var (
	errSpeakerIdentityCreate    = errors.New("Could not create that person.")
	errSpeakerIdentityAmbiguous = errors.New("More than one person matches that name.")
)

func patchSpeakerIdentityDialogSaved(sse *datastar.ServerSentEventGenerator) error {
	if err := speakerIdentitySignalPatchOnSSE(sse, map[string]any{
		"speakerIdentityRev":    time.Now().UnixMilli(),
		"identityDirty":         false,
		"identityNewPerson":     "",
		"voiceEligibilityDirty": false,
		"speakerIdentityError":  "",
	}); err != nil {
		return err
	}
	if err := sse.PatchElements(transcriptIndexRevElement(), datastar.WithSelectorID("transcript-index-rev")); err != nil {
		return err
	}
	return sse.ExecuteScript(`document.getElementById('speaker-identity-dialog')?.close()`)
}

func speakerIdentityDialogSignals(view templates.AudioAnalysisView, ticket string) map[string]any {
	selection := view.IdentityWikiSelection
	if strings.TrimSpace(selection) == "" {
		selection = "|"
	}
	return map[string]any{
		"speakerIdentityTicketEcho": ticket,
		"identitySpeaker":           view.IdentitySpeaker,
		"identityDisplayName":       view.IdentityDisplayName,
		"identityCreatorID":         view.IdentityCreatorID,
		"identityPersonID":          view.IdentityPersonID,
		"identityPersonColor":       view.IdentityPersonColor,
		"identityWikiTree":          view.IdentityWikiTree,
		"identityWikiSlug":          view.IdentityWikiSlug,
		"identityWikiSelection":     selection,
		"identityWikiQuery":         "",
		"identitySourceFingerprint": view.SourceFingerprint,
		"identityTurnHash":          view.TurnHash,
		"speakerIdentityError":      view.IdentityError,
		"voiceProfileError":         view.VoiceProfileError,
		"voiceProfileNotice":        "",
		"voiceEligibility":          view.IdentityEligibility,
		"voiceEligibilityDirty":     false,
		"identityDirty":             false,
		"identityNewPerson":         "",
		"identityDetailsOpen":       true,
	}
}

func speakerIdentityDialogTicket(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 12 {
		return ""
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return raw
}

func buildSpeakerIdentityDialogView(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, speaker string, canEdit bool) (templates.AudioAnalysisView, error) {
	view := templates.AudioAnalysisView{
		SpeakerStatus: "missing",
		Identities:    map[string]components.SpeakerBadge{},
		VoiceProfiles: map[string]templates.AudioVoiceProfile{},
		CanEdit:       canEdit,
	}
	if video != nil {
		view.VideoID = video.ID.String()
	}
	state, verified, status, message := verifiedSpeakerIdentity(ctx, dbc, video, "")
	view.SpeakerStatus = status
	if !verified {
		view.IdentityError = message
		view.CanEdit = false
		return view, nil
	}
	label, ok := exactSpeakerLabel(state.Turns, speaker)
	if !ok {
		view.IdentityError = "That speaker is not in this video."
		view.CanEdit = false
		return view, nil
	}
	view.IdentitySpeaker = label
	view.SourceFingerprint = state.SourceFingerprint
	view.TurnHash = state.TurnHash
	view.SpeakerLabels = []string{label}

	personIDs, personErr := loadSpeakerIdentityPersonIDs(ctx, dbc, video.ID, state.SourceFingerprint, state.TurnHash)
	if personErr != nil {
		view.IdentityError = "Could not load speaker identity choices."
	}
	if personIDs == nil {
		personIDs = map[string]string{}
	}
	personID := personIDs[label]
	if personID == "" {
		personID = personIDs[normalizeAudioSpeaker(label)]
	}
	lookup := label
	if _, mapped := state.Identities[label]; !mapped {
		for key := range state.Identities {
			if strings.EqualFold(strings.TrimSpace(key), label) {
				lookup = key
				break
			}
		}
	}
	identity, mapped := state.Identities[lookup]
	colors, colorErr := loadSpeakerPersonColors(ctx, dbc, []string{personID, identity.PersonID})
	if colorErr != nil && view.IdentityError == "" {
		view.IdentityError = "Could not load speaker colors."
	}
	if colors == nil {
		colors = map[string]string{}
	}
	view.Identities[label] = speakerBadge(state, lookup, colors)
	view.IdentityPersonID = personID
	view.IdentityCreatorID = personID
	view.IdentityPersonColor = strings.TrimSpace(colors[personID])
	view.CanEnrollVoiceProfile = canEdit && personID != "" && (!mapped || !identity.IsAuto)
	if mapped {
		view.IdentityDisplayName = identity.DisplayName
		view.IdentityWikiTree = identity.WikiTree
		view.IdentityWikiSlug = identity.WikiSlug
		view.IdentityWikiSelection = identity.WikiTree + "|" + identity.WikiSlug
	} else {
		view.IdentityWikiSelection = "|"
	}
	if personID != "" {
		profile, found, profileErr := loadSpeakerVoiceProfile(ctx, dbc, video.ID, label)
		if profileErr != nil {
			view.VoiceProfileError = "Could not load voice reference status."
		} else if found {
			profile.PersonID = personID
			profile.CreatorID = personID
			view.VoiceProfiles[label] = profile
			view.IdentityEligibility = profile.Eligibility
			view.IdentityHasVoiceProfile = true
		}
	}
	if !canEdit {
		view.CanEdit = false
		if view.IdentityError == "" {
			view.IdentityError = "Speaker assignment needs edit access."
		}
		return view, nil
	}
	peopleRows, peopleErr := listSpeakerIdentityPeople(ctx, dbc, view.IdentityPersonID)
	if peopleErr != nil {
		view.IdentityError = "Could not load speaker identity choices."
	} else {
		view.PersonOptions = peopleRows
		fillIdentityWikiFromPerson(&view)
	}
	view.PersonColorSwatches = personSwatchesForIdentity(ctx, dbc)
	wiki, wikiErr := speakerIdentityWikiOptions(ctx, dbc, video, "", view.IdentityWikiTree, view.IdentityWikiSlug)
	if wikiErr != nil {
		view.IdentityError = "Could not load speaker identity choices."
	} else {
		view.WikiOptions = wiki
	}
	return view, nil
}

func personSwatchesForIdentity(ctx context.Context, dbc *db.DatabaseConnection) []people.ColorSwatch {
	swatches, err := people.AvailableSwatches(ctx, dbc.Pool)
	if err != nil {
		slog.Error("load available person colors", "error", err)
	}
	return swatches
}

func exactSpeakerLabel(turns []analysistimeline.Turn, raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	folded := ""
	for _, turn := range turns {
		label := strings.TrimSpace(turn.Speaker)
		if label == raw {
			return label, true
		}
		if folded == "" && strings.EqualFold(label, raw) {
			folded = label
		}
	}
	if folded != "" {
		return folded, true
	}
	if normalizeAudioSpeaker(raw) != "anonymous" {
		return "", false
	}
	for _, turn := range turns {
		if normalizeAudioSpeaker(turn.Speaker) != "anonymous" {
			continue
		}
		label := strings.TrimSpace(turn.Speaker)
		if label == "" {
			return "anonymous", true
		}
		return label, true
	}
	return "", false
}
