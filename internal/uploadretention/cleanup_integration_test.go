//go:build integration && linux

package uploadretention

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/youtube"
)

type fakeOwner struct{ before func() }

func (f fakeOwner) ReadUploadStates(_ context.Context, _ youtube.Account, _ []string) (map[string]youtube.UploadState, error) {
	if f.before != nil {
		f.before()
	}
	s := publicUpload()
	return map[string]youtube.UploadState{s.ID: s}, nil
}

func TestSweepAndRecovery(t *testing.T) {
	dsn := os.Getenv("REWIND_RETENTION_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.Host != "127.0.0.1" || cfg.ConnConfig.Database != "rewind_test" || cfg.ConnConfig.User != "rewind_test" {
		t.Fatal("expected disposable local rewind_test")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := (&db.DatabaseConnection{Pool: pool}).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	base := t.TempDir()
	dir := filepath.Join(base, "stitch")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	id, user, project, owner := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	name := filepath.Join(dir, id+".mp4")
	if err := os.WriteFile(name, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", user, user, user+"@fixture")
	exec("INSERT INTO youtube_accounts(id,client_id,client_secret) VALUES($1,'test','test')", owner)
	exec("INSERT INTO stitch_projects(id,created_by,title,segments,global_filters,document,document_version,revision,editor_enabled) VALUES($1,$2,'test','[]','[]','{}',1,0,true)", project, user)
	exec("INSERT INTO stitch_jobs(id,created_by,title,project_id,render_kind,project_revision,output_settings_hash,status,file_path,size_bytes,document_snapshot) VALUES($1,$2,'test',$3,'export',0,'settings','ready',$4,4,jsonb_build_array($5::text))", id, user, project, name, id)
	exec("INSERT INTO youtube_uploads(export_kind,export_id,project_id,status,youtube_video_id,uploaded_at,processing_status,file_size_bytes,file_modified_at_ns,readback_account_id) VALUES('stitch',$1,$2,'uploaded','a1234567890',now(),'succeeded',4,$3,$4)", id, project, st.ModTime().UnixNano(), owner)
	var before func()
	check := func(apply bool, n int) {
		t.Helper()
		result, err := Sweep(ctx, pool, base, fakeOwner{before}, nil, apply)
		if err != nil || len(result.IDs) != n || result.Bytes != int64(4*n) {
			t.Fatalf("sweep %+v error %v", result, err)
		}
	}
	check(true, 0)
	exec("UPDATE youtube_uploads SET uploaded_at=now()-interval '15 days' WHERE export_id=$1", id)
	check(false, 1)
	if err := os.Link(name, name+".link"); err != nil {
		t.Fatal(err)
	}
	check(true, 0)
	if err := os.Remove(name + ".link"); err != nil {
		t.Fatal(err)
	}
	before = func() { exec("UPDATE stitch_jobs SET retention_reason='hold' WHERE id=$1", id) }
	check(true, 0)
	before = nil
	exec("UPDATE stitch_jobs SET retention_reason='' WHERE id=$1", id)
	exec("UPDATE stitch_projects SET document=jsonb_build_object('export', $2::text) WHERE id=$1", project, id)
	check(true, 0)
	// Even a missing index row must not permit deletion.
	exec("DELETE FROM stitch_project_document_refs WHERE project_id=$1", project)
	check(true, 0)
	exec("UPDATE stitch_projects SET document='{}' WHERE id=$1", project)
	check(false, 1)
	for _, field := range []string{"undo_stack", "redo_stack"} {
		exec("UPDATE stitch_projects SET "+field+"=ARRAY[$2::uuid] WHERE id=$1", project, id)
		check(true, 0)
		exec("UPDATE stitch_projects SET "+field+"='{}' WHERE id=$1", project)
		check(false, 1)
	}
	for _, field := range []string{"legacy_snapshot", "segments"} {
		exec("UPDATE stitch_projects SET "+field+"=jsonb_build_array($2::text) WHERE id=$1", project, "prefix/"+strings.ToUpper(id)+".mp4")
		check(true, 0)
		exec("UPDATE stitch_projects SET "+field+"='[]' WHERE id=$1", project)
		check(false, 1)
	}
	sibling := uuid.NewString()
	exec("INSERT INTO stitch_jobs(id,created_by,title,project_id,render_kind,status,document_snapshot) VALUES($1,$2,'nested',$3,'export','ready',jsonb_build_array($4::text,$4::text))", sibling, user, project, id)
	check(true, 0)
	exec("DELETE FROM stitch_job_document_refs WHERE job_id=$1", sibling)
	check(true, 0)
	exec("DELETE FROM stitch_jobs WHERE id=$1", sibling)
	check(false, 1)
	if err := os.Rename(name, name+pending); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE stitch_jobs SET retention_reason='hold' WHERE id=$1", id)
	check(true, 0)
	if _, err := os.Stat(name); err != nil {
		t.Fatal("not restored", err)
	}
	exec("UPDATE stitch_jobs SET retention_reason='' WHERE id=$1", id)
	check(true, 1)
	check(true, 0)
	for _, p := range []string{name, name + pending} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("remaining file", p, err)
		}
	}
	var retired bool
	if err := pool.QueryRow(ctx, "SELECT j.file_path='' AND j.file_deleted_at IS NOT NULL AND u.file_deleted_at IS NOT NULL AND u.status='uploaded' FROM stitch_jobs j JOIN youtube_uploads u ON u.export_id=j.id WHERE j.id=$1", id).Scan(&retired); err != nil || !retired {
		t.Fatal("missing retirement markers", err)
	}
}
