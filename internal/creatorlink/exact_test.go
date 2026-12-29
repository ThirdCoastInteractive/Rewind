package creatorlink

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/channelid"
	"thirdcoast.systems/rewind/internal/creators"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCandidatesUseExactNormalizedNamesAndKeepPunctuation(t *testing.T) {
	channels := []creators.Channel{
		{ID: "1", Name: "  Lemon   Hedz! ", Platform: "youtube"},
		{ID: "2", Name: "lemonhedz!", Platform: "rumble"},
		{ID: "3", Name: "Lemon Hedz", Platform: "twitch"},
	}
	got := Candidates(channels)
	if len(got) != 1 || len(got[0].Channels) != 2 {
		t.Fatalf("Candidates = %#v, want one two-channel exact match", got)
	}
	if got[0].Key != "exact:1,2" {
		t.Fatalf("key = %q, want sorted exact channel set", got[0].Key)
	}
	if got[0].Name != "Lemon   Hedz!" {
		t.Fatalf("name = %q", got[0].Name)
	}
	if got := Candidates([]creators.Channel{
		{ID: "1", Name: "Mr. Beast", Platform: "youtube"},
		{ID: "2", Name: "Mr Beast", Platform: "rumble"},
	}); len(got) != 0 {
		t.Fatalf("punctuation was discarded: %#v", got)
	}
}

func TestCandidatesNormalizeXAliasesAndProfileURLs(t *testing.T) {
	channels := []creators.Channel{
		{ID: "1", Name: "Main Archive", Platform: "twitter", URL: "https://twitter.com/Old_Name"},
		{ID: "2", Name: "Other Archive", Platform: "youtube", URL: "https://www.youtube.com/@old_name"},
	}
	got := Candidates(channels)
	if len(got) != 1 || got[0].Key != "exact:1,2" {
		t.Fatalf("profile match = %#v", got)
	}
	if onlyX := Candidates([]creators.Channel{
		{ID: "1", Name: "same", Platform: "twitter", Handle: "same"},
		{ID: "2", Name: "SAME", Platform: "x", Handle: "same"},
	}); len(onlyX) != 0 {
		t.Fatalf("X aliases counted as distinct platforms: %#v", onlyX)
	}
}

func TestProfileHandleExtractsRecognizedProfilesOnly(t *testing.T) {
	cases := []struct {
		url, platform, want string
	}{
		{"https://youtube.com/@Creator", "youtube", "Creator"},
		{"https://youtube.com/user/Creator", "youtube", "Creator"},
		{"https://rumble.com/c/Creator", "rumble", "Creator"},
		{"https://rumble.com/user/Creator", "rumble", "Creator"},
		{"https://x.com/Creator", "twitter", "Creator"},
		{"https://kick.com/Creator", "kick", "Creator"},
		{"https://twitch.tv/Creator", "twitch", "Creator"},
		{"https://youtube.com/watch?v=Creator", "youtube", ""},
		{"https://youtube.com/channel/UC12345678901234567890", "youtube", ""},
		{"https://x.com/Creator/status/123", "x", ""},
		{"https://rumble.com/vabcd-video-title.html", "rumble", ""},
		{"https://youtube.com/@Creator/videos", "youtube", "Creator"},
		{"https://x.com/Creator?redirect=video", "x", ""},
		{"https://youtube.com", "youtube", ""},
	}
	for _, tc := range cases {
		got := channelid.Present(tc.platform, "", "", tc.url).Handle
		want := ""
		if tc.want != "" {
			want = "@" + tc.want
		}
		if got != want {
			t.Errorf("Present(%q, %q).Handle = %q, want %q", tc.url, tc.platform, got, want)
		}
	}
}

func TestCandidatesExcludeNativeIDsAndSourceURLTokens(t *testing.T) {
	channels := []creators.Channel{
		{ID: "1", Name: "UC12345678901234567890", Platform: "youtube", Handle: "UC12345678901234567890", URL: "source"},
		{ID: "2", Name: "UC12345678901234567890", Platform: "rumble", Handle: "UC12345678901234567890", URL: "source"},
		{ID: "3", Name: "1234567890", Platform: "x", Handle: "1234567890", URL: "https://x.com/1234567890"},
		{ID: "4", Name: "1234567890", Platform: "kick", Handle: "1234567890", URL: "https://kick.com/1234567890"},
	}
	if got := Candidates(channels); len(got) != 0 {
		t.Fatalf("native IDs or source URLs became match tokens: %#v", got)
	}
	if got := normalizeToken("0123456789abcdef0123456789abcdef01234567"); got != "" {
		t.Fatalf("opaque hex identity became a suggestion token: %q", got)
	}
}

