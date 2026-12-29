package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/templates/components"
)

func TestSpeakerIdentityDialogAssignsAndCreatesPeople(t *testing.T) {
	shell := bytes.Buffer{}
	if err := SpeakerIdentityDialog("video-1").Render(context.Background(), &shell); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"speaker-identity-dialog", "speaker-identity-load", "data-speaker-identity-key", "speakerIdentityTicket"} {
		if !strings.Contains(shell.String(), want) {
			t.Errorf("dialog shell missing %q", want)
		}
	}
	if !strings.Contains(speakerIdentityDialogLoad("video-1"), "speaker-identity-dialog") || !strings.Contains(speakerIdentityDialogLoad("video-1"), "speakerIdentityTicket") {
		t.Fatalf("load action = %s", speakerIdentityDialogLoad("video-1"))
	}
	view := AudioAnalysisView{
		VideoID: "video-1", IdentitySpeaker: "speaker_3", IdentityDisplayName: "Host",
		CanEdit: true, SourceFingerprint: "media", TurnHash: "turns",
		PersonOptions: []AudioPersonOption{{ID: "person-1", Name: "Host"}},
		Identities:    map[string]components.SpeakerBadge{"speaker_3": {Speaker: "speaker_3", DisplayName: "Host"}},
	}
	body := bytes.Buffer{}
	if err := SpeakerIdentityDialogBody(view).Render(context.Background(), &body); err != nil {
		t.Fatal(err)
	}
	html := body.String()
	for _, want := range []string{"Rename", "Display name", "New person", "Create and assign", "speaker-identities/people", "Save", "More identity options", "Do not enroll", "speaker-identity-dialog-wiki"} {
		if !strings.Contains(html, want) {
			t.Errorf("dialog body missing %q", want)
		}
	}
	if !strings.Contains(speakerIdentityDialogSave("video-1"), "dialog=1") {
		t.Fatal("dialog save does not stay on the dialog path")
	}
}

func TestSpeakerVoiceEligibilityIsScopedToSelectedPerson(t *testing.T) {
	for _, save := range []string{audioIdentitySave("video"), speakerIdentityDialogSave("video")} {
		if !strings.Contains(save, "voice_eligibility: $voiceEligibility") {
			t.Fatalf("missing voice eligibility in %s", save)
		}
	}
	for _, change := range []string{audioIdentityPersonChange("video"), speakerIdentityDialogPersonChange("video")} {
		if !strings.Contains(change, "$voiceEligibility = ''") || !strings.Contains(change, "$voiceEligibilityDirty = false") {
			t.Fatalf("person change carries over previous eligibility in %s", change)
		}
	}
	if !strings.Contains(speakerIdentityDialogCreate("video"), "$identityPersonID === '' && $voiceEligibilityDirty ? $voiceEligibility : 'skip'") {
		t.Fatal("new person can inherit eligibility from a previous selection")
	}
}
