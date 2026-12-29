//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/creators"
	"thirdcoast.systems/rewind/internal/db"
)

const creatorTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

// Most integration tests need the same current schema. PostgreSQL can make
// isolated, writable copies of one freshly migrated database. This avoids
// replaying every migration for every fixture, leaving stale schemas behind,
// or sharing the global Goose table name with tests of historical migrations.
var fixtureTemplate struct {
	sync.Once
	admin *pgxpool.Pool
	name  string
	err   error
}

func TestMain(m *testing.M) {
	code := m.Run()
	if admin := fixtureTemplate.admin; admin != nil {
		if name := fixtureTemplate.name; name != "" {
			if _, err := admin.Exec(context.Background(), "DROP DATABASE "+name); err != nil {
				fmt.Fprintln(os.Stderr, "clean up integration template:", err)
				code = 1
			}
		}
		admin.Close()
	}
	os.Exit(code)
}

func createFixtureTemplate(ctx context.Context, cfg *pgxpool.Config) error {
	admin, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return err
	}
	fixtureTemplate.admin = admin
	cfg = cfg.Copy()
	cfg.ConnConfig.Database = "rewind_test_template_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	name := pgx.Identifier{cfg.ConnConfig.Database}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE template0"); err != nil {
		return err
	}
	fixtureTemplate.name = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	return (&db.DatabaseConnection{Pool: pool}).Migrate(ctx)
}

func creatorTestDB(t *testing.T) (*db.DatabaseConnection, context.Context) {
	t.Helper()
	ctx := context.Background()
	dsn := os.Getenv("REWIND_EDITORIAL_TEST_URL")
	if dsn == "" {
		dsn = creatorTestDSN
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConnConfig.Host != "127.0.0.1" || cfg.ConnConfig.Database != "rewind_test" || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("expected a loopback-only disposable rewind_test database")
	}
	fixtureTemplate.Do(func() { fixtureTemplate.err = createFixtureTemplate(ctx, cfg) })
	if fixtureTemplate.err != nil {
		t.Fatal(fixtureTemplate.err)
	}
	cfg.ConnConfig.Database = "rewind_test_fixture_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	name := pgx.Identifier{cfg.ConnConfig.Database}.Sanitize()
	if _, err = fixtureTemplate.admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE "+fixtureTemplate.name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := fixtureTemplate.admin.Exec(ctx, "DROP DATABASE "+name); err != nil {
			t.Error(err)
		}
	})
	// HTTP source guards load complete video rows. Decode tsvector in text
	// format while retaining inferred JSON parameter types in extended mode.
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: pgtype.TextCodec{}})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	dbc := &db.DatabaseConnection{Pool: pool}
	t.Cleanup(dbc.Close)
	return dbc, ctx
}

func creatorFixture(t *testing.T, dbc *db.DatabaseConnection, name string, count int) (pgtype.UUID, []pgtype.UUID) {
	t.Helper()
	ctx := context.Background()
	creator, err := dbc.Queries(ctx).CreateCreatorGroup(ctx, &db.CreateCreatorGroupParams{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]pgtype.UUID, 0, count)
	for i := 0; i < count; i++ {
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		platform := []string{"test-alpha", "test-beta", "test-gamma"}[i%3]
		identity := fmt.Sprintf("%s-%d", name, i)
		_, err = dbc.Pool.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,uploader,canonical_url,creator_id,search) VALUES($1,$2,$3,$3,'',$4,to_tsvector('simple',$3))`, id, platform, identity, creator.ID)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return creator.ID, ids
}

func insertCreatorTestUser(t *testing.T, dbc *db.DatabaseConnection) pgtype.UUID {
	t.Helper()
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	name := "creator_test_" + uuid.NewString()
	if _, err := dbc.Pool.Exec(context.Background(), `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$3,decode('00','hex'))`, id, name, name+"@example.test"); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertCreatorTestVideo(t *testing.T, dbc *db.DatabaseConnection, userID, channelID pgtype.UUID, uploader string, duration, size int64) pgtype.UUID {
	t.Helper()
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	_, err := dbc.Pool.Exec(context.Background(), `INSERT INTO videos(id,src,archived_by,title,uploader,channel_row_id,duration_seconds,file_size) VALUES($1,$2,$3,'creator grouping fixture',$4,$5,$6,$7)`, id, "https://fixture.invalid/"+uuid.UUID(id.Bytes).String(), userID, uploader, channelID, duration, size)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func creatorSelection(t *testing.T, service *creators.Service, id pgtype.UUID) creators.Selection {
	t.Helper()
	ch, err := service.ChannelByID(context.Background(), uuid.UUID(id.Bytes).String())
	if err != nil {
		t.Fatal(err)
	}
	return creators.Selection{ID: ch.ID, CreatorID: ch.CreatorID, UpdatedAt: ch.UpdatedAt}
}

func TestCreatorGroupingLegacyMemberRemoval(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	service := creators.New(dbc)
	groupID, ids := creatorFixture(t, dbc, "legacy-members-"+uuid.NewString(), 3)
	if _, err := dbc.Pool.Exec(ctx, `UPDATE channels SET uploader='', identity_key=$2, canonical_url='https://fixture.invalid/article' WHERE id=$1`, ids[2], uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	invalid := creatorSelection(t, service, ids[2])
	if _, err := service.Combine(ctx, creators.CombineInput{Name: "invalid addition", Channels: []creators.Selection{invalid, creatorSelection(t, service, ids[0])}}); !errors.Is(err, creators.ErrValidation) {
		t.Fatalf("invalid addition error = %v", err)
	}
	page, err := service.List(ctx, creators.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var expected []creators.Selection
	for _, group := range page.Groups {
		if group.ID != uuid.UUID(groupID.Bytes).String() {
			continue
		}
		for _, ch := range group.Channels {
			expected = append(expected, creators.Selection{ID: ch.ID, CreatorID: ch.CreatorID, UpdatedAt: ch.UpdatedAt})
		}
	}
	if len(expected) != 3 {
		t.Fatalf("visible historical membership = %d, want 3", len(expected))
	}
	if err := service.Separate(ctx, []creators.Selection{invalid}); err != nil {
		t.Fatalf("separate invalid historical member: %v", err)
	}
	// Restore the historical member directly to test complete-snapshot dissolution.
	if _, err := dbc.Pool.Exec(ctx, `UPDATE channels SET creator_id=$2, updated_at=NOW() WHERE id=$1`, ids[2], groupID); err != nil {
		t.Fatal(err)
	}
	expected = nil
	for _, id := range ids {
		expected = append(expected, creatorSelection(t, service, id))
	}
	if err := service.Dissolve(ctx, uuid.UUID(groupID.Bytes).String(), expected); err != nil {
		t.Fatalf("dissolve invalid historical member: %v", err)
	}
	var remaining int
	if err := dbc.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM channels WHERE creator_id=$1`, groupID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("remaining membership=%d err=%v", remaining, err)
	}
}