func TestCandidatesExcludeSubredditSourceNames(t *testing.T) {
	channels := []creators.Channel{
		{ID: "yt", Name: "The Fighter and The Kid", Platform: "youtube", URL: "https://youtube.com/@tfatk"},
		{ID: "reddit", Platform: "other", Handle: "r/thefighterandthekid", URL: "https://reddit.com/r/thefighterandthekid"},
	}
	if got := Candidates(channels); len(got) != 0 {
		t.Fatalf("subreddit title was treated as an owner name: %#v", got)
	}
}

func TestNamedRedditChannelMatchesOnlyItsHumanName(t *testing.T) {
	youtube := creators.Channel{ID: "yt", Name: "YouTube Owner", Platform: "youtube", URL: "https://youtube.com/@thefighterandthekid"}
	reddit := creators.Channel{ID: "reddit", Name: "Different Owner", Platform: "reddit", Handle: "thefighterandthekid", URL: "https://reddit.com/r/thefighterandthekid", Groupable: true}
	if got := Candidates([]creators.Channel{youtube, reddit}); len(got) != 0 {
		t.Fatalf("generic subreddit identity created a suggestion: %#v", got)
	}
	reddit.Name = "YouTube Owner"
	if got := Candidates([]creators.Channel{youtube, reddit}); len(got) != 1 {
		t.Fatalf("real matching owner names should remain reviewable: %#v", got)
	}
}

func TestCandidatesDoNotTransitivelyJoinOrRepeatExistingCreator(t *testing.T) {
	channels := []creators.Channel{
		{ID: "1", Name: "Alpha", Platform: "youtube"},
		{ID: "2", Name: "Alpha!", Platform: "rumble"},
		{ID: "3", Name: "Alpha", Platform: "twitch"},
		{ID: "4", Name: "Other", Platform: "kick", CreatorID: "creator-1"},
		{ID: "5", Name: "Other", Platform: "youtube", CreatorID: "creator-1"},
	}
	got := Candidates(channels)
	if len(got) != 1 || got[0].Key != "exact:1,3" {
		t.Fatalf("Candidates = %#v, want only direct Alpha match", got)
	}
}

func TestDismissSnapshotsRequireFreshMembershipAndTimestamp(t *testing.T) {
	channels := []creators.Channel{
		{ID: "1", Name: "same", Platform: "youtube", UpdatedAt: "2026-01-01T00:00:00Z"},
		{ID: "2", Name: "same", Platform: "rumble", UpdatedAt: "2026-01-01T00:00:00Z"},
	}
	expected := []creators.Selection{
		{ID: "1", UpdatedAt: "2026-01-01T00:00:00Z"},
		{ID: "2", UpdatedAt: "2026-01-01T00:00:00Z"},
	}
	if !matchesSnapshots(channels, expected) {
		t.Fatal("unchanged candidate should be dismissible")
	}
	expected[1].UpdatedAt = "2026-01-02T00:00:00Z"
	if matchesSnapshots(channels, expected) {
		t.Fatal("changed channel timestamp should invalidate dismissal")
	}
	if exactKey(channels[:1]) == exactKey(channels) {
		t.Fatal("membership change should produce a fresh dismissal key")
	}
}

func TestDismissalHidesOnlyItsExactChannelSet(t *testing.T) {
	first := Candidate{Key: "exact:1,2", Name: "Same"}
	changed := Candidate{Key: "exact:1,2,3", Name: "Same"}
	got := filterDismissed([]Candidate{first, changed}, map[string]bool{first.Key: true})
	if len(got) != 1 || got[0].Key != changed.Key {
		t.Fatalf("dismissed candidates = %#v, want the changed membership to reappear", got)
	}
}

