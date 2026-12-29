package video_api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

func TestSpeakerIdentityJSONErrorsPreserveHTTPStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		msg  string
	}{
		{name: "stale", code: 409, msg: "Diarization changed."},
		{name: "invalid", code: 400, msg: "Choose an existing creator."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(httptest.NewRequest("POST", "/", nil), rec)
			if err := speakerIdentityRespond(c, false, tc.code, tc.msg); err != nil {
				t.Fatal(err)
			}
			if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.msg) {
				t.Fatalf("response = %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestSpeakerIdentitySSEErrorOnlyPatchesErrorSignal(t *testing.T) {
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(httptest.NewRequest("POST", "/", nil), rec)
	if err := speakerIdentityRespond(c, true, 409, "Diarization changed."); err != nil {
		t.Fatal(err)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "speakerIdentityError") || !strings.Contains(body, "Diarization changed.") {
		t.Fatalf("error signal missing from SSE response: %s", body)
	}
	for _, field := range []string{"identityDirty", "identityDisplayName", "identityCreatorID", "identityWikiTree", "identityTurnHash"} {
		if strings.Contains(body, field) {
			t.Fatalf("error response would overwrite draft signal %q: %s", field, body)
		}
	}
}

func TestSpeakerIdentitySuccessResetsOnlySavedEditorFields(t *testing.T) {
	state := speakeridentity.State{
		SourceFingerprint: "media-hash",
		TurnHash:          "turn-hash",
		Turns:             []analysistimeline.Turn{{Start: 0, End: 100, Speaker: "speaker_0"}},
		Identities: map[string]speakeridentity.Identity{
			"speaker_0": {Speaker: "speaker_0", DisplayName: "Confirmed", CreatorID: "creator-id", WikiTree: "creator", WikiSlug: "confirmed"},
		},
	}
	encoded, err := json.Marshal(speakerIdentitySavedSignals(state, " speaker_0 "))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"speakerIdentityError":      "",
		"identitySpeaker":           "speaker_0",
		"identityDisplayName":       "Confirmed",
		"identityCreatorID":         "creator-id",
		"identityWikiTree":          "creator",
		"identityWikiSlug":          "confirmed",
		"identityWikiSelection":     "creator|confirmed",
		"identitySourceFingerprint": "media-hash",
		"identityTurnHash":          "turn-hash",
		"identityDirty":             false,
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("signal %s = %#v, want %#v", key, got[key], value)
		}
	}
	if _, ok := got["turns"]; ok {
		t.Fatal("success signal included all diarized turns")
	}
}

func TestNormalizeSpeakerIdentityInputSupportsPayloadAndSignals(t *testing.T) {
	request := httptest.NewRequest("POST", "/", strings.NewReader(`{"speaker":"speaker_0","display_name":"Confirmed","creator_id":"creator-id","wiki_tree":"creator","wiki_slug":"confirmed","source_fingerprint":"media-hash","turn_hash":"turn-hash"}`))
	var input speakerIdentitySaveInput
	if err := datastar.ReadSignals(request, &input); err != nil {
		t.Fatal(err)
	}
	normalizeSpeakerIdentityInput(&input)
	if input.Speaker != "speaker_0" || input.DisplayName != "Confirmed" || input.CreatorID != "creator-id" || input.WikiTree != "creator" || input.WikiSlug != "confirmed" || input.SourceFingerprint != "media-hash" || input.TurnHash != "turn-hash" {
		t.Fatalf("snake-case POST payload changed unexpectedly: %#v", input)
	}
	request = httptest.NewRequest("POST", "/", strings.NewReader(`{"identitySpeaker":"speaker_1","identityDisplayName":"Signal Name","identityCreatorID":"creator-id","identityWikiTree":"topic","identityWikiSlug":"speaker","identitySourceFingerprint":"media-2","identityTurnHash":"turn-2"}`))
	input = speakerIdentitySaveInput{}
	if err := datastar.ReadSignals(request, &input); err != nil {
		t.Fatal(err)
	}
	normalizeSpeakerIdentityInput(&input)
	if input.Speaker != "speaker_1" || input.DisplayName != "Signal Name" || input.CreatorID != "creator-id" || input.WikiTree != "topic" || input.WikiSlug != "speaker" || input.SourceFingerprint != "media-2" || input.TurnHash != "turn-2" {
		t.Fatalf("DataStar signal body did not normalize: %#v", input)
	}
	input = speakerIdentitySaveInput{
		SpeakerSignal: "speaker_1", DisplayNameSignal: "Signal Name", CreatorIDSignal: "creator-id",
		WikiTreeSignal: "topic", WikiSlugSignal: "speaker", SourceSignal: "media-2", TurnHashSignal: "turn-2",
	}
	normalizeSpeakerIdentityInput(&input)
	if input.Speaker != "speaker_1" || input.DisplayName != "Signal Name" || input.CreatorID != "creator-id" || input.WikiTree != "topic" || input.WikiSlug != "speaker" || input.SourceFingerprint != "media-2" || input.TurnHash != "turn-2" {
		t.Fatalf("DataStar signals did not normalize: %#v", input)
	}
}
