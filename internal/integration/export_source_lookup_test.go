//go:build integration

package integration

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestExportSourceLookup(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	user, video, channel, allowed, restricted := id(), id(), id(), id(), id()
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	exec("INSERT INTO creators(id,name,export_censor) VALUES($1,'Allowed',false),($2,'Restricted',true)", allowed, restricted)
	exec("INSERT INTO channels(id,platform,identity_key,uploader,canonical_url,creator_id,search) VALUES($1,'test','fixture','fixture','',$2,''::tsvector)", channel, restricted)
	exec("INSERT INTO videos(id,src,archived_by,title,media,video_path,channel_row_id,show_creator_id) VALUES($1,$2,$3,'Fixture','video','/fixture.mp4',$4,$5)", video, video.String(), user, channel, allowed)
	check := func(want bool, ids ...pgtype.UUID) {
		t.Helper()
		got, err := q.AllSourcesAllowUncensored(ctx, ids)
		if err != nil || got != want {
			t.Fatalf("got %v, want %v: %v", got, want, err)
		}
	}
	check(false)
	check(false, video)
	exec("INSERT INTO video_shows(video_id,show_creator_id) VALUES($1,$2)", video, allowed)
	check(true, video)
	check(false, video, id())
	exec("INSERT INTO video_shows(video_id,show_creator_id) VALUES($1,$2)", video, restricted)
	check(false, video)
	exec("DELETE FROM video_shows WHERE video_id=$1", video)
	exec("UPDATE videos SET channel_row_id=NULL,show_creator_id=$2 WHERE id=$1", video, allowed)
	check(true, video)
	exec("UPDATE videos SET show_creator_id=NULL WHERE id=$1", video)
	check(false, video)
}
