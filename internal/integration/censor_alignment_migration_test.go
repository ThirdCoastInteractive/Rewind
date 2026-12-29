//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

const censorMigrationTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func TestCensorAlignmentMigrationFreshAndUpgrade(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	goose.SetBaseFS(os.DirFS(filepath.Join(root, "internal", "db")))
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.New(ctx, censorMigrationTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	defer goose.SetTableName("goose_db_version")

	runInSchema := func(t *testing.T, through int64, seedLegacy bool) *pgxpool.Pool {
		t.Helper()
		schema := "censor_migration_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if _, err := admin.Exec(ctx, "CREATE SCHEMA \""+schema+"\""); err != nil {
			t.Fatal(err)
		}
		config, err := pgxpool.ParseConfig(censorMigrationTestDSN)
		if err != nil {
			t.Fatal(err)
		}
		config.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
		pool, err := pgxpool.NewWithConfig(ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			pool.Close()
			_, _ = admin.Exec(context.Background(), "DROP SCHEMA \""+schema+"\" CASCADE")
		})
		goose.SetTableName(schema + ".goose_db_version")
		std := stdlib.OpenDBFromPool(pool)
		t.Cleanup(func() { _ = std.Close() })
		if err := goose.UpToContext(ctx, std, "sql/migrations", through); err != nil {
			t.Fatalf("migrate schema through %d: %v", through, err)
		}
		if seedLegacy {
			seedCensorAlignmentRows(t, ctx, pool)
			if err := goose.UpContext(ctx, std, "sql/migrations"); err != nil {
				t.Fatalf("upgrade schema through latest: %v", err)
			}
		}
		goose.SetTableName("goose_db_version")
		return pool
	}

	for _, tc := range []struct {
		name       string
		through    int64
		seedLegacy bool
	}{
		{name: "fresh install", through: goose.MaxVersion, seedLegacy: false},
		{name: "upgrade legacy alignment jobs", through: 170, seedLegacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := runInSchema(t, tc.through, tc.seedLegacy)
			var hasWaiting bool
			if err := pool.QueryRow(ctx, `SELECT EXISTS (
				SELECT 1 FROM pg_enum e JOIN pg_type t ON t.oid=e.enumtypid
				WHERE t.typname='export_status' AND t.typnamespace=current_schema()::regnamespace
				  AND e.enumlabel='waiting_alignment'
			)`).Scan(&hasWaiting); err != nil || hasWaiting {
				t.Fatalf("waiting_alignment remains in export_status: present=%v err=%v", hasWaiting, err)
			}
			if !tc.seedLegacy {
				return
			}
		for _, table := range []string{"stitch_jobs", "compose_jobs", "clip_exports"} {
				var status, lastError string
				if err := pool.QueryRow(ctx, "SELECT status::text, last_error FROM "+table+" LIMIT 1").Scan(&status, &lastError); err != nil {
					t.Fatalf("read terminalized %s: %v", table, err)
				}
				if status != "error" || !strings.Contains(lastError, "re-transcribe") || !strings.Contains(lastError, "no word timings") {
					t.Fatalf("%s status=%q error=%q", table, status, lastError)
				}
			}
			var n int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM ml_jobs WHERE kind='censor_align'`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("censor_align jobs=%d err=%v", n, err)
			}
			if _, err := pool.Exec(ctx, `SELECT 1 FROM censor_align_cues LIMIT 1`); err == nil {
				t.Fatal("censor_align_cues table remains")
			}
		})
	}
}

func seedCensorAlignmentRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	owner, video := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,user_name,password,email) VALUES($1,$2,'fixture',$3)`, owner, owner.String(), owner.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'fixture')`, video, "migration-test-"+video.String(), owner); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO stitch_jobs(created_by,title,status) VALUES($1,'legacy stitch','waiting_alignment')`, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO compose_jobs(project_id,video_id,created_by,status) VALUES(NULL,$1,$2,'waiting_alignment')`, video, owner); err != nil {
		t.Fatal(err)
	}
	var clip uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO clips(video_id,start_ts,end_ts,duration,created_by) VALUES($1,0,5,5,$2) RETURNING id`, video, owner).Scan(&clip); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO clip_exports(clip_id,created_by,format,file_path,status) VALUES($1,$2,'mp4','migration-test.mp4','waiting_alignment')`, clip, owner); err != nil {
		t.Fatal(err)
	}
	var job uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO ml_jobs(video_id,kind) VALUES($1,'censor_align') RETURNING id`, video).Scan(&job); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO censor_align_cues(job_id,ordinal,cue_start,cue_end,text) VALUES($1,0,1,2,'fuck')`, job); err != nil {
		t.Fatal(err)
	}
}
