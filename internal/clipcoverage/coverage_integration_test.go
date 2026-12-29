//go:build integration

package clipcoverage

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCoverageDatabase(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	user, v, p := id(), id(), id()
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	exec("INSERT INTO videos(id,src,archived_by,title,uploader,media,video_path,duration_seconds) VALUES($1,$2,$3,'coverage',$2,'file','/fixture.mp4',200)", v, v.String(), user)
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','vtt','fixture','','[{"start":10,"end":20,"text":"Use code SAVE"},{"start":40,"end":70,"text":"hot tubs"},{"start":80,"end":101,"text":"Closing words"}]')`, v)
	exec("INSERT INTO clip_range_claims(video_id,start_seconds,end_seconds,owner,user_id,token_id,expires_at) VALUES($1,100,110,'test',$2,$3,now()+interval '1 hour')", v, user, id())
	exec("INSERT INTO clips(video_id,start_ts,end_ts,duration,created_by) VALUES($1,0,5,5,$2)", v, user)
	exec("INSERT INTO discards(source_video_id,item_type,start_us,end_us,reason,owner_id,author_id,author_name,author_kind) VALUES($1,'segment',20000000,30000000,'No payoff',$2,$2,'User','human')", v, user.String())
	exec("INSERT INTO stitch_projects(id,created_by,review_status) VALUES($1,$2,'review')", p, user)
	exec("INSERT INTO stitch_source_coverage(project_id,video_id,coverage) VALUES($1,$2,'{[110000000,120000001)}')", p, v)
	exec("UPDATE video_transcripts SET search=to_tsvector('simple','hot tubs') WHERE video_id=$1", v)
	episodes, err := Load(ctx, q, user, db.CoverageEpisodesParams{ChannelName: v.String(), PageSize: 5, Topic: "Hot Tubs"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(episodes) != 1 {
		t.Fatalf("episodes %v", episodes)
	}
	e := episodes[0]
	if !slices.Equal(e.Uncovered, [][2]float64{{5, 10}, {30, 100}, {120.000001, 200}}) {
		t.Fatalf("unexpected coverage %+v", e)
	}
	if e.Blocks[2].Reason != "No payoff" || e.Blocks[4].Kind != "in_review" {
		t.Fatalf("blocks %+v", e.Blocks)
	}
	got := e.Moments(Search{Topic: "Hot Tubs"}, nil, 0)
	if len(got) != 1 || got[0].Start != 40 || got[0].End != 70 {
		t.Fatalf("candidates %+v", got)
	}
}
