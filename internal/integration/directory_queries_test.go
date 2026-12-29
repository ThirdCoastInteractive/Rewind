//go:build integration

package integration

import (
	"testing"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/topics"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestActivityFeedScopeAndCursors(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	owner, other := insertCreatorTestUser(t, dbc), insertCreatorTestUser(t, dbc)
	tenant := uuid.NewString()
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO agent_activity_sessions(id,user_id,tenant_id,client) VALUES
 ('mine',$1,NULL,'test'),('other',$2,NULL,'test'),('scoped',$1,$3,'test')`, owner, other, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO agent_activity_events(id,session_id,call_id,tool,status)
 SELECT n,CASE WHEN n=103 THEN 'scoped' WHEN n=102 THEN 'other' ELSE 'mine' END,
 gen_random_uuid(),'test',CASE WHEN n=101 THEN 'failed' ELSE 'completed' END FROM generate_series(1,103) n`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		admin                  bool
		session, status, scope string
		before, after          int64
		size                   int
		first, last            int64
	}{
		{false, "", "", "", 0, 0, 50, 101, 52},
		{true, "", "", "", 0, 0, 50, 102, 53},
		{true, "", "", tenant, 0, 0, 1, 103, 103},
		{false, "other", "", "", 0, 0, 0, 0, 0},
		{false, "mine", "failed", "", 0, 0, 1, 101, 101},
		{false, "", "", "", 52, 0, 50, 51, 2},
		{false, "", "", "", 0, 1, 50, 2, 51},
		{true, "", "", "", 101, 98, 2, 99, 100},
	} {
		rows, err := dbc.Queries(ctx).AgentsLoadAgentActivity2Args(ctx, owner, tc.admin, tc.session, tc.status, tc.before, tc.scope, tc.after)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != tc.size || len(rows) > 0 && (rows[0].ID != tc.first || rows[len(rows)-1].ID != tc.last) {
			t.Fatalf("unexpected page for %+v, got %d rows", tc, len(rows))
		}
	}
}

func TestTopicSweepChangesAndLongTitles(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tenant := uuid.NewString()
	ctx = plugin.WithTenantScope(ctx, tenant, true)
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO topics(tenant_id,slug,title,origin) VALUES
 ($1,'existing','new','system'),($1,'missing',repeat('long title',500),'system'),($1,'unchanged','ok','system')`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO topic_tags(tenant_id,slug,title,moment_count,channel_count,last_moment_at,updated_at)
 VALUES ($1,'existing','old',3,2,now(),'2000-01-01'),($1,'unchanged','ok',0,0,NULL,'2000-01-01')`, tenant); err != nil {
		t.Fatal(err)
	}
	if err := topics.New(dbc).EnsureStubs(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM topic_tag_summary s JOIN topics t USING(tenant_id,slug)
 JOIN topic_tags g USING(tenant_id,slug)
 WHERE s.tenant_id=$1 AND s.title=t.title AND s.moment_count=0 AND s.channel_count=0
 AND s.last_moment_at IS NULL AND (s.slug<>'unchanged' OR g.updated_at='2000-01-01')`, tenant).Scan(&n); err != nil || n != 3 {
		t.Fatalf("got %d correct tags, expected 3: %v", n, err)
	}
}

func TestChatMembershipAndThumbnailNoOp(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	_, channels := creatorFixture(t, dbc, "chat", 2)
	owner := insertCreatorTestUser(t, dbc)
	a := insertCreatorTestVideo(t, dbc, owner, channels[0], "one", 100, 100)
	b := insertCreatorTestVideo(t, dbc, owner, channels[0], "one", 100, 100)
	c := insertCreatorTestVideo(t, dbc, owner, channels[1], "two", 100, 100)
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO video_comments(video_id,source,comment_id,text,raw,search)
 SELECT video,src,k,'message','{}',''::tsvector FROM (VALUES
 ($1::uuid,'youtube.com/live_chat','1'), ($1::uuid,'kick.com/live_chat','2'),
 ($2::uuid,'youtube.com','3'), ($3::uuid,'twitch.tv/live_chat','4')) x(video,src,k)`, a, b, c); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx)
	for _, channel := range channels {
		if got, err := q.ChatVideoCount(ctx, channel); err != nil || got != 1 {
			t.Fatalf("expected one video with chat, got %d: %v", got, err)
		}
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET thumbnail_path='same',updated_at='2001-01-01' WHERE id=$1`, a); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"same", "different"} {
		if err := q.UpdateVideoThumbnailPath(ctx, &db.UpdateVideoThumbnailPathParams{ID: a, ThumbnailPath: &path}); err != nil {
			t.Fatal(err)
		}
		var changed bool
		if err := dbc.Pool.QueryRow(ctx, `SELECT updated_at<>'2001-01-01' FROM videos WHERE id=$1 AND thumbnail_path=$2`, a, path).Scan(&changed); err != nil || changed != (path == "different") {
			t.Fatalf("path %q changed=%v: %v", path, changed, err)
		}
	}
}