func TestCreatorGroupingBlankUploaderProtection(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	_, ids := creatorFixture(t, dbc, "blank-protection-"+uuid.NewString(), 2)
	if _, err := dbc.Pool.Exec(ctx, `UPDATE channels SET uploader='', protected=true WHERE id=$1`, ids[0]); err != nil {
		t.Fatal(err)
	}
	videoID := insertCreatorTestVideo(t, dbc, insertCreatorTestUser(t, dbc), ids[0], "", 10, 100)
	protection, err := dbc.Queries(ctx).GetVideoProtection(ctx, videoID)
	if err != nil || protection == nil || !protection.ChannelProtected {
		t.Fatalf("UUID-linked channel protection=%+v err=%v", protection, err)
	}
	eligible, err := dbc.Queries(ctx).ListVideoIDsForPurge(ctx, &db.ListVideoIDsForPurgeParams{Basis: "archived", ArchivedBefore: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}})
	if err != nil || len(eligible) != 0 {
		t.Fatalf("protected purge candidates=%v err=%v", eligible, err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET media='file', video_path='/fixture/video.mp4' WHERE id=$1`, videoID); err != nil {
		t.Fatal(err)
	}
	cold, err := dbc.Queries(ctx).ListColdMediaIDs(ctx, &db.ListColdMediaIDsParams{MinBytes: 1, Cutoff: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}})
	if err != nil || len(cold) != 0 {
		t.Fatalf("protected cold media candidates=%v err=%v", cold, err)
	}
}

func TestCreatorGroupingRumbleCursorMigration(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	_, ids := creatorFixture(t, dbc, "cursor-reset-"+uuid.NewString(), 3)
	user := insertCreatorTestUser(t, dbc)
	for i, fixture := range []struct{ platform, status, feed string }{
		{"rumble", "running", "videos"},
		{"rumble", "paused", "shorts"},
		{"youtube", "queued", "videos"},
		{"rumble", "complete", "exclusive"},
		{"rumble", "cancelled", "streams"},
		{"rumble", "failed", "shorts"},
	} {
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO catalog_crawls(channel_id,requested_by,feed_url,feed_kind,platform,status,next_page_index,locked_at,locked_by) VALUES($1,$2,'https://rumble.com/c/fixture',$3,$4,$5,101,NOW(),'old-worker')`, ids[i%len(ids)], user, fixture.feed, fixture.platform, fixture.status); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE catalog_crawls SET attempts=7,last_error='historical failure',finished_at=NOW() WHERE status IN ('complete','cancelled','failed')`); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../db/sql/migrations/00118_rumble_catalog_cursor.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.Split(string(migration), "-- +goose Down")[0]
	if _, err := dbc.Pool.Exec(ctx, up); err != nil {
		t.Fatal(err)
	}
	var reset, paused, untouched int
	if err := dbc.Pool.QueryRow(ctx, `SELECT COUNT(*) FILTER(WHERE platform='rumble' AND status='queued' AND next_page_index=1 AND locked_at IS NULL AND locked_by=''), COUNT(*) FILTER(WHERE status='paused' AND next_page_index=1), COUNT(*) FILTER(WHERE platform='youtube' AND next_page_index=101) FROM catalog_crawls`).Scan(&reset, &paused, &untouched); err != nil || reset != 1 || paused != 1 || untouched != 1 {
		t.Fatalf("reset=%d paused=%d untouched=%d err=%v", reset, paused, untouched, err)
	}
	var terminalHistory int
	if err := dbc.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM catalog_crawls WHERE status IN ('complete','cancelled','failed') AND next_page_index=1 AND attempts=7 AND last_error='historical failure' AND finished_at IS NOT NULL`).Scan(&terminalHistory); err != nil || terminalHistory != 3 {
		t.Fatalf("preserved terminal history=%d err=%v", terminalHistory, err)
	}
	var failedID pgtype.UUID
	if err := dbc.Pool.QueryRow(ctx, `SELECT id FROM catalog_crawls WHERE status='failed'`).Scan(&failedID); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Queries(ctx).SetCatalogCrawlStatus(ctx, &db.SetCatalogCrawlStatusParams{ID: failedID, Status: "queued"}); err != nil {
		t.Fatal(err)
	}
	failed, err := dbc.Queries(ctx).GetCatalogCrawl(ctx, failedID)
	if err != nil || failed.NextPageIndex != 1 || failed.Status != "queued" {
		t.Fatalf("retried terminal crawl=%+v err=%v", failed, err)
	}
}

