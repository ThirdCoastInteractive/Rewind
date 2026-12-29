package content

import (
	"bytes"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/templates"
)

func TestCalendarClearPreviewExplainsScope(t *testing.T) {
	var out bytes.Buffer
	err := templates.CalendarClearPage("user", templates.CalendarClearScreen{
		ChannelID: "test-channel", ChannelName: "Test channel", Assignments: 4, Protected: 2,
		Series: 3, PostingRules: 1, Occurrences: 92, Reservations: 1,
	}).Render(t.Context(), &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Clear future calendar", "Test channel", "Also stop the recurring schedule", "92", "already on YouTube or uploading", "Past calendar entries", `action="/calendar/clear"`, `value="clear-future"`, `name="stop_recurring"`} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("preview missing %q", want)
		}
	}
}

func TestCalendarClearControlIsVisibleOnBoard(t *testing.T) {
	var out bytes.Buffer
	if err := templates.CalendarBoard(templates.CalendarScreen{ChannelID: "test-channel", View: "week"}).Render(t.Context(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Recurring series", "Posting times", "/calendar/clear?channel=test-channel", "Clear future calendar"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("board missing %q", want)
		}
	}
}
