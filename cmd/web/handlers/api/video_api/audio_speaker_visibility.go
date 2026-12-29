package video_api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type audioSpeakerVisibilityInput struct {
	Speaker    string `json:"audioVisibilitySpeaker"`
	Hidden     bool   `json:"audioVisibilityHidden"`
	Source     string `json:"audioVisibilitySource"`
	TurnHash   string `json:"audioVisibilityTurnHash"`
	Filter     string `json:"audioSpeaker"`
	Page       int    `json:"audioPage"`
	Identity   string `json:"identitySpeaker"`
	HiddenOpen bool   `json:"audioHiddenOpen"`
}

// HandleAudioSpeakerVisibility hides or restores one detected speaker in a video's analysis summary and timeline.
func HandleAudioSpeakerVisibility(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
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
		var input audioSpeakerVisibilityInput
		if err := datastar.ReadSignals(c.Request(), &input); err != nil {
			return audioSpeakerVisibilityError(c, "Could not read the speaker visibility request.")
		}
		input.Speaker = normalizeAudioSpeaker(input.Speaker)
		if input.Speaker == "" {
			return audioSpeakerVisibilityError(c, "Choose a detected speaker.")
		}
		view, err := buildAudioAnalysisView(ctx, dbc, video, input.Filter, strconv.Itoa(maxInt(input.Page, 1)), input.Identity, true)
		if err != nil {
			return audioSpeakerVisibilityError(c, "Could not load the current speaker analysis.", input.HiddenOpen)
		}
		if !audioSpeakerVisibilityScopeMatches(input.Source, input.TurnHash, view.VisibilitySourceFingerprint, view.VisibilityTurnHash) {
			return audioSpeakerVisibilityError(c, "Speaker analysis changed. Reload the analysis before changing visibility.", input.HiddenOpen)
		}
		choices := view.SpeakerLabels
		if !input.Hidden {
			choices = view.HiddenSpeakers
		}
		speaker, ok := audioSpeakerVisibilityChoice(input.Speaker, choices)
		if !ok {
			return audioSpeakerVisibilityError(c, "That speaker is no longer available. Reload the analysis and try again.", input.HiddenOpen)
		}
		q := dbc.Queries(ctx)
		if input.Hidden {
			err = q.HideAudioSpeaker(ctx, &db.HideAudioSpeakerParams{
				VideoID: videoID, SourceFingerprint: input.Source, TurnHash: input.TurnHash, Speaker: speaker,
			})
		} else {
			err = q.RestoreAudioSpeaker(ctx, &db.RestoreAudioSpeakerParams{
				VideoID: videoID, SourceFingerprint: input.Source, TurnHash: input.TurnHash, Speaker: speaker,
			})
		}
		if err != nil {
			return audioSpeakerVisibilityError(c, "Could not save speaker visibility.", input.HiddenOpen)
		}
		filter := input.Filter
		if input.Hidden && strings.EqualFold(normalizeAudioSpeaker(filter), speaker) {
			filter = ""
		}
		view, err = buildAudioAnalysisView(ctx, dbc, video, filter, strconv.Itoa(maxInt(input.Page, 1)), input.Identity, true)
		if err != nil {
			return audioSpeakerVisibilityError(c, "Could not refresh the speaker analysis.", input.HiddenOpen)
		}
		view.HiddenOpen = input.HiddenOpen
		view.VisibilityError = ""
		sse := datastar.NewSSE(c.Response(), c.Request())
		return patchAudioAnalysis(sse, view)
	}
}

func audioSpeakerVisibilityScopeValid(sourceFingerprint, turnHash string) bool {
	return strings.TrimSpace(sourceFingerprint) != "" && strings.TrimSpace(turnHash) != ""
}

func audioSpeakerVisibilityScopeMatches(sourceFingerprint, turnHash, currentFingerprint, currentTurnHash string) bool {
	return audioSpeakerVisibilityScopeValid(currentFingerprint, currentTurnHash) &&
		sourceFingerprint == currentFingerprint && turnHash == currentTurnHash
}

func audioSpeakerVisibilityChoice(raw string, labels []string) (string, bool) {
	want := strings.ToLower(normalizeAudioSpeaker(raw))
	for _, label := range labels {
		if strings.ToLower(normalizeAudioSpeaker(label)) == want {
			return label, true
		}
	}
	return "", false
}

func audioSpeakerVisibilityError(c echo.Context, message string, hiddenOpen ...bool) error {
	sse := datastar.NewSSE(c.Response(), c.Request())
	open := false
	if len(hiddenOpen) > 0 {
		open = hiddenOpen[0]
	}
	body, err := json.Marshal(map[string]any{
		"audioVisibilityError": message, "speakerVisibilitySaving": false, "audioHiddenOpen": open,
	})
	if err != nil {
		return err
	}
	return sse.PatchSignals(body)
}

func maxInt(value, minimum int) int {
	if value < minimum {
		return minimum
	}
	return value
}