func TestCreatorGroupingMutations(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	service := creators.New(dbc)
	user := insertCreatorTestUser(t, dbc)
	sourceID, sourceChannels := creatorFixture(t, dbc, "group-source-"+uuid.NewString(), 3)
	targetID, targetChannels := creatorFixture(t, dbc, "group-target-"+uuid.NewString(), 2)
	protected, err := dbc.Queries(ctx).GetChannelProtectionByID(ctx, sourceChannels[0])
	if err != nil || protected {
		t.Fatalf("initial channel protection=%v err=%v", protected, err)
	}
	changed, err := dbc.Queries(ctx).SetChannelProtectedByID(ctx, &db.SetChannelProtectedByIDParams{ChannelRowID: sourceChannels[0], Protected: true})
	if err != nil || changed != 1 {
		t.Fatalf("set channel protection rows=%d err=%v", changed, err)
	}
	if protected, err = dbc.Queries(ctx).GetChannelProtectionByID(ctx, sourceChannels[0]); err != nil || !protected {
		t.Fatalf("channel protection=%v err=%v", protected, err)
	}
	if _, err = dbc.Queries(ctx).SetChannelProtectedByID(ctx, &db.SetChannelProtectedByIDParams{ChannelRowID: sourceChannels[0], Protected: false}); err != nil {
		t.Fatal(err)
	}
	var sourceUploader string
	err = dbc.Pool.QueryRow(ctx, `SELECT uploader FROM channels WHERE id=$1`, sourceChannels[0]).Scan(&sourceUploader)
	if err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	duplicateID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Pool.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,uploader,canonical_url,search) VALUES($1,'test-other',$2,$3,'',to_tsvector('simple',$3))`, duplicateID, "same-uploader-"+uuid.NewString(), " "+sourceUploader+" "); err != nil {
		t.Fatal(err)
	}
	insertCreatorTestVideo(t, dbc, user, sourceChannels[0], sourceUploader, 75, 700)
	insertCreatorTestVideo(t, dbc, user, duplicateID, sourceUploader, 900, 9000)
	legacyMatches, err := service.LookupChannelsByUploader(ctx, " "+sourceUploader+" ")
	if err != nil || len(legacyMatches) != 2 {
		t.Fatalf("trimmed legacy uploader lookup matches=%d err=%v", len(legacyMatches), err)
	}
	if legacyMatches[0].Platform == legacyMatches[1].Platform {
		t.Fatalf("same display names from platforms were conflated: %+v", legacyMatches)
	}
	slug := "creator-group-test-" + uuid.NewString()
	if _, err = dbc.Pool.Exec(ctx, `INSERT INTO wiki_pages(tree,slug,title,creator_id) VALUES('creator',$1,'keep creator reference',$2)`, slug, targetID); err != nil {
		t.Fatal(err)
	}
	var targetExpected string
	if err = dbc.Pool.QueryRow(ctx, `SELECT to_char(updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') FROM creators WHERE id=$1`, targetID).Scan(&targetExpected); err != nil {
		t.Fatal(err)
	}
	if err = service.Rename(ctx, uuid.UUID(targetID.Bytes).String(), "renamed target", targetExpected); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err = service.Rename(ctx, uuid.UUID(targetID.Bytes).String(), "stale rename", targetExpected); !errors.Is(err, creators.ErrStaleSelection) {
		t.Fatalf("stale rename error=%v", err)
	}
	var targetUpdated string
	if err = dbc.Pool.QueryRow(ctx, `SELECT to_char(updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') FROM creators WHERE id=$1`, targetID).Scan(&targetUpdated); err != nil {
		t.Fatal(err)
	}
	sourceMove := creatorSelection(t, service, sourceChannels[1])
	preview, err := service.Preview(ctx, creators.CombineInput{Channels: []creators.Selection{sourceMove}, CreatorID: uuid.UUID(targetID.Bytes).String(), TargetUpdatedAt: targetUpdated})
	if err != nil {
		t.Fatalf("preview add-one with empty name: %v", err)
	}
	if len(preview.Result) != 3 || preview.TargetName != "renamed target" {
		t.Fatalf("preview result=%d target=%q", len(preview.Result), preview.TargetName)
	}
	if _, err = service.Combine(ctx, creators.CombineInput{Channels: []creators.Selection{sourceMove, sourceMove}, CreatorID: uuid.UUID(targetID.Bytes).String(), TargetUpdatedAt: targetUpdated}); err != nil {
		t.Fatalf("combine with duplicate identical selection: %v", err)
	}
	page, err := service.List(ctx, creators.ListOptions{Query: "group-source-", Kind: "grouped"})
	if err != nil {
		t.Fatal(err)
	}
	foundSource := false
	for _, entry := range page.Entries {
		if entry.ID == uuid.UUID(sourceID.Bytes).String() {
			foundSource = true
			if entry.VideoCount != 1 || entry.TotalDurationSeconds != 75 || entry.TotalSizeBytes != 700 {
				t.Fatalf("UUID-only cross-platform group totals=%+v", entry)
			}
		}
	}
	if !foundSource {
		t.Fatal("source group missing from grouped listing")
	}
	afterMove, err := service.Channels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assigned := map[string]string{}
	for _, ch := range afterMove {
		assigned[ch.ID] = ch.CreatorID
	}
	if assigned[uuid.UUID(sourceChannels[1].Bytes).String()] != uuid.UUID(targetID.Bytes).String() {
		t.Fatal("selected channel did not move to target")
	}
	if assigned[uuid.UUID(targetChannels[0].Bytes).String()] != uuid.UUID(targetID.Bytes).String() || assigned[uuid.UUID(targetChannels[1].Bytes).String()] != uuid.UUID(targetID.Bytes).String() {
		t.Fatal("existing target membership was lost")
	}
	stale := creatorSelection(t, service, sourceChannels[0])
	if _, err = dbc.Pool.Exec(ctx, `UPDATE channels SET updated_at=updated_at + interval '1 second' WHERE id=$1`, sourceChannels[0]); err != nil {
		t.Fatal(err)
	}
	if err = service.Separate(ctx, []creators.Selection{stale}); !errors.Is(err, creators.ErrStaleSelection) {
		t.Fatalf("stale separate error=%v", err)
	}
	freshSibling := creatorSelection(t, service, sourceChannels[2])
	if err = service.Separate(ctx, []creators.Selection{freshSibling, stale}); !errors.Is(err, creators.ErrStaleSelection) {
		t.Fatalf("mixed fresh/stale separate error=%v", err)
	}
	var siblingCreator pgtype.UUID
	if err = dbc.Pool.QueryRow(ctx, `SELECT creator_id FROM channels WHERE id=$1`, sourceChannels[2]).Scan(&siblingCreator); err != nil || siblingCreator != sourceID {
		t.Fatalf("mixed stale request changed fresh membership: creator=%s err=%v", siblingCreator.String(), err)
	}
	current := creatorSelection(t, service, sourceChannels[0])
	conflicting := current
	conflicting.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err = service.Separate(ctx, []creators.Selection{current, conflicting}); !errors.Is(err, creators.ErrValidation) {
		t.Fatalf("conflicting duplicate error=%v", err)
	}
	if err = service.Separate(ctx, []creators.Selection{current}); err != nil {
		t.Fatal(err)
	}
	var sourceArchived bool
	if err := dbc.Pool.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM creators WHERE id=$1`, sourceID).Scan(&sourceArchived); err != nil || sourceArchived {
		t.Fatalf("single-channel source show was not preserved: archived=%v err=%v", sourceArchived, err)
	}
	var ref pgtype.UUID
	if err = dbc.Pool.QueryRow(ctx, `SELECT creator_id FROM wiki_pages WHERE tree='creator' AND slug=$1`, slug).Scan(&ref); err != nil || ref != targetID {
		t.Fatalf("wiki reference changed: %s err=%v", ref.String(), err)
	}
	targetSelections := make([]creators.Selection, 0, 3)
	for _, id := range append(targetChannels, sourceChannels[1]) {
		targetSelections = append(targetSelections, creatorSelection(t, service, id))
	}
	if err = service.Dissolve(ctx, uuid.UUID(targetID.Bytes).String(), targetSelections); err != nil {
		t.Fatalf("dissolve: %v", err)
	}
	var historicalCount int
	if err = dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM creators WHERE id=$1`, targetID).Scan(&historicalCount); err != nil || historicalCount != 1 {
		t.Fatalf("dissolved historical creator row was removed: count=%d err=%v", historicalCount, err)
	}
}

