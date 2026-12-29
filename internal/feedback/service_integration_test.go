//go:build integration

package feedback

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
)

const feedbackTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func feedbackDB(t *testing.T) (*db.DatabaseConnection, pgtype.UUID, pgtype.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	adminCfg, err := pgxpool.ParseConfig(feedbackTestDSN)
	if err != nil {
		t.Skipf("disposable DB unavailable: %v", err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	if err != nil {
		t.Skipf("disposable DB unavailable: %v", err)
	}
	schema := "feedback_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA \""+schema+"\""); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(feedbackTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	var ext string
	if err = admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname),','),'') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&ext); err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + "," + strings.Trim(ext, ",") + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	goose.SetTableName(schema + ".goose_db_version")
	dbc := &db.DatabaseConnection{Pool: pool}
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	if err != nil {
		pool.Close()
		_, _ = admin.Exec(ctx, "DROP SCHEMA \""+schema+"\" CASCADE")
		admin.Close()
		t.Fatal(err)
	}
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, owner, owner.String(), owner.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'Feedback test','[]','[]')`, project, owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA \""+schema+"\" CASCADE")
		admin.Close()
	})
	return dbc, owner, project
}

func TestPostgresFeedbackGlobalAuthorBotMeAndResolution(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := feedbackDB(t)
	human := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	bot := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	otherBot := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	target := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_thumbnails(id,project_id,name,size_preset,spec,author_kind,author_id,author_name,last_editor_kind) VALUES($1,$2,'bot draft','yt','{"size":[1280,720],"layout":"split","quality":90,"layers":[]}','bot',$3,'writer','bot')`, target, project, bot); err != nil {
		t.Fatal(err)
	}
	svc := NewService(dbc)
	req, err := svc.RequestRetry(ctx, Actor{UserID: owner, ActorID: human, Kind: "human", Name: "editor"}, "thumbnail", target, project, "text covers face")
	if err != nil {
		t.Fatal(err)
	}
	if req.TargetAuthorID != bot || req.TargetAuthorKind != "bot" {
		t.Fatalf("target bot identity lost: %+v", req)
	}
	visible, err := svc.List(ctx, Actor{UserID: owner, ActorID: bot, Kind: "bot", Name: "writer"}, ListFilter{AuthorBotMe: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 1 || visible[0].ID != req.ID {
		t.Fatalf("author bot sees requests=%+v", visible)
	}
	other, err := svc.List(ctx, Actor{UserID: owner, ActorID: otherBot, Kind: "bot"}, ListFilter{AuthorBotMe: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 0 {
		t.Fatalf("another bot saw private author feedback: %+v", other)
	}
	resolved, err := svc.Resolve(ctx, Actor{UserID: owner, ActorID: bot, Kind: "bot", Name: "writer"}, req.ID, "declined", pgtype.UUID{}, "will keep current composition")
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Status != "resolved" || resolved.Resolution != "declined" || resolved.ResolvedBy != bot {
		t.Fatalf("bad resolved request: %+v", resolved)
	}
	all, err := svc.List(ctx, Actor{UserID: owner, ActorID: human, Kind: "human"}, ListFilter{Status: "resolved"})
	if err != nil || len(all) != 1 {
		t.Fatalf("authorized global list=%+v err=%v", all, err)
	}
	outsider := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, outsider, outsider.String(), outsider.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	hidden, err := svc.List(ctx, Actor{UserID: outsider, Kind: "human"}, ListFilter{})
	if err != nil || len(hidden) != 0 {
		t.Fatalf("global list escaped project grants: %+v err=%v", hidden, err)
	}
}
