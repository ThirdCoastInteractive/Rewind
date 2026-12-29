//go:build integration

package download

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

func TestDownloadSpoolVacuumRequiresCompletedLocalArchive(t *testing.T) {
	ctx := context.Background()
	dbc, owner, _ := downloadCancelTestDB(t, ctx)
	spool := t.TempDir()
	plugin.Use(plugin.Set{Blob: builtin.NewDisk(t.TempDir())})
	t.Cleanup(plugin.Reset)
	cutoff := time.Now().Add(-downloadSpoolRetention)

	for _, tc := range []struct {
		name, status, ingestStatus string
		fresh, missing, live       bool
		remove                     bool
	}{
		{name: "archived", status: "succeeded", ingestStatus: "succeeded", remove: true},
		{name: "active download", status: "processing", ingestStatus: "succeeded"},
		{name: "failed download", status: "failed", ingestStatus: "succeeded"},
		{name: "pending ingest", status: "succeeded", ingestStatus: "queued"},
		{name: "fresh archive", status: "succeeded", ingestStatus: "succeeded", fresh: true},
		{name: "missing master", status: "succeeded", ingestStatus: "succeeded", missing: true},
		{name: "open capture", status: "succeeded", ingestStatus: "succeeded", live: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			videoID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
			videoDir, err := plugin.VideoDir(videoID.String())
			if err != nil {
				t.Fatal(err)
			}
			master := filepath.Join(videoDir, videoID.String()+".video.mp4")
			if !tc.missing {
				if err := os.MkdirAll(videoDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(master, []byte("archived video"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,video_path,media,ingest_open)
				VALUES($1,$2,$3,'vacuum fixture',$4,'file',$5)`, videoID, "fixture:"+videoID.String(), owner, master, tc.live); err != nil {
				t.Fatal(err)
			}
			jobID := insertCancelTestJob(t, ctx, dbc, owner, tc.status)
			jobDir := filepath.Join(spool, "downloads", jobID.String())
			if err := os.MkdirAll(jobDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(jobDir, "capture.ts.part"), []byte("spooled media"), 0o600); err != nil {
				t.Fatal(err)
			}
			finished := cutoff.Add(-time.Hour)
			if tc.fresh {
				finished = cutoff.Add(time.Hour)
			}
			if _, err := dbc.Exec(ctx, `UPDATE download_jobs SET video_id=$2, spool_dir=$3, finished_at=$4 WHERE id=$1`, jobID, videoID, jobDir, finished); err != nil {
				t.Fatal(err)
			}
			if _, err := dbc.Exec(ctx, `INSERT INTO ingest_jobs(download_job_id,video_id,status,finished_at) VALUES($1,$2,$3,$4)`, jobID, videoID, tc.ingestStatus, finished); err != nil {
				t.Fatal(err)
			}
			vacuumDownloadSpool(ctx, dbc, spool, cutoff)
			_, err = os.Stat(jobDir)
			if (tc.remove && !errors.Is(err, os.ErrNotExist)) || (!tc.remove && err != nil) {
				t.Fatalf("removed=%t want %t (stat: %v)", errors.Is(err, os.ErrNotExist), tc.remove, err)
			}
			if tc.remove {
				if contents, err := os.ReadFile(master); err != nil || string(contents) != "archived video" {
					t.Fatalf("archived master changed: %q, %v", contents, err)
				}
			}
		})
	}
}