func TestCreatorGroupingPresentationAndSourceEligibility(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	service := creators.New(dbc)
	user := insertCreatorTestUser(t, dbc)
	insertChannel := func(platform, key, uploader, canonicalURL string) pgtype.UUID {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,uploader,canonical_url) VALUES($1,$2,$3,$4,$5)`, id, platform, key, uploader, canonicalURL); err != nil {
			t.Fatal(err)
		}
		return id
	}
	addVideoInfo := func(channelID pgtype.UUID, info string) pgtype.UUID {
		t.Helper()
		videoID := insertCreatorTestVideo(t, dbc, user, channelID, "", 0, 0)
		if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET info=$2::jsonb WHERE id=$1`, videoID, info); err != nil {
			t.Fatal(err)
		}
		return videoID
	}

	instagramID := insertChannel("other", "1425853099", "", "https://instagram.com/p/AbCd/")
	instagramVideo := addVideoInfo(instagramID, `{"channel":"zurkie_","uploader_id":"1000123456"}`)
	odyseeID := insertChannel("other", "b3a8a5ccf5f3d42a4b21d31a9a9f3c2d", "", "https://odysee.com/@meloniemacgoboom:abcdef")
	odyseeVideo := addVideoInfo(odyseeID, `{"channel":"Melonie Mac Go Boom","uploader_id":"@meloniemacgoboom"}`)
	legacyCreator, err := dbc.Queries(ctx).CreateCreatorGroup(ctx, &db.CreateCreatorGroupParams{Name: "legacy owner " + uuid.NewString(), Notes: ""})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Pool.Exec(ctx, `UPDATE channels SET creator_id=$2 WHERE id=$1`, odyseeID, legacyCreator.ID); err != nil {
		t.Fatal(err)
	}
	legacyID, err := dbc.Queries(ctx).FindLegacyOtherChannelByIdentity(ctx, &db.FindLegacyOtherChannelByIdentityParams{IdentityKey: "b3a8a5ccf5f3d42a4b21d31a9a9f3c2d", Platform: "odysee"})
	if err != nil || legacyID != odyseeID {
		t.Fatalf("legacy platform lookup id=%v err=%v, want original channel UUID", legacyID, err)
	}
	updatedLegacy, err := dbc.Queries(ctx).UpdateLegacyOtherChannel(ctx, &db.UpdateLegacyOtherChannelParams{ID: legacyID, Uploader: "", CanonicalURL: "https://odysee.com/@meloniemacgoboom:abcdef"})
	if err != nil || updatedLegacy.ID != odyseeID || !updatedLegacy.CreatorID.Valid || updatedLegacy.CreatorID != legacyCreator.ID || updatedLegacy.Platform != "other" {
		t.Fatalf("legacy update changed identity/membership: row=%+v err=%v", updatedLegacy, err)
	}
	userinfoID := insertChannel("other", "unsafe-userinfo-key", "", "https://evil@youtube.com/@owner")
	if _, err = dbc.Queries(ctx).FindLegacyOtherChannelByIdentity(ctx, &db.FindLegacyOtherChannelByIdentityParams{IdentityKey: "unsafe-userinfo-key", Platform: "youtube"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("legacy lookup accepted URL userinfo: id=%s err=%v", userinfoID, err)
	}

	cdnID := insertChannel("other", "cdn.example/video.mp4", "", "https://cdn.example/video.mp4")
	cdnVideo := addVideoInfo(cdnID, `{}`)
	uploadID := insertChannel("other", "upload://local/clip.mp4", "", "upload://local/clip.mp4")
	uploadVideo := addVideoInfo(uploadID, `{}`)
	articleID := insertChannel("other", "bbc.co.uk/news/example", "", "https://bbc.co.uk/news/example")
	articleVideo := addVideoInfo(articleID, `{}`)
	legitimateID := insertChannel("youtube", "UCabcdefghijklmnopqrstuv", "Verified Channel", "https://youtube.com/channel/UCabcdefghijklmnopqrstuv")
	zeroVideoID := insertChannel("youtube", "UCzyxwvutsrqponmlkjihgfedc", "", "https://youtube.com/channel/UCzyxwvutsrqponmlkjihgfedc")

	gotInstagram, err := service.ChannelByID(ctx, uuid.UUID(instagramID.Bytes).String())
	if err != nil || gotInstagram.Name != "zurkie_" || !gotInstagram.Groupable || gotInstagram.Platform != "instagram" || gotInstagram.VideoCount != 1 {
		t.Fatalf("recovered Instagram channel = %+v err=%v", gotInstagram, err)
	}
	gotOdysee, err := service.ChannelByID(ctx, uuid.UUID(odyseeID.Bytes).String())
	if err != nil || gotOdysee.Name != "Melonie Mac Go Boom" || gotOdysee.Handle != "@meloniemacgoboom" || !gotOdysee.Groupable || gotOdysee.Platform != "odysee" {
		t.Fatalf("recovered Odysee channel = %+v err=%v", gotOdysee, err)
	}
	for label, id := range map[string]pgtype.UUID{"CDN": cdnID, "upload": uploadID, "article": articleID} {
		channel, getErr := service.ChannelByID(ctx, uuid.UUID(id.Bytes).String())
		if getErr != nil || channel.Groupable {
			t.Fatalf("%s source channel = %+v err=%v, want preserved but ineligible", label, channel, getErr)
		}
	}
	zeroVideo, err := service.ChannelByID(ctx, uuid.UUID(zeroVideoID.Bytes).String())
	if err != nil || !zeroVideo.Groupable || zeroVideo.VideoCount != 0 || zeroVideo.Name != "" {
		t.Fatalf("unresolved native YouTube channel = %+v err=%v", zeroVideo, err)
	}
	page, err := service.List(ctx, creators.ListOptions{Kind: "all", Sort: "name"})
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]bool{}
	listedChannels := map[string]bool{}
	for _, entry := range page.Entries {
		entries[entry.ID] = true
		for _, channel := range entry.Channels {
			listedChannels[channel.ID] = true
		}
	}
	for _, id := range []pgtype.UUID{instagramID, odyseeID, legitimateID, zeroVideoID} {
		if !listedChannels[uuid.UUID(id.Bytes).String()] {
			t.Fatalf("eligible channel %s absent from listing", id)
		}
	}
	for _, id := range []pgtype.UUID{cdnID, uploadID, articleID} {
		if entries[uuid.UUID(id.Bytes).String()] {
			t.Fatalf("source-only channel %s was offered for grouping", id)
		}
	}

	var beforeCreators int64
	if err = dbc.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM creators`).Scan(&beforeCreators); err != nil {
		t.Fatal(err)
	}
	valid := creatorSelection(t, service, legitimateID)
	invalid := creatorSelection(t, service, cdnID)
	if _, err = service.Combine(ctx, creators.CombineInput{Channels: []creators.Selection{valid, invalid}, Name: "must not be created"}); !errors.Is(err, creators.ErrValidation) {
		t.Fatalf("source-only channel combine error=%v, want validation", err)
	}
	var afterCreators int64
	if err = dbc.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM creators`).Scan(&afterCreators); err != nil || afterCreators != beforeCreators {
		t.Fatalf("failed combine changed creator rows: before=%d after=%d err=%v", beforeCreators, afterCreators, err)
	}
	for _, videoID := range []pgtype.UUID{instagramVideo, odyseeVideo, cdnVideo, uploadVideo, articleVideo} {
		var exists bool
		var channelRow pgtype.UUID
		if err = dbc.Pool.QueryRow(ctx, `SELECT true, channel_row_id FROM videos WHERE id=$1`, videoID).Scan(&exists, &channelRow); err != nil || !exists || !channelRow.Valid {
			t.Fatalf("video %s or channel reference changed: exists=%v channel=%+v err=%v", videoID, exists, channelRow, err)
		}
	}
	if err = dbc.Queries(ctx).SetVideoFormatOnly(ctx, &db.SetVideoFormatOnlyParams{ID: uploadVideo, Format: "short"}); err != nil {
		t.Fatal(err)
	}
	var format string
	var preservedChannel pgtype.UUID
	if err = dbc.Pool.QueryRow(ctx, `SELECT format, channel_row_id FROM videos WHERE id=$1`, uploadVideo).Scan(&format, &preservedChannel); err != nil || format != "short" || !preservedChannel.Valid || preservedChannel != uploadID {
		t.Fatalf("source-only format update changed channel reference: format=%q channel=%v err=%v", format, preservedChannel, err)
	}
}