func TestCandidatesOfferStandaloneChannelForOneExistingGroup(t *testing.T) {
	channels := []creators.Channel{
		{ID: "1", Name: "Creator", Platform: "youtube", CreatorID: "creator-1"},
		{ID: "2", Name: " creator ", Platform: "rumble", CreatorID: "creator-1"},
		{ID: "3", Name: "CREATOR", Platform: "twitch"},
	}
	got := Candidates(channels)
	if len(got) != 1 || got[0].CreatorID != "creator-1" || len(got[0].Channels) != 3 {
		t.Fatalf("candidate = %#v", got)
	}
}

func TestDismissExactPersistsAndMembershipRefreshes(t *testing.T) {
	dsn := os.Getenv("CREATORLINK_TEST_DSN")
	if dsn == "" {
		t.Skip("set CREATORLINK_TEST_DSN to the disposable PostgreSQL fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	// The migration suite uses pg_trgm indexes. Ensure it exists and add its
	// actual extension schema to the isolated connection's search path.
	if _, err := admin.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public"); err != nil {
		t.Fatalf("ensure pg_trgm is installed in public: %v", err)
	}
	var trigramSchema string
	if err := admin.QueryRow(ctx, `SELECT n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace WHERE e.extname='pg_trgm'`).Scan(&trigramSchema); err != nil {
		t.Fatalf("find pg_trgm extension schema: %v", err)
	}
	schema := "creatorlink_exact_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + "," + trigramSchema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	goose.SetTableName(schema + ".goose_db_version")
	defer goose.SetTableName("goose_db_version")
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatalf("migrate isolated test schema: %v", err)
	}

	ids := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	name := "Codex Exact " + uuid.NewString()
	for i, platform := range []string{"youtube", "rumble"} {
		_, err := pool.Exec(ctx, `
INSERT INTO channels (id, platform, identity_key, uploader, canonical_url)
VALUES ($1, $2, $3, $4, $5)`, ids[i], platform, "codex-exact-"+ids[i], name, "")
		if err != nil {
			t.Fatal(err)
		}
	}
	key := "exact:" + ids[0] + "," + ids[1]
	if ids[0] > ids[1] {
		key = "exact:" + ids[1] + "," + ids[0]
	}
	all, err := creators.New(dbc).Channels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var candidate *Candidate
	for _, item := range Candidates(all) {
		if item.Key == key {
			copy := item
			candidate = &copy
			break
		}
	}
	if candidate == nil {
		t.Fatalf("new exact candidate %q missing", key)
	}
	expected := make([]creators.Selection, 0, len(candidate.Channels))
	for _, channel := range candidate.Channels {
		expected = append(expected, creators.Selection{ID: channel.ID, CreatorID: channel.CreatorID, UpdatedAt: channel.UpdatedAt})
	}
	if err := DismissExact(ctx, dbc, key, expected); err != nil {
		t.Fatal(err)
	}
	listed, err := List(ctx, dbc)
	if err != nil {
		t.Fatal(err)
	}
	// A filtered directory still supplies every channel for its Suggestions tab.
	page, err := creators.New(dbc).List(ctx, creators.ListOptions{Query: "does-not-match-any-channel", Kind: "all", Sort: "name", Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	reused, err := ListFromChannels(ctx, dbc, page.Channels)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 0 || !reflect.DeepEqual(listed, reused) {
		t.Fatal("snapshot reuse changed dismissed suggestions on a filtered directory")
	}
	for _, item := range listed {
		if item.Key == key {
			t.Fatal("persisted dismissal remained in List")
		}
	}

	_, err = pool.Exec(ctx, `
INSERT INTO channels (id, platform, identity_key, uploader, canonical_url)
VALUES ($1, 'twitch', $2, $3, '')`, ids[2], "codex-exact-"+ids[2], name)
	if err != nil {
		t.Fatal(err)
	}
	listed, err = List(ctx, dbc)
	if err != nil {
		t.Fatal(err)
	}
	foundChangedSet := false
	for _, item := range listed {
		if item.Key == key {
			t.Fatal("old dismissed UUID set was suggested again")
		}
		if len(item.Channels) == 3 && strings.Contains(item.Name, "Codex Exact") {
			foundChangedSet = true
		}
	}
	if !foundChangedSet {
		t.Fatal("changed channel membership did not produce a fresh candidate")
	}
}
