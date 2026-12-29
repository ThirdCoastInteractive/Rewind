package templates

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestWatchScheduleLabels(t *testing.T) {
	for schedule, want := range map[string]string{
		"@daily":      "Every day",
		"@hourly":     "Every hour",
		"@weekly":     "Every week",
		"@monthly":    "Every month",
		"@every 15m":  "Every 15 minutes",
		"0 */6 * * *": "Every 6 hours",
		"0 0 * * *":   "Every day",
		"17 8 * * 2":  "Custom schedule",
	} {
		if got := watchScheduleLabel(schedule); got != want {
			t.Errorf("%s: got %q want %q", schedule, got, want)
		}
	}
	preset, custom := watchScheduleChoice("17 8 * * 2")
	if preset != "custom" || custom != "17 8 * * 2" {
		t.Fatalf("custom choice = %q %q", preset, custom)
	}
	preset, custom = watchScheduleChoice("0 0 * * *")
	if preset != "@daily" || custom != "" {
		t.Fatalf("midnight choice = %q %q", preset, custom)
	}
}

func TestOrderedFollowsPutsProblemsFirst(t *testing.T) {
	failed := "error"
	rows := []*db.ListWatchedChannelsRow{
		{Label: "Paused B", Enabled: false},
		{Label: "Healthy", Enabled: true, LastScanAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}},
		{Label: "Broken", Enabled: true, LastScanStatus: &failed},
		nil,
		{Label: "Paused A", Enabled: false},
	}
	got := orderedFollows(rows)
	want := []string{"Broken", "Healthy", "Paused A", "Paused B"}
	if len(got) != len(want) {
		t.Fatalf("len %d", len(got))
	}
	for i, name := range want {
		if watchName(got[i]) != name {
			t.Fatalf("order[%d] = %q want %q", i, watchName(got[i]), name)
		}
	}
	summary := summarizeFollows(rows)
	if summary.Total != 4 || summary.Following != 2 || summary.Paused != 2 || summary.Attention != 1 {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestFollowRowShowEscapesSearchText(t *testing.T) {
	w := &db.ListWatchedChannelsRow{Label: `Say "hello" <script>`, URL: "https://example.com/a", Enabled: true}
	expr := followRowShow(w)
	if strings.Contains(expr, "<script>") || !strings.Contains(expr, `say \"hello\"`) || !strings.Contains(expr, `\u003cscript`) {
		t.Fatalf("search text was not escaped: %s", expr)
	}
	if !strings.Contains(expr, "$followStatus == 'following'") {
		t.Fatalf("missing following clause: %s", expr)
	}
}

func TestWatchNextAndErrorLabels(t *testing.T) {
	past := pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true}
	if got := watchNextLabel(&db.ListWatchedChannelsRow{Enabled: true, NextScanAt: past}); got != "Due now" {
		t.Fatalf("due = %q", got)
	}
	if got := watchNextLabel(&db.ListWatchedChannelsRow{Enabled: false, NextScanAt: past}); got != "Paused" {
		t.Fatalf("paused next = %q", got)
	}
	if got := watchLastLabel(&db.ListWatchedChannelsRow{}); got != "Not yet" {
		t.Fatalf("last = %q", got)
	}
	msg := "yt-dlp timed out"
	failed := "error"
	if got := watchErrorMessage(&db.ListWatchedChannelsRow{LastScanStatus: &failed, LastScanError: &msg}); got != msg {
		t.Fatalf("error = %q", got)
	}
	if got := watchErrorMessage(&db.ListWatchedChannelsRow{LastScanStatus: &failed}); got != "The last scan failed." {
		t.Fatalf("empty error = %q", got)
	}
}

func TestWatchesSectionRendersFiltersAndEdit(t *testing.T) {
	id := pgtype.UUID{Bytes: [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}, Valid: true}
	channel := pgtype.UUID{Bytes: [16]byte{16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}, Valid: true}
	failed := "error"
	errText := "playlist listing failed"
	rows := []*db.ListWatchedChannelsRow{
		{
			ID:             id,
			URL:            "https://www.youtube.com/@PunishedLP",
			Label:          "Punished LP",
			CronSchedule:   "17 8 * * 2",
			Enabled:        true,
			Capture:        "catalog",
			LiveURL:        "https://www.youtube.com/watch?v=live",
			ChannelID:      channel,
			TrackedCount:   6,
			LastScanStatus: &failed,
			LastScanError:  &errText,
			LastScanAt:     pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true},
			CreatedByName:  "YungClippuh",
		},
	}
	var out strings.Builder
	if err := WatchesSection(rows, "").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`id="follows-search"`,
		`id="watches-section"`,
		"playlist listing failed",
		"Catalog only",
		">Live</a>",
		"/creators/channels/" + channel.String(),
		"/api/watches/" + id.String(),
		"Manage follow",
		"Custom schedule",
		"17 8 * * 2",
		"youtube.com/@PunishedLP",
		"Needs attention",
		"6 videos",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, "Added by") {
		t.Fatal("single owner should stay off the row")
	}
}
