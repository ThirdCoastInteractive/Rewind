package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/creatorlink"
	"thirdcoast.systems/rewind/internal/creators"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCreatorShellLoadDoesNotDependOnPreviousPageSignals(t *testing.T) {
	load := creatorDirectoryLoadAction(0)
	if !strings.Contains(load, "requestAnimationFrame") || !strings.Contains(load, "el.isConnected") || strings.Contains(load, "$creatorLoaded") {
		t.Fatalf("shell load action depends on stale global state: %s", load)
	}
	if creatorDirectoryLoadAction(1) != "void 0" {
		t.Fatal("eager candidate page must not request its directory again")
	}
}

func TestChannelPickerIndicatorUsesKebabCaseAttribute(t *testing.T) {
	var out bytes.Buffer
	if err := ChannelPicker("/api/channel-search").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, "data-indicator:channel-searching") || !strings.Contains(html, `data-show="$channelSearching"`) {
		t.Fatalf("channel search indicator and pending label must share the case-safe signal: %s", html)
	}
	if strings.Contains(html, "data-indicator:channelSearching") {
		t.Fatalf("camel-case indicator attribute is lowercased by HTML: %s", html)
	}
}

func TestUnnamedChannelUsesPresentationFallbackAcrossCreatorViews(t *testing.T) {
	const channelID = "10000000-0000-4000-8000-000000000001"
	channel := creators.Channel{
		ID:       channelID,
		Name:     "  ",
		Platform: "youtube",
		Handle:   "@emptyname",
		URL:      "https://youtube.com/@emptyname",
	}
	entry := creators.Entry{Kind: "channel", ID: channel.ID, Channels: []creators.Channel{channel}}

	var management bytes.Buffer
	if err := CreatorManagementList([]creators.Entry{entry}, nil).Render(context.Background(), &management); err != nil {
		t.Fatal(err)
	}
	managementHTML := management.String()
	for _, want := range []string{
		"@emptyname",
		"@emptyname",
		`aria-label="Select channel @emptyname"`,
		`href="/creators/channels/` + channelID + `">@emptyname</a>`,
		`href="https://youtube.com/@emptyname"`,
	} {
		if !strings.Contains(managementHTML, want) {
			t.Errorf("management list missing %q", want)
		}
	}

	var preview bytes.Buffer
	if err := CreatorManagementPreview(creators.Preview{TargetName: "New group", Result: []creators.Channel{channel}}).Render(context.Background(), &preview); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preview.String(), "@emptyname") {
		t.Errorf("preview missing fallback channel name: %s", preview.String())
	}

	longURL := "https://legacy.example/channel/" + strings.Repeat("unbroken-segment", 12)
	longFallback := creators.Channel{
		ID:       "20000000-0000-4000-8000-000000000001",
		Platform: "legacy",
		Handle:   longURL,
		URL:      longURL,
	}
	var longPreview bytes.Buffer
	if err := CreatorManagementPreview(creators.Preview{TargetName: "Legacy", Result: []creators.Channel{longFallback}}).Render(context.Background(), &longPreview); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(longPreview.String(), `class="py-2 break-all font-sans text-xs"`) || !strings.Contains(longPreview.String(), longURL) {
		t.Errorf("long fallback label should wrap without truncation: %s", longPreview.String())
	}

	detailChannel := &db.Channel{
		ID:       pgtype.UUID{Bytes: [16]byte{0x10, 0, 0, 0, 0, 0, 0x40, 0, 0x80, 0, 0, 0, 0, 0, 0, 1}, Valid: true},
		Platform: "kick",
	}
	label := channelIdentityLabel(detailChannel)
	var detail bytes.Buffer
	if err := ChannelIdentityView(detailChannel, creators.Channel{}, nil, nil, nil, nil, false, "").Render(context.Background(), &detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail.String(), label) || label != "Unnamed Kick channel" {
		t.Errorf("UUID detail title should use a human platform fallback instead of a row ID %q: %s", label, detail.String())
	}

	recovered := creators.Channel{ID: detailChannel.ID.String(), Name: "Recovered Channel", Platform: "youtube", Handle: "@recovered", URL: "https://youtube.com/@recovered"}
	var recoveredDetail bytes.Buffer
	if err := ChannelIdentityView(detailChannel, recovered, nil, nil, nil, nil, false, "").Render(context.Background(), &recoveredDetail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recoveredDetail.String(), "Recovered Channel") || !strings.Contains(recoveredDetail.String(), "@recovered") || !strings.Contains(recoveredDetail.String(), `href="https://youtube.com/@recovered"`) {
		t.Errorf("UUID detail should use recovered display data and source URL metadata: %s", recoveredDetail.String())
	}
}

