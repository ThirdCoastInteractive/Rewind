package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestYouTubeDeskUsesGalleryCardsAndCloseableUpload(t *testing.T) {
	var out bytes.Buffer
	err := YouTubePanel("uploads", nil, []AdminYouTubeExportOption{{
		ID: "export-1", Kind: "stitch", Title: "Kino Casino", Thumb: "/stitch/thumbnails/thumb-1/preview.jpg",
	}, {
		ID: "export-2", Kind: "stitch", Title: "A short", Portrait: true,
	}}, 1, true, "export-1", "").Render(context.Background(), &out)
	if err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`class="approved-gallery"`,
		`approved-chip is-current`,
		`aria-current="page"`,
		`class="approved-shelf is-videos"`,
		`class="approved-shelf is-shorts"`,
		`class="approved-grid"`,
		`id="youtube-card-export-1"`,
		`id="youtube-card-export-2"`,
		`class="approved-card"`,
		`/stitch/thumbnails/thumb-1/preview.jpg`,
		`Kino Casino`,
		`>Close</button>`,
		`/admin/youtube/panel?panel=uploads&amp;page=1`,
		`name="export_id"`,
		`name="patch_panel" value="1"`,
		`>Next</a>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("gallery missing %q", want)
		}
	}
	if strings.Contains(html, "Upload fields") || strings.Contains(html, "export=export-1") && strings.Contains(html, ">Close</button>") && strings.Count(html, "export=export-1") != 1 {
		t.Fatal("upload fields stayed a row, or Close still asks for the same export")
	}
	shorts := html[strings.Index(html, `class="approved-shelf is-shorts"`):]
	if strings.Contains(shorts, "Kino Casino") || !strings.Contains(shorts, "A short") {
		t.Fatal("portrait export was not kept on the shorts shelf")
	}
	if strings.Contains(html, "approved-player is-portrait") {
		t.Fatal("landscape upload form used the portrait player")
	}
}

func TestAdminYouTubePageShowsLiveChannelAndDatastarActions(t *testing.T) {
	var out bytes.Buffer
	row := AdminYouTubeRow{
		ID: "account-1", Label: "Archive channel", YouTubeChannelID: "UC123", YouTubeChannelName: "Rewind",
		Active: true, Connected: true, TokenValid: true,
	}
	if err := AdminYouTubePage(
		"admin", "", "", "https://rewind.example/admin/youtube/callback",
		[]AdminYouTubeRow{row},
		[]AdminYouTubeExportOption{{ID: "export-1", Kind: "stitch", Title: "A ready export"}},
		"account-1", []AdminYouTubePlaylistOption{{ID: "playlist-1", Title: "Highlights"}},
		"account-1", "2026-01-01", "2026-01-02", []string{"Date", "Views", "Watch minutes"},
		[]AdminYouTubeAnalyticsRow{{Values: []string{"2026-01-01", "25", "52"}}},
	).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		"YouTube channel: Rewind", "YouTube channel id UC123", "Connected", "/admin/youtube/account-1/connect", "Reconnect",
		"youtube-account-save", "youtube-account-deactivate-account-1", "data-on:submit__prevent",
		"Upload a ready export", "A ready export", "name=\"privacy\" required", "Choose visibility", "value=\"public\"",
		`type="checkbox" name="notify_subscribers" value="true"`, "Notify subscribers", "Off for bulk Shorts uploads",
		"/admin/youtube/visibility", "/admin/youtube/playlist", "Load playlists", "Add video to playlist",
		"Channel analytics", "name=\"from\"", "name=\"to\"", "Watch minutes", "YouTube Studio",
		"support.google.com/youtube/answer/14075157", "/admin/youtube/studio", "Open YouTube Studio", "[A-Za-z0-9_-]{11}",
		"retry:'never'", "Rewind keeps the generated export available after upload",
		"manage its file availability separately in the export queue",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered page missing %q", want)
		}
	}
	if strings.Contains(html, `name="notify_subscribers" value="true" checked`) {
		t.Fatal("subscriber notifications should be unchecked by default")
	}
	if strings.Contains(html, `name="allow_uncensored"`) {
		t.Fatal("upload form exposes the removed censor override")
	}
}

func TestAdminYouTubePageUsesChannelNameForBlankLabelAndCollapsesSetup(t *testing.T) {
	var out bytes.Buffer
	row := AdminYouTubeRow{
		ID: "account-12345678", YouTubeChannelID: "UC123", YouTubeChannelName: "Rewind channel",
		Active: true, Connected: true, TokenValid: true,
	}
	if err := AdminYouTubePage("admin", "", "", "", []AdminYouTubeRow{row}, nil, "", nil, "", "", "", nil, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, `<div class="font-medium">Rewind channel</div>`) {
		t.Fatal("blank account label did not fall back to the YouTube channel name")
	}
	if got := strings.Count(html, `>Rewind channel</option>`); got < 4 {
		t.Fatalf("expected channel name in each connected-account selector, found %d", got)
	}
	if !strings.Contains(html, "Add another YouTube account") || !strings.Contains(html, `>Connected</span>`) || strings.Contains(html, "Not connected") {
		t.Fatal("connected account setup or status is rendered incorrectly")
	}
	if strings.Index(html, `id="youtube-accounts"`) > strings.Index(html, `id="youtube-account-save"`) {
		t.Fatal("accounts should appear before the collapsed account setup form")
	}
}

func TestAdminYouTubePageKeepsFirstAccountSetupExpanded(t *testing.T) {
	var out bytes.Buffer
	if err := AdminYouTubePage("admin", "", "", "", nil, nil, "", nil, "", "", "", nil, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, `id="youtube-account-save"`) || strings.Contains(html, "Add another YouTube account") {
		t.Fatal("first account setup should remain expanded")
	}
	if strings.Index(html, `id="youtube-accounts"`) > strings.Index(html, `id="youtube-account-save"`) {
		t.Fatal("accounts should appear before account setup")
	}
}

func TestYouTubeAccountDisplayNameFallsBackToAccountID(t *testing.T) {
	got := youtubeAccountDisplayName(AdminYouTubeRow{ID: "12345678-90ab-cdef"})
	if got != "YouTube account 12345678" {
		t.Fatalf("fallback account label = %q", got)
	}
}

func TestAdminYouTubePublishResultLinksWatchAndStudio(t *testing.T) {
	var out bytes.Buffer
	if err := AdminYouTubePublishResult("video_12345").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"youtube.com/watch?v=video_12345", "studio.youtube.com/video/video_12345/edit", "Edit in YouTube Studio"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("publish result missing %q", want)
		}
	}
}

func TestAdminYouTubeSetupShowsInstructionsAndExactRedirect(t *testing.T) {
	const redirect = "https://rewind.example/admin/youtube/callback"
	var out bytes.Buffer
	if err := AdminYouTubeForm(redirect).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		"https://console.cloud.google.com/projectcreate",
		"https://console.cloud.google.com/apis/library/youtube.googleapis.com",
		"https://console.cloud.google.com/auth/audience",
		"https://console.cloud.google.com/auth/clients",
		"https://developers.google.com/youtube/data/guides/auth/server-side-web-apps",
		`value="` + redirect + `"`,
		`href="https://rewind.example/admin/youtube">https://rewind.example/admin/youtube</a>`,
		"Starting on localhost sets OAuth state in a different browser site",
		"Copy its client ID and secret before closing the client details",
		`name="channel_id" autocomplete="off"`,
		`name="client_secret" type="password" autocomplete="new-password"`,
		"Internal Rewind channel UUID (optional)",
		"Advanced: enter an existing refresh token manually",
		"Connect after saving",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("YouTube setup form is missing %q", want)
		}
	}
}

func TestAdminWebhooksHasNoYouTubeAccountSection(t *testing.T) {
	var out bytes.Buffer
	if err := AdminWebhooks("admin", "", "", "", nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "ADD CHANNEL ACCOUNT") || strings.Contains(out.String(), "/admin/youtube") {
		t.Fatal("webhooks page still contains YouTube account controls")
	}
}
