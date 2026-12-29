package db

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// TestPrepareEditorialDatabase is the release runner's explicit setup step.
// Keep the normal database connection and any downgrade target out of it.
func TestPrepareEditorialDatabase(t *testing.T) {
	if os.Getenv("REWIND_PREPARE_EDITORIAL_TEST_DB") != "1" {
		t.Skip("explicit release setup only")
	}
	cfg, e := pgxpool.ParseConfig(os.Getenv("REWIND_EDITORIAL_TEST_URL"))
	if e != nil {
		t.Fatal(e)
	}
	if cfg.ConnConfig.Database != "rewind_test" || cfg.ConnConfig.Host != "127.0.0.1" {
		t.Fatal("requires local disposable rewind_test database")
	}
	for _, k := range []string{"GOOSE_DOWN_TO", "GOOSE_UP_TO"} {
		if _, ok := os.LookupEnv(k); ok {
			t.Fatalf("unset %s", k)
		}
	}
	pool, e := pgxpool.NewWithConfig(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	d := DatabaseConnection{Pool: pool}
	if e = d.Migrate(t.Context()); e != nil {
		t.Fatal(e)
	}
}

// TestEditorialUpgrade creates its own database and never downgrades the DSN's
// database, which can be shared with other integration tests.
func TestEditorialUpgrade(t *testing.T) {
	dsn := os.Getenv("REWIND_EDITORIAL_TEST_URL")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL server with CREATEDB")
	}
	ctx := t.Context()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	cfg, e := pgx.ParseConfig(dsn)
	check(e)
	admin, e := pgx.ConnectConfig(ctx, cfg)
	check(e)
	defer admin.Close(ctx)
	name := "rewind_upgrade_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quoted := pgx.Identifier{name}.Sanitize()
	_, e = admin.Exec(ctx, "CREATE DATABASE "+quoted)
	check(e)
	defer func() {
		if _, err := admin.Exec(ctx, "DROP DATABASE "+quoted); err != nil {
			t.Errorf("cleaning up test database %s: %v", name, err)
		}
	}()
	cfg.Database = name
	isolated := stdlib.OpenDB(*cfg)
	defer isolated.Close()
	var actual string
	check(isolated.QueryRowContext(ctx, "SELECT current_database()").Scan(&actual))
	if actual != name {
		t.Fatal("unexpected migration target")
	}
	source, e := fs.Sub(embedMigrations, "sql/migrations")
	check(e)
	provider, e := goose.NewProvider(goose.DialectPostgres, isolated, source)
	check(e)
	_, e = provider.UpTo(ctx, 255)
	check(e)
	run := func(sql string) { t.Helper(); _, e := isolated.ExecContext(ctx, sql); check(e) }
	run(`INSERT INTO users(id,user_name,email,password,role,enabled) VALUES
 (gen_random_uuid(),'legacy_owner','owner@example.test','fixture','admin',true),
 (gen_random_uuid(),'legacy_editor','editor@example.test','fixture','admin',true)`)
	run(`INSERT INTO api_tokens(user_id,name,token_hash,scopes) SELECT id,'existing','fixture-hash',ARRAY['mcp:read','mcp:write'] FROM users WHERE user_name='legacy_owner'`)
	run(`INSERT INTO videos(src,archived_by,title,duration_seconds) SELECT 'fixture:legacy',id,'Full episode',5400 FROM users WHERE user_name='legacy_owner'`)
	run(`INSERT INTO stitch_projects(created_by,title,document,revision,editor_enabled,review_status,review_note,review_note_version,review_marks,review_response,review_response_revision,archived_at,upload_ready_revision,youtube_video_id)
 SELECT u.id,s.title,jsonb_build_object('version',1,'width',1920,'height',1080,'fps',30,'segments',jsonb_build_array(jsonb_build_object('type','video','id','one','video_id',v.id,'source_in_us',1000000,'start_us',0,'duration_us',92000000)),'captions','[{"id":"caption","segment_id":"one","start_us":0,"end_us":2000000,"text":"Archived cut"}]'::jsonb),7,true,s.status,s.note,3,'[{"kind":"point","start_us":1000000,"label":"Keep this"}]'::jsonb,s.response,CASE WHEN s.response<>'' THEN 7 END,CASE WHEN s.status='dropped' THEN now() END,CASE WHEN s.status='upload' THEN 7 END,CASE WHEN s.title='Posted' THEN 'fixture-yt1' ELSE '' END
 FROM users u JOIN videos v ON v.archived_by=u.id CROSS JOIN (VALUES
 ('Needs context','','Restore the lead-in',''),
 ('Returned','review','Keep the exchange','Restored the reaction'),
 ('Closed','dropped','Do not retry',''),
 ('Approved','upload','',''),
 ('Posted','upload','','')) s(title,status,note,response)
 WHERE u.user_name='legacy_owner'`)
	run(`INSERT INTO stitch_project_grants(project_id,user_id,role) SELECT p.id,u.id,'editor' FROM stitch_projects p CROSS JOIN users u WHERE u.user_name='legacy_editor' AND p.title='Returned'`)
	run(`INSERT INTO stitch_edits(project_id,owner_id,operation_key,request_hash,revision,actor_kind,actor_id,before_document,after_document)
 SELECT id,created_by,'old-edit','old-hash',7,'human',created_by::text,'{}',document FROM stitch_projects`)
	snapshot := func() string {
		var s string
		check(isolated.QueryRowContext(ctx, `SELECT jsonb_build_array(
   (SELECT jsonb_agg(to_jsonb(p) - 'created_by_agent' ORDER BY p.id) FROM stitch_projects p),
   (SELECT jsonb_agg(to_jsonb(e) ORDER BY e.id) FROM stitch_edits e),
   (SELECT jsonb_agg(to_jsonb(a) ORDER BY a.id) FROM api_tokens a),
   (SELECT jsonb_agg(to_jsonb(g) ORDER BY g.project_id) FROM stitch_project_grants g),
   (SELECT jsonb_agg(to_jsonb(v) ORDER BY v.id) FROM videos v))::text`).Scan(&s))
		return s
	}
	before := snapshot()
	// Interrupt 256 after some DDL and verify goose rolls the transaction
	// back. Removing the deliberate naming collision must make retry safe.
	run("CREATE TABLE editorial_candidates (collision boolean)")
	if _, e = provider.UpTo(ctx, 256); e == nil {
		t.Fatal("expected the injected migration failure")
	}
	var rolledBack bool
	check(isolated.QueryRowContext(ctx, "SELECT to_regclass('editorial_profiles') IS NULL AND to_regclass('editorial_jobs') IS NULL").Scan(&rolledBack))
	if !rolledBack || before != snapshot() {
		t.Fatal("failed migration left partial state")
	}
	run("DROP TABLE editorial_candidates")
	_, e = provider.Up(ctx)
	check(e)
	if before != snapshot() {
		t.Fatal("the editorial migration changed a saved project, edit, grant, token or source")
	}
	var count int
	// Migration 262 adds attribution without guessing who created old projects.
	check(isolated.QueryRowContext(ctx, "SELECT count(*) FROM stitch_projects WHERE created_by_agent = 'unknown'").Scan(&count))
	if count != 5 {
		t.Fatalf("got %d of 5 legacy projects with unknown attribution", count)
	}
	check(isolated.QueryRowContext(ctx, `SELECT count(*) FROM editorial_feedback f JOIN stitch_projects p ON p.id=f.project_id
 WHERE f.project_revision=p.revision AND f.note=p.review_note AND f.note_version=p.review_note_version AND f.marks=p.review_marks
 AND f.response=p.review_response AND f.response_revision IS NOT DISTINCT FROM p.review_response_revision
 AND f.created_at=p.updated_at AND cardinality(f.categories)=0 AND f.author_id IS NULL
 AND f.state=CASE p.title WHEN 'Closed' THEN 'dropped' WHEN 'Returned' THEN 'responded' ELSE 'historical' END`).Scan(&count))
	if count != 3 {
		t.Fatalf("got %d of 3 legacy notes with preserved feedback history", count)
	}
}