func TestCreatorGroupingListClampsHugePageAndShowsLegacyMemberships(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	service := creators.New(dbc)
	name := "page-clamp-" + uuid.NewString()
	creator, ids := creatorFixture(t, dbc, name, 2)
	for _, id := range ids {
		if _, err := dbc.Pool.Exec(ctx, `UPDATE channels SET creator_id=NULL WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
	singletonID, singletonChannels := creatorFixture(t, dbc, "legacy-membership-"+uuid.NewString(), 1)
	archivedID, archivedChannels := creatorFixture(t, dbc, "legacy-membership-"+uuid.NewString(), 1)
	if _, err := dbc.Pool.Exec(ctx, `UPDATE creators SET archived_at=NOW() WHERE id=$1`, archivedID); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE channels SET uploader=$2 WHERE id=$1`, singletonChannels[0], "legacy-membership-shared"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE channels SET uploader=$2 WHERE id=$1`, archivedChannels[0], "legacy-membership-shared"); err != nil {
		t.Fatal(err)
	}
	page, err := service.List(ctx, creators.ListOptions{Query: name, Kind: "standalone", Page: math.MaxInt})
	if err != nil {
		t.Fatal(err)
	}
	if page.Page != 1 || len(page.Entries) != 2 {
		t.Fatalf("huge-page result page=%d entries=%d", page.Page, len(page.Entries))
	}
	standalone := []creators.Selection{creatorSelection(t, service, ids[0]), creatorSelection(t, service, ids[1])}
	newGroupID, err := service.Combine(ctx, creators.CombineInput{Channels: standalone, Name: "new standalone group"})
	if err != nil {
		t.Fatalf("create group from standalone channels: %v", err)
	}
	var groupedCount int
	if err = dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM channels WHERE creator_id=$1`, newGroupID).Scan(&groupedCount); err != nil || groupedCount != 2 {
		t.Fatalf("new standalone group members=%d err=%v", groupedCount, err)
	}
	legacy, err := service.List(ctx, creators.ListOptions{Query: "legacy-membership-shared", Kind: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy.Entries) != 2 {
		t.Fatalf("legacy channels disappeared: entries=%+v", legacy.Entries)
	}
	seen := map[string]bool{}
	for _, entry := range legacy.Entries {
		if len(entry.Channels) != 1 {
			t.Fatalf("legacy entry=%+v", entry)
		}
		seen[entry.Channels[0].CreatorID] = true
	}
	if !seen[uuid.UUID(singletonID.Bytes).String()] || !seen[uuid.UUID(archivedID.Bytes).String()] {
		t.Fatalf("legacy creator snapshots lost: %v", seen)
	}
	_ = creator
}

func TestCreatorGroupingResetPreservesReferencesAndIsIdempotent(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	var err error
	service := creators.New(dbc)
	creatorID, channelIDs := creatorFixture(t, dbc, "reset-preservation-"+uuid.NewString(), 2)
	actor := insertCreatorTestUser(t, dbc)
	videoID := insertCreatorTestVideo(t, dbc, actor, channelIDs[0], "reset fixture video", 42, 420)
	slug := "reset-wiki-" + uuid.NewString()
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO wiki_pages(tree,slug,title,creator_id,channel_id) VALUES('creator',$1,'reset reference',$2,$3)`, slug, creatorID, channelIDs[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO video_speaker_identities(video_id,source_fingerprint,turn_hash,speaker,display_name,creator_id,actor_id) VALUES($1,'source','turns','speaker_0','speaker',$2,$3)`, videoID, creatorID, actor); err != nil {
		t.Fatal(err)
	}
	tenantID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO voice_profiles(tenant_id,creator_id,eligibility,actor_id) VALUES($1,$2,'public_figure',$3)`, tenantID, creatorID, actor); err != nil {
		t.Fatal(err)
	}
	var bundleID pgtype.UUID
	if err = dbc.Pool.QueryRow(ctx, `INSERT INTO creator_bundles(name,notes,search) VALUES($1,'',to_tsvector('simple',$1)) RETURNING id`, "reset bundle "+uuid.NewString()).Scan(&bundleID); err != nil {
		t.Fatal(err)
	}
	if err = dbc.Queries(ctx).AddCreatorBundleMember(ctx, &db.AddCreatorBundleMemberParams{BundleID: bundleID, CreatorID: creatorID}); err != nil {
		t.Fatal(err)
	}
	suggestionKey := "reset-suggestion-" + uuid.NewString()
	suggestion, err := dbc.Queries(ctx).InsertCreatorSuggestion(ctx, &db.InsertCreatorSuggestionParams{Kind: "new_creator", ProposedName: "reset suggestion", Reason: "test", Evidence: "fixture", ChannelKey: suggestionKey})
	if err != nil {
		t.Fatal(err)
	}
	if err = dbc.Queries(ctx).AddCreatorSuggestionMember(ctx, &db.AddCreatorSuggestionMemberParams{SuggestionID: suggestion.ID, ChannelID: channelIDs[0]}); err != nil {
		t.Fatal(err)
	}
	var channelCount, creatorCount, suggestionCount, videoCount, wikiCount, speakerCount, voiceCount, bundleCount int64
	for _, item := range []struct {
		query string
		dest  *int64
	}{{"SELECT count(*) FROM channels", &channelCount}, {"SELECT count(*) FROM creators", &creatorCount}, {"SELECT count(*) FROM creator_suggestions", &suggestionCount}, {"SELECT count(*) FROM videos", &videoCount}, {"SELECT count(*) FROM wiki_pages", &wikiCount}, {"SELECT count(*) FROM video_speaker_identities", &speakerCount}, {"SELECT count(*) FROM voice_profiles", &voiceCount}, {"SELECT count(*) FROM creator_bundle_members", &bundleCount}} {
		if err = dbc.Pool.QueryRow(ctx, item.query).Scan(item.dest); err != nil {
			t.Fatal(err)
		}
	}
	first, err := service.Reset(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Reset(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.AlreadyApplied || !second.AlreadyApplied || first.BackupID == "" || first.BackupID != second.BackupID {
		t.Fatalf("reset reports first=%+v second=%+v", first, second)
	}
	if first.Channels != channelCount || first.Creators != creatorCount || first.Suggestions != suggestionCount {
		t.Fatalf("backup counts=%+v want channels=%d creators=%d suggestions=%d", first, channelCount, creatorCount, suggestionCount)
	}
	var membershipCount, activeCreatorCount int64
	if err = dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM channels WHERE creator_id IS NOT NULL`).Scan(&membershipCount); err != nil {
		t.Fatal(err)
	}
	if err = dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM creators WHERE archived_at IS NULL`).Scan(&activeCreatorCount); err != nil {
		t.Fatal(err)
	}
	if membershipCount != 0 || activeCreatorCount != 0 {
		t.Fatalf("reset left memberships=%d active creators=%d", membershipCount, activeCreatorCount)
	}
	var afterVideos, afterWiki, afterSpeaker, afterVoice, afterBundles int64
	for _, item := range []struct {
		query string
		dest  *int64
	}{{"SELECT count(*) FROM videos", &afterVideos}, {"SELECT count(*) FROM wiki_pages", &afterWiki}, {"SELECT count(*) FROM video_speaker_identities", &afterSpeaker}, {"SELECT count(*) FROM voice_profiles", &afterVoice}, {"SELECT count(*) FROM creator_bundle_members", &afterBundles}} {
		if err = dbc.Pool.QueryRow(ctx, item.query).Scan(item.dest); err != nil {
			t.Fatal(err)
		}
	}
	if afterVideos != videoCount || afterWiki != wikiCount || afterSpeaker != speakerCount || afterVoice != voiceCount || afterBundles != bundleCount {
		t.Fatalf("reset changed preserved records: videos %d/%d wiki %d/%d speaker %d/%d voice %d/%d bundle %d/%d", afterVideos, videoCount, afterWiki, wikiCount, afterSpeaker, speakerCount, afterVoice, voiceCount, afterBundles, bundleCount)
	}
	var creatorRef, channelRef pgtype.UUID
	if err = dbc.Pool.QueryRow(ctx, `SELECT creator_id,channel_id FROM wiki_pages WHERE tree='creator' AND slug=$1`, slug).Scan(&creatorRef, &channelRef); err != nil || creatorRef != creatorID || channelRef != channelIDs[0] {
		t.Fatalf("wiki references changed: creator=%s channel=%s err=%v", creatorRef.String(), channelRef.String(), err)
	}
	if err = dbc.Pool.QueryRow(ctx, `SELECT creator_id FROM video_speaker_identities WHERE video_id=$1 AND source_fingerprint='source'`, videoID).Scan(&creatorRef); err != nil || creatorRef != creatorID {
		t.Fatalf("speaker reference changed: %s err=%v", creatorRef.String(), err)
	}
	if err = dbc.Pool.QueryRow(ctx, `SELECT creator_id FROM voice_profiles WHERE tenant_id=$1`, tenantID).Scan(&creatorRef); err != nil || creatorRef != creatorID {
		t.Fatalf("voice profile reference changed: %s err=%v", creatorRef.String(), err)
	}
	var memberCreator pgtype.UUID
	if err = dbc.Pool.QueryRow(ctx, `SELECT creator_id FROM creator_bundle_members WHERE bundle_id=$1`, bundleID).Scan(&memberCreator); err != nil || memberCreator != creatorID {
		t.Fatalf("bundle member reference changed: %s err=%v", memberCreator.String(), err)
	}
	var suggestionStatus string
	if err = dbc.Pool.QueryRow(ctx, `SELECT status FROM creator_suggestions WHERE id=$1`, suggestion.ID).Scan(&suggestionStatus); err != nil || suggestionStatus != "dismissed" {
		t.Fatalf("pending suggestion status=%q err=%v", suggestionStatus, err)
	}
	var creatorRows int
	if err = dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM creators WHERE id=$1`, creatorID).Scan(&creatorRows); err != nil || creatorRows != 1 {
		t.Fatalf("creator UUID was not preserved: count=%d err=%v", creatorRows, err)
	}
	if historical, getErr := dbc.Queries(ctx).GetCreator(ctx, creatorID); getErr != nil || historical == nil || historical.ID != creatorID || !historical.ArchivedAt.Valid {
		t.Fatalf("archived creator lookup failed: creator=%+v err=%v", historical, getErr)
	}
}

