//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/internal/storage"
)

func TestStorageDeleteFixturePurge(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	_, channels := creatorFixture(t, dbc, "storage-"+uuid.NewString(), 1)
	video := insertCreatorTestVideo(t, dbc, user, channels[0], "storage fixture", 90, 10)
	root := t.TempDir()
	dir := filepath.Join(root, uuid.UUID(video.Bytes).String())
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(dir, "source.mp4")
	if err := os.WriteFile(media, []byte("fixture-media"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET video_path=$2, thumbnail_path=NULL WHERE id=$1`, video, media); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO requested_video_context(video_id) VALUES ($1)`, video); err != nil {
		t.Fatal(err)
	}
	plan, err := storage.PlanDelete(ctx, dbc, storage.Video, uuid.UUID(video.Bytes), root)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Bytes != int64(len("fixture-media")) || plan.FileCount != 1 {
		t.Fatalf("dry plan = bytes %d files %d", plan.Bytes, plan.FileCount)
	}
	var count int
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM storage_deletions`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("dry run wrote %d audit rows", count)
	}
	if err := storage.Execute(ctx, dbc, plan, "fixture-test", false, time.Nanosecond, false); err != nil {
		t.Fatal(err)
	}
	var deleted *time.Time
	if err := dbc.Pool.QueryRow(ctx, `SELECT deleted_at FROM videos WHERE id=$1`, video).Scan(&deleted); err != nil {
		t.Fatal(err)
	}
	if deleted == nil {
		t.Fatal("video was not soft deleted")
	}
	removed, err := storage.PurgeDue(ctx, dbc, time.Now().Add(time.Second), root)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("purged = %d, want 1", removed)
	}
	if _, err := os.Stat(media); !os.IsNotExist(err) {
		t.Fatalf("fixture file remains or stat failed: %v", err)
	}
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM videos WHERE id=$1`, video).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("video row remains after purge")
	}
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM requested_video_context WHERE video_id=$1`, video).Scan(&count); err != nil || count != 0 {
		t.Fatalf("context request remains after purge: count=%d err=%v", count, err)
	}
}

func TestStorageVideoFKCoverage(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	rows, err := dbc.Pool.Query(ctx, `SELECT child.relname FROM pg_constraint fk JOIN pg_class child ON child.oid=fk.conrelid WHERE fk.contype='f' AND fk.confrelid='videos'::regclass ORDER BY child.relname`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	covered := map[string]bool{
		"clip_range_claims": true, "live_speaker_state": true, "overlap_readings": true, "voice_regions": true,
		"editorial_sources": true,
		"audio_event_sets":  true, "channel_edges": true, "clips": true, "commenter_edges": true, "compose_jobs": true, "compose_projects": true, "context_window_sets": true, "context_windows": true,
		"domain_events": true, "download_jobs": true, "face_corrections": true, "face_index_selections": true, "face_index_sets": true, "ingest_jobs": true, "markers": true, "ml_jobs": true, "osint_flags": true, "player_sessions": true,
		"playback_positions": true, "show_note_blocks": true, "show_note_references": true, "speaker_turns": true, "speech_scores": true, "stitch_source_layouts": true, "transcript_mirrors": true, "user_videos": true,
		"video_comments": true, "video_revisions": true, "video_speaker_identities": true, "video_tags": true, "video_transcripts": true, "vision_asset_checks": true, "visual_index_sets": true, "voice_auto_matches": true,
		"voice_campaign_targets": true, "voice_profile_references": true,
		"discards": true, "extension_marks": true, "speaker_match_proposals": true, "speaker_match_rejections": true,
		"storage_project_video_refs": true, "storage_render_video_refs": true, "story_moments": true, "thumbnail_template_usage": true,
		"video_hidden_speakers": true, "video_processing_deadzones": true, "video_shows": true, "requested_video_context": true,
	}
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			t.Fatal(err)
		}
		if !covered[table] {
			t.Errorf("video FK table %q has no deletion policy", table)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestStorageListChannelsSorts(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	for _, sortBy := range []string{"bytes", "name", "last_clipped"} {
		if _, err := storage.ListChannels(ctx, dbc, sortBy, 10, 1); err != nil {
			t.Fatalf("sort %q: %v", sortBy, err)
		}
	}
}

func TestStoragePlanBatchesExactChildCountsAcrossChannelVideos(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	_, channels := creatorFixture(t, dbc, "storage-counts-"+uuid.NewString(), 1)
	first := insertCreatorTestVideo(t, dbc, user, channels[0], "storage count fixture", 90, 10)
	second := insertCreatorTestVideo(t, dbc, user, channels[0], "storage count fixture", 90, 11)
	for _, videoID := range []uuid.UUID{uuid.UUID(first.Bytes), uuid.UUID(first.Bytes), uuid.UUID(second.Bytes)} {
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO markers(video_id,timestamp,created_by) VALUES($1,1,$2)`, videoID, user); err != nil {
			t.Fatal(err)
		}
	}
	for _, videoID := range []uuid.UUID{uuid.UUID(first.Bytes), uuid.UUID(second.Bytes)} {
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw) VALUES($1,'en','vtt','fixture','fixture')`, videoID); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := storage.PlanDelete(ctx, dbc, storage.Channel, uuid.UUID(channels[0].Bytes), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int64{"videos": 2, "markers": 3, "video_transcripts": 2} {
		if got := plan.Rows[table]; got != want {
			t.Errorf("rows[%q] = %d, want %d", table, got, want)
		}
	}
}