func TestCreatorSuggestionUsesOneClickMergeAndHumanLabels(t *testing.T) {
	channels := []creators.Channel{
		{ID: "10000000-0000-4000-8000-000000000001", Name: "UC1234567890", Platform: "youtube", Handle: "https://cdn.example/video.mp4", URL: "https://cdn.example/video.mp4"},
		{ID: "10000000-0000-4000-8000-000000000002", Name: "", Platform: "youtube", Handle: "@recognizable", URL: "https://youtube.com/@recognizable"},
	}
	suggestion := creatorlink.Candidate{Key: "exact:a,b", Name: "Reviewed person", Channels: channels}
	page := creators.Page{Options: creators.ListOptions{Kind: "all", Sort: "name", Page: 1}, Pages: 1}
	var out bytes.Buffer
	if err := CreatorsManagement(page, "", []creatorlink.Candidate{suggestion}, nil, "", "", "", true, "suggestions").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`data-candidate-key="exact:a,b"`,
		`@post('/api/creators/suggestions/merge')`,
		`data-indicator:merging`,
		`data-attr:disabled="$merging"`,
		"Merge into a new creator named",
		"Reviewed person",
		"@recognizable",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("direct merge suggestion missing %q", want)
		}
	}
	if strings.Contains(html, `data-on:click="$candidateKey = el.dataset.candidateKey; $candidateSnapshots = JSON.parse(el.dataset.candidateSnapshots); $selectedSnapshots =`) {
		t.Fatal("suggestion merge must not open or populate the manual Combine editor")
	}
	if strings.Count(html, `id="creator-management-feedback"`) != 1 {
		t.Fatal("creator management should render exactly one shared feedback target")
	}
	if strings.Count(html, "@recognizable") != 1 {
		t.Fatalf("a verified handle without a human name should be the primary label, not duplicated: %s", html)
	}
	if strings.Contains(html, "https://cdn.example/video.mp4</span>") {
		t.Error("media URL was rendered as a channel name or handle")
	}
}

func TestCreatorSuggestionShowsExistingDestinationAndRetainedMembers(t *testing.T) {
	candidate := creatorlink.Candidate{
		Key:       "exact:existing,standalone",
		Name:      "Suggested Name",
		CreatorID: "creator-1",
		Channels: []creators.Channel{
			{ID: "existing", CreatorID: "creator-1", Name: "Matched member", Platform: "youtube"},
			{ID: "standalone", Name: "New match", Platform: "rumble"},
		},
	}
	groups := []creators.Entry{{Kind: "creator", ID: "creator-1", Name: "Existing Creator", Channels: []creators.Channel{
		{ID: "existing", CreatorID: "creator-1", Name: "Matched member", Platform: "youtube"},
		{ID: "retained", CreatorID: "creator-1", Name: "Retained member", Platform: "twitch"},
	}}}
	var out bytes.Buffer
	if err := CreatorManagementSuggestions([]creatorlink.Candidate{candidate}, groups).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"Merge into", "Existing Creator", "Keeps existing members", "Retained member", "Merge"} {
		if !strings.Contains(html, want) {
			t.Errorf("existing destination suggestion missing %q: %s", want, html)
		}
	}
}

func TestCreatorChannelFallbackLabelsUseVerifiedHandleAndPlatform(t *testing.T) {
	channel := creators.Channel{Platform: "youtube", Handle: "@realchannel", URL: "https://youtube.com/@realchannel"}
	if got := creatorChannelDisplayName(channel); got != "@realchannel" {
		t.Errorf("recognized handle should be the fallback name, got %q", got)
	}
	if got := creatorChannelDisplayHandle(channel); got != "" {
		t.Errorf("primary fallback handle should not be repeated as metadata, got %q", got)
	}
	if got := creatorChannelPlatformLabel("OTHER"); got != "Other" {
		t.Errorf("OTHER platform badge should be human-readable, got %q", got)
	}
	if got := creatorChannelPlatformLabel("bitchute"); got != "BitChute" {
		t.Errorf("BitChute platform badge should be present, got %q", got)
	}
}

func TestSourceOnlyChannelIsPresentationOnly(t *testing.T) {
	channel := creators.Channel{
		ID:       "30000000-0000-4000-8000-000000000001",
		Name:     "UC12345678901234567890",
		Platform: "youtube",
		Handle:   "upload://cache/ab/cd/video.mp4",
		URL:      "https://cdn.example/video.mp4",
	}
	entry := creators.Entry{Kind: "channel", ID: channel.ID, Channels: []creators.Channel{channel}}
	var out bytes.Buffer
	if err := CreatorManagementList([]creators.Entry{entry}, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, "Unnamed YouTube channel") || !strings.Contains(html, "Source metadata only") {
		t.Fatalf("source-only channel should have a human label and metadata-only status: %s", html)
	}
	if strings.Contains(html, `type="checkbox"`) || strings.Contains(html, "UC12345678901234567890</a>") || strings.Contains(html, "upload://cache/ab/cd/video.mp4</span>") {
		t.Fatalf("source-only metadata must not be offered as a grouping identity or displayed as its name/handle: %s", html)
	}
}

func TestClearedManagementTargetLeavesNewNameInputEnabled(t *testing.T) {
	page := creators.Page{Options: creators.ListOptions{Kind: "all", Sort: "name", Page: 1}, Pages: 1}
	var out bytes.Buffer
	if err := CreatorsManagement(page, "", nil, nil, "", "", "", true).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, `data-attr:disabled="$targetCreatorID !== ''"`) {
		t.Fatalf("new creator name field is not controlled by the target signal: %s", html)
	}
	signals := creatorManagementSignals(page.Options, page.Total, page.Pages, nil, "", "", "", true)
	if !strings.Contains(signals, `"targetCreatorID":""`) {
		t.Fatalf("cleared target signal was not rendered: %s", signals)
	}
}

func TestChannelPickerExposesSelectionState(t *testing.T) {
	var out bytes.Buffer
	if err := channelPickerRow(&db.SearchUnassignedChannelsRow{}).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "data-attr:aria-pressed") || !strings.Contains(out.String(), "$selected.some") {
		t.Fatalf("missing channel selection state: %s", out.String())
	}
}