func TestCreatorGroupingSelectedRowLockBlocksChannelUpdates(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	_, ids := creatorFixture(t, dbc, "row-lock-"+uuid.NewString(), 2)
	lockTx, err := dbc.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	q := db.New(lockTx)
	if _, err = q.GetCreatorChannelsForUpdate(ctx, []pgtype.UUID{ids[0]}); err != nil {
		_ = lockTx.Rollback(ctx)
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, updateErr := dbc.Pool.Exec(ctx, `UPDATE channels SET uploader=uploader||'-changed' WHERE id=$1`, ids[0])
		done <- updateErr
	}()
	select {
	case err := <-done:
		_ = lockTx.Rollback(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Fatal("channel update did not wait for selected row lock")
	case <-time.After(150 * time.Millisecond):
	}
	if err = lockTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("blocked channel update did not resume after transaction commit")
	}
}

func TestCreatorGroupingStaleAfterConcurrentChannelUpdate(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	service := creators.New(dbc)
	creatorID, ids := creatorFixture(t, dbc, "stale-lock-"+uuid.NewString(), 2)
	stale := creatorSelection(t, service, ids[0])
	updateTx, err := dbc.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = updateTx.Exec(ctx, `UPDATE channels SET updated_at=updated_at+interval '1 second' WHERE id=$1`, ids[0]); err != nil {
		_ = updateTx.Rollback(ctx)
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- service.Separate(ctx, []creators.Selection{stale}) }()
	time.Sleep(150 * time.Millisecond)
	if err = updateTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-result:
		if !errors.Is(err, creators.ErrStaleSelection) {
			t.Fatalf("concurrent update result=%v, want stale selection", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("separate did not resume after concurrent channel update committed")
	}
	var actual pgtype.UUID
	if err = dbc.Pool.QueryRow(ctx, `SELECT creator_id FROM channels WHERE id=$1`, ids[0]).Scan(&actual); err != nil || actual != creatorID {
		t.Fatalf("stale mutation changed membership: creator=%s err=%v", actual.String(), err)
	}
}

func TestCreatorAllowsEmptyAndSingleChannelAndMembershipTools(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	service := creators.New(dbc)
	emptyID, err := service.Combine(ctx, creators.CombineInput{Name: "No channel show"})
	if err != nil {
		t.Fatalf("create empty creator: %v", err)
	}
	page, err := service.List(ctx, creators.ListOptions{Query: "No channel show", Kind: "grouped"})
	if err != nil || len(page.Entries) != 1 || page.Entries[0].ID != emptyID || len(page.Entries[0].Channels) != 0 {
		t.Fatalf("empty creator missing from listing: page=%+v err=%v", page, err)
	}

	_, ids := creatorFixture(t, dbc, "channel-fixture-"+uuid.NewString(), 3)
	for _, id := range ids {
		if _, err := dbc.Pool.Exec(ctx, `UPDATE channels SET creator_id=NULL, platform='youtube', identity_key=$2, uploader=$3, canonical_url=$4 WHERE id=$1`, id, "fixture-"+uuid.NewString(), "Fixture channel", "https://www.youtube.com/@fixture"); err != nil {
			t.Fatal(err)
		}
	}
	selected := []creators.Selection{creatorSelection(t, service, ids[0])}
	singleID, err := service.Combine(ctx, creators.CombineInput{Name: "Hate Watch test", Channels: selected})
	if err != nil {
		t.Fatalf("create single-channel creator: %v", err)
	}
	page, err = service.List(ctx, creators.ListOptions{Query: "Hate Watch test", Kind: "grouped"})
	if err != nil || len(page.Entries) != 1 || len(page.Entries[0].Channels) != 1 {
		t.Fatalf("single-channel creator missing: page=%+v err=%v", page, err)
	}

	crID := mustParseCreatorUUID(t, emptyID)
	stamp, err := dbc.Queries(ctx).GetCreator(ctx, crID)
	if err != nil {
		t.Fatal(err)
	}
	before := stamp.UpdatedAt.Time.UTC().Format(time.RFC3339Nano)
	preview, err := service.ChangeChannels(ctx, emptyID, []string{uuid.UUID(ids[1].Bytes).String(), uuid.UUID(ids[2].Bytes).String()}, true, false, true, before)
	if err != nil || len(preview["moved"].([]string)) != 2 {
		t.Fatalf("add dry-run=%v err=%v", preview, err)
	}
	var count int
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM channels WHERE creator_id=$1`, crID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("dry-run wrote membership count=%d err=%v", count, err)
	}
	added, err := service.ChangeChannels(ctx, emptyID, []string{uuid.UUID(ids[1].Bytes).String(), uuid.UUID(ids[2].Bytes).String()}, true, false, false, before)
	if err != nil {
		t.Fatalf("add channels: %v", err)
	}
	current := added["updated_at"].(string)
	if _, err := service.ChangeChannels(ctx, emptyID, []string{uuid.UUID(ids[1].Bytes).String()}, false, false, false, "2000-01-01T00:00:00Z"); !errors.Is(err, creators.ErrStaleSelection) || !strings.Contains(err.Error(), current) {
		t.Fatalf("stale remove err=%v current=%s", err, current)
	}
	removed, err := service.ChangeChannels(ctx, emptyID, []string{uuid.UUID(ids[1].Bytes).String()}, false, false, false, current)
	if err != nil || len(removed["moved"].([]string)) != 1 {
		t.Fatalf("remove channel result=%v err=%v", removed, err)
	}
	singleCreator, err := dbc.Queries(ctx).GetCreator(ctx, mustParseCreatorUUID(t, singleID))
	if err != nil {
		t.Fatal(err)
	}
	updatedSelection := creatorSelection(t, service, ids[1])
	if _, err := service.Combine(ctx, creators.CombineInput{CreatorID: singleID, TargetUpdatedAt: singleCreator.UpdatedAt.Time.UTC().Format(time.RFC3339Nano), Channels: []creators.Selection{updatedSelection}}); err != nil {
		t.Fatalf("link path using get_creator timestamp: %v", err)
	}
	latestEmpty, err := dbc.Queries(ctx).GetCreator(ctx, crID)
	if err != nil {
		t.Fatal(err)
	}
	latestStamp := latestEmpty.UpdatedAt.Time.UTC().Format(time.RFC3339Nano)
	if _, err := service.ChangeChannels(ctx, emptyID, []string{uuid.UUID(ids[0].Bytes).String()}, true, false, false, latestStamp); err == nil || !strings.Contains(err.Error(), "move:true") {
		t.Fatalf("channel owned by another creator should require move:true: %v", err)
	}
	if _, err := service.ChangeChannels(ctx, emptyID, []string{uuid.UUID(ids[0].Bytes).String()}, true, true, false, latestStamp); err != nil {
		t.Fatalf("move channel between creators: %v", err)
	}
}

func mustParseCreatorUUID(t *testing.T, id string) pgtype.UUID {
	t.Helper()
	u, err := uuid.Parse(id)
	if err != nil {
		t.Fatal(err)
	}
	return pgtype.UUID{Bytes: [16]byte(u), Valid: true}
}
