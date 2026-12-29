package video_api

import (
	"testing"

	"thirdcoast.systems/rewind/internal/analysistimeline"
)

func TestExactSpeakerLabelPrefersTheStoredSpelling(t *testing.T) {
	turns := []analysistimeline.Turn{{Speaker: "speaker_3"}, {Speaker: "SPEAKER_4"}}
	got, ok := exactSpeakerLabel(turns, "SPEAKER_3")
	if !ok || got != "speaker_3" {
		t.Fatalf("folded label = %q ok=%v", got, ok)
	}
	got, ok = exactSpeakerLabel(turns, "speaker_9")
	if ok || got != "" {
		t.Fatalf("missing label = %q ok=%v", got, ok)
	}
}

func TestSpeakerIdentityDialogTicketKeepsDigits(t *testing.T) {
	if got := speakerIdentityDialogTicket("12"); got != "12" {
		t.Fatalf("ticket = %q", got)
	}
	if got := speakerIdentityDialogTicket("12x"); got != "" {
		t.Fatalf("unsafe ticket = %q", got)
	}
}
