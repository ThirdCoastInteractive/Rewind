//go:build integration

package integration

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/creators"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCreatorGroupingLibraryStatsExcludeMetadata(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	service := creators.New(dbc)
	userID := insertCreatorTestUser(t, dbc)
	creator, err := dbc.Queries(ctx).CreateCreatorGroup(ctx, &db.CreateCreatorGroupParams{Name: "library stats " + uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}

	insertChannel := func(platform, key, name, url string, creatorID pgtype.UUID) pgtype.UUID {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		_, insertErr := dbc.Pool.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,uploader,canonical_url,creator_id,search) VALUES($1,$2,$3,$4,$5,$6,to_tsvector('simple',$4))`, id, platform, key, name, url, creatorID)
		if insertErr != nil {
			t.Fatal(insertErr)
		}
		return id
	}
	addMetadata := func(channelID pgtype.UUID, count int, info string) {
		t.Helper()
		_, insertErr := dbc.Pool.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,uploader,channel_row_id,media,duration_seconds,file_size,info)
SELECT gen_random_uuid(), 'https://fixture.invalid/metadata/' || gen_random_uuid()::text, $1,
       'catalog metadata fixture', 'Shared Archive Name', $2, 'metadata', 3600, 500000, $3::jsonb
FROM generate_series(1,$4)`, userID, channelID, info, count)
		if insertErr != nil {
			t.Fatal(insertErr)
		}
	}
	addArchive := func(channelID pgtype.UUID, media string, duration, size int64) {
		t.Helper()
		id := insertCreatorTestVideo(t, dbc, userID, channelID, "Shared Archive Name", duration, size)
		if _, updateErr := dbc.Pool.Exec(ctx, `UPDATE videos SET media=$2 WHERE id=$1`, id, media); updateErr != nil {
			t.Fatal(updateErr)
		}
	}

	youtube := insertChannel("youtube", "@sharedarchive", "Shared Archive Name", "https://youtube.com/@sharedarchive", creator.ID)
	twitch := insertChannel("twitch", "sharedarchive", "Shared Archive Name", "https://twitch.tv/sharedarchive", creator.ID)
	addMetadata(youtube, 300, `{}`)
	addMetadata(twitch, 250, `{}`)
	addArchive(youtube, "file", 100, 1200)
	addArchive(youtube, "file", 50, 800)
	addArchive(youtube, "stream", 30, 300)
	addArchive(twitch, "file", 70, 2000)

	standalone := insertChannel("youtube", "@storageleader", "Storage Leader", "https://youtube.com/@storageleader", pgtype.UUID{})
	addArchive(standalone, "file", 15, 7000)
	addArchive(standalone, "file", 5, 3000)
	metadataOnly := insertChannel("youtube", "UCabcdefghijklmnopqrstuv", "", "https://youtube.com/channel/UCabcdefghijklmnopqrstuv", pgtype.UUID{})
	addMetadata(metadataOnly, 120, `{"channel":"Metadata Identity Recovery","channel_id":"UCabcdefghijklmnopqrstuv"}`)

	channels, err := service.Channels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]creators.Channel, len(channels))
	for _, channel := range channels {
		byID[channel.ID] = channel
	}
	channelFor := func(id pgtype.UUID) creators.Channel {
		t.Helper()
		channel, ok := byID[uuid.UUID(id.Bytes).String()]
		if !ok {
			t.Fatalf("channel snapshot %s missing", id)
		}
		return channel
	}
	for _, item := range []struct {
		id       pgtype.UUID
		count    int64
		duration int64
		size     int64
	}{{youtube, 3, 180, 2300}, {twitch, 1, 70, 2000}, {standalone, 2, 20, 10000}, {metadataOnly, 0, 0, 0}} {
		got := channelFor(item.id)
		if got.VideoCount != item.count || got.TotalDurationSeconds != item.duration || got.TotalSizeBytes != item.size {
			t.Fatalf("channel %s stats=(%d,%d,%d), want (%d,%d,%d)", got.ID, got.VideoCount, got.TotalDurationSeconds, got.TotalSizeBytes, item.count, item.duration, item.size)
		}
	}
	if got := channelFor(metadataOnly); got.Name != "Metadata Identity Recovery" {
		t.Fatalf("metadata identity recovery name=%q", got.Name)
	}

	snap, err := service.ChannelByID(ctx, uuid.UUID(youtube.Bytes).String())
	if err != nil || snap.VideoCount != 3 || snap.TotalDurationSeconds != 180 || snap.TotalSizeBytes != 2300 {
		t.Fatalf("single channel snapshot=%+v err=%v", snap, err)
	}
	legacy, err := service.LookupChannelsByUploader(ctx, "shared archive name")
	if err != nil || len(legacy) != 2 {
		t.Fatalf("legacy uploader lookup results=%+v err=%v, want both platform rows", legacy, err)
	}
	legacyCounts := map[string]int64{}
	for _, channel := range legacy {
		legacyCounts[channel.Platform] = channel.VideoCount
	}
	if legacyCounts["youtube"] != 3 || legacyCounts["twitch"] != 1 {
		t.Fatalf("legacy lookup merged same-name platform stats: %v", legacyCounts)
	}

	groups, err := dbc.Queries(ctx).ListActiveCreatorGroups(ctx)
	if err != nil || len(groups) != 1 {
		t.Fatalf("active groups=%+v err=%v", groups, err)
	}
	if groups[0].VideoCount != 4 || groups[0].TotalDurationSeconds != 250 || groups[0].TotalSizeBytes != 4300 {
		t.Fatalf("group aggregate=(%d,%d,%d), want (4,250,4300)", groups[0].VideoCount, groups[0].TotalDurationSeconds, groups[0].TotalSizeBytes)
	}
	creatorRows, err := dbc.Queries(ctx).ListCreators(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var creatorSize int64 = -1
	for _, row := range creatorRows {
		if row.ID == creator.ID {
			creatorSize = row.TotalSizeBytes
		}
	}
	if creatorSize != 4300 {
		t.Fatalf("creator listing size=%d, want 4300", creatorSize)
	}

	grouped, err := service.List(ctx, creators.ListOptions{Kind: "grouped", Sort: "videos"})
	if err != nil || len(grouped.Entries) != 1 || grouped.Entries[0].VideoCount != 4 || grouped.Entries[0].TotalDurationSeconds != 250 || grouped.Entries[0].TotalSizeBytes != 4300 {
		t.Fatalf("grouped listing=%+v err=%v", grouped.Entries, err)
	}
	byVideos, err := service.List(ctx, creators.ListOptions{Sort: "videos"})
	if err != nil || len(byVideos.Entries) < 2 || byVideos.Entries[0].VideoCount != 4 {
		t.Fatalf("video sort first=%+v err=%v", byVideos.Entries, err)
	}
	byStorage, err := service.List(ctx, creators.ListOptions{Sort: "storage"})
	if err != nil || len(byStorage.Entries) < 2 || byStorage.Entries[0].ID != uuid.UUID(standalone.Bytes).String() || byStorage.Entries[0].TotalSizeBytes != 10000 {
		t.Fatalf("storage sort first=%+v err=%v", byStorage.Entries, err)
	}

	selected := creatorSelection(t, service, youtube)
	lockedTx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lockedRows, err := db.New(lockedTx).GetCreatorChannelsForUpdate(ctx, []pgtype.UUID{youtube})
	if err != nil {
		_ = lockedTx.Rollback(ctx)
		t.Fatal(err)
	}
	if len(lockedRows) != 1 || lockedRows[0].VideoCount != 3 || lockedRows[0].TotalDurationSeconds != 180 || lockedRows[0].TotalSizeBytes != 2300 {
		_ = lockedTx.Rollback(ctx)
		t.Fatalf("locked snapshot=%+v", lockedRows)
	}
	if err = lockedTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	groupEntry := grouped.Groups[0]
	preview, err := service.Preview(ctx, creators.CombineInput{Channels: []creators.Selection{selected}, CreatorID: groupEntry.ID, TargetUpdatedAt: groupEntry.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Selected) != 1 || preview.Selected[0].VideoCount != 3 || preview.Selected[0].TotalDurationSeconds != 180 || preview.Selected[0].TotalSizeBytes != 2300 {
		t.Fatalf("preview selected stats=%+v", preview.Selected)
	}
	var previewVideos, previewDuration, previewSize int64
	for _, channel := range preview.Result {
		previewVideos += channel.VideoCount
		previewDuration += channel.TotalDurationSeconds
		previewSize += channel.TotalSizeBytes
	}
	if previewVideos != groupEntry.VideoCount || previewDuration != groupEntry.TotalDurationSeconds || previewSize != groupEntry.TotalSizeBytes {
		t.Fatalf("preview totals=(%d,%d,%d), group=(%d,%d,%d)", previewVideos, previewDuration, previewSize, groupEntry.VideoCount, groupEntry.TotalDurationSeconds, groupEntry.TotalSizeBytes)
	}

	var storedMetadata int
	if err = dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM videos WHERE channel_row_id = $1 AND media='metadata'`, youtube).Scan(&storedMetadata); err != nil || storedMetadata != 300 {
		t.Fatalf("metadata rows preserved=%d err=%v", storedMetadata, err)
	}
}
