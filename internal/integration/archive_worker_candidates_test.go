//go:build integration

package integration

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestFaceCandidateIDs(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	_, channels := creatorFixture(t, dbc, "candidate channel", 2)
	inherited, _ := faceTestVideo(t, dbc)
	excluded, _ := faceTestVideo(t, dbc)
	included, _ := faceTestVideo(t, dbc)
	recent, _ := faceTestVideo(t, dbc)
	unselected, _ := faceTestVideo(t, dbc)
	exec("UPDATE videos SET media='file' WHERE id IN ($1,$2,$3,$4,$5)", inherited, excluded, included, recent, unselected)
	exec("UPDATE videos SET channel_row_id=$1 WHERE id IN ($2,$3,$4)", channels[0], inherited, excluded, recent)
	exec("UPDATE videos SET channel_row_id=$1 WHERE id=$2", channels[1], included)
	exec("INSERT INTO face_index_selections(channel_id,enabled) VALUES($1,true),($2,false)", channels[0], channels[1])
	exec("INSERT INTO face_index_selections(video_id,enabled) VALUES($1,false),($2,true)", excluded, included)
	exec("INSERT INTO vision_asset_checks(video_id,kind,checked_at) VALUES($1,'face_index',now()),($2,'face_index',now()-interval '2 hours'),($3,'visual_index',now())", recent, inherited, included)
	check := func(want ...pgtype.UUID) {
		t.Helper()
		ids, err := q.ListFaceCandidates(ctx)
		if err != nil || len(ids) != len(want) {
			t.Fatalf("got %v, %v, want %v", ids, err, want)
		}
		for i, id := range ids {
			if id != want[i] {
				t.Fatalf("order %v, want %v", ids, want)
			}
		}
	}
	check(included, inherited)
	exec("UPDATE videos SET duration_seconds=0 WHERE id=$1", included)
	check(inherited)
	exec("UPDATE videos SET duration_seconds=10, deleted_at=now() WHERE id=$1", included)
	check(inherited)
	exec("UPDATE videos SET deleted_at=NULL WHERE id=$1", included)
	check(included, inherited)
	// A claimed purge cannot be reversed. Keep it in place for the rest of the test.
	exec("UPDATE videos SET storage_purge_claimed_at=now() WHERE id=$1", included)
	check(inherited)
	exec("UPDATE videos SET media='metadata' WHERE id=$1", inherited)
	check()
}

func TestArchiveMLRecoveryReasons(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	for _, tc := range []struct{ kind, failure, wait, want string }{
		{"transcribe", "parse whisper JSON: failed to read audio data", "", "empty audio detection updated"},
		{"context_windows", "invalid provider judgment: SQLSTATE 58030", "", "invalid clip judgment"},
		{"visual_index", "database error SQLSTATE 58030", "", "storage I/O recovered"},
		{"speech_tone", "waiting_model: textcls models not installed", "", "inference service recovered"},
		{"clip_judgment", "attempt cap: yielded to transcribe", "yield", "previous GPU yield cap"},
		{"clip_judgment", "attempt cap: yielded to transcribe", "", ""},
		{"audio_events", "bad invalid cue interval 1", "", "invalid transcript cue handling updated"},
		{"transcribe", "connect: connection refused", "", ""},
	} {
		var got string
		err := dbc.Pool.QueryRow(ctx, "SELECT COALESCE(archive_ml_recovery_reason($1,$2,$3),'')", tc.kind, tc.failure, tc.wait).Scan(&got)
		if err != nil || got != tc.want {
			t.Errorf("%+v got %q: %v", tc, got, err)
		}
	}
}
