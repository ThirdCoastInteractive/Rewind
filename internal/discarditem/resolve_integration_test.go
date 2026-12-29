//go:build integration

package discarditem

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestProjectResolverReturnsAllSourceRangesAndEffectiveOwner(t *testing.T) {
	ctx:=context.Background()
	pool,err:=application.OpenDBPoolWithRetry(ctx,config.Config{DatabaseDSN:"postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable",DatabaseRetries:1});if err!=nil{t.Fatal(err)};defer pool.Close()
	dbc:=&db.DatabaseConnection{Pool:pool};if err=dbc.Migrate(ctx);err!=nil{t.Fatal(err)}
	id:=func()pgtype.UUID{return pgtype.UUID{Bytes:uuid.New(),Valid:true}}
	owner,editor,v1,v2:=id(),id(),id(),id()
	for _,u:=range []pgtype.UUID{owner,editor}{if _,err=pool.Exec(ctx,"INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)",u,u.String(),u.String()+"@test");err!=nil{t.Fatal(err)}}
	for _,v:=range []pgtype.UUID{v1,v2}{if _,err=pool.Exec(ctx,"INSERT INTO videos(id,src,archived_by,title,uploader,media,video_path,duration_seconds) VALUES($1,$2,$3,'resolver fixture','fixture','video','/fixture.mp4',60)",v,v.String(),owner);err!=nil{t.Fatal(err)}}
	defer pool.Exec(context.Background(),"DELETE FROM users WHERE id=ANY($1::uuid[])",[]pgtype.UUID{owner,editor})
	created,err:=stitch.NewStore(dbc).CreateTeaser(ctx,stitch.TeaserCreateInput{Owner:owner,OperationKey:uuid.NewString(),Title:"resolver",Segments:[]stitch.Segment{{ID:"a",Type:"video",VideoID:v1.String(),StartUS:0,SourceInUS:1_000_000,DurationUS:5_000_000},{ID:"b",Type:"video",VideoID:v2.String(),StartUS:5_000_000,SourceInUS:10_000_000,DurationUS:5_000_000}},Actor:stitch.Actor{Kind:"human",ID:owner.String(),Name:"Owner"}});if err!=nil{t.Fatal(err)}
	if _,err=pool.Exec(ctx,"INSERT INTO stitch_project_grants(project_id,user_id,role) VALUES($1,$2,'editor')",created.Snapshot.ID,editor);err!=nil{t.Fatal(err)}
	tx,err:=pool.Begin(ctx);if err!=nil{t.Fatal(err)};defer tx.Rollback(ctx)
	items,err:=ResolveStoredTx(ctx,tx,dbc,editor,"project",created.Snapshot.ID.String());if err!=nil{t.Fatal(err)}
	if len(items)!=2||items[0].OwnerID!=owner.String()||items[1].OwnerID!=owner.String(){t.Fatalf("resolved project items=%+v",items)}
	if items[0].SourceVideoID!=uuid.UUID(v1.Bytes)||items[1].SourceVideoID!=uuid.UUID(v2.Bytes){t.Fatalf("wrong source mapping: %+v",items)}
	sources,err:=SourceIDs(ctx,dbc,created.Snapshot.Document);if err!=nil{t.Fatal(err)}
	if len(sources)!=2 { t.Fatalf("SourceIDs=%v",sources) }
}
