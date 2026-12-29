//go:build integration

package integration

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/schedule"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestApprovedExportSweepQueuesWithoutCoverAndKeepsFailedAttempt(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	video := insertCreatorTestVideo(t, dbc, user, pgtype.UUID{}, "fixture", 10, 1000)
	doc := stitch.Document{Version: stitch.CurrentVersion, Title: "Approved", Width: 1920, Height: 1080, FPS: 30,
		Segments: []stitch.Segment{{ID: "cut", Type: "video", VideoID: video.String(), DurationUS: 5_000_000}}}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var project pgtype.UUID
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO stitch_projects(created_by,title,revision,upload_ready_revision,review_status,document,document_version,editor_enabled)
		VALUES($1,'Approved',1,1,'upload',$2,$3,true) RETURNING id`, user, raw, stitch.CurrentVersion).Scan(&project); err != nil {
		t.Fatal(err)
	}
	if err := schedule.EnsureApprovedExports(ctx, dbc, time.Now()); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := dbc.Pool.QueryRow(ctx, `SELECT status FROM stitch_jobs WHERE project_id=$1 AND project_revision=1`, project).Scan(&status); err != nil || status != "queued" {
		t.Fatalf("approved cut without a cover: export status=%q, err=%v", status, err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_jobs SET status='error', last_error='bad source' WHERE project_id=$1`, project); err != nil {
		t.Fatal(err)
	}
	if err := schedule.EnsureApprovedExports(ctx, dbc, time.Now()); err != nil {
		t.Fatal(err)
	}
	var total, failed int
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE status='error') FROM stitch_jobs WHERE project_id=$1`, project).Scan(&total, &failed); err != nil || total != 1 || failed != 1 {
		t.Fatalf("sweep changed a failed attempt: total=%d, failed=%d, err=%v", total, failed, err)
	}
}

func TestAutomaticPublishKeepsRetryingAndReconsidersChangedInputs(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	q := dbc.Queries(ctx)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func(query string, args ...any) pgtype.UUID {
		t.Helper()
		var value pgtype.UUID
		if err := dbc.Pool.QueryRow(ctx, query, args...).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	channel := id(`INSERT INTO publish_channels(name) VALUES('Fixture channel') RETURNING id`)
	missingPath := filepath.Join(t.TempDir(), "missing.mp4")
	setup := func(title string, when time.Time) (pgtype.UUID, pgtype.UUID) {
		p := id(`INSERT INTO stitch_projects(created_by,title,revision,description,tags)
			VALUES($1,$2,1,'Fixture description',ARRAY['fixture']) RETURNING id`, user, title)
		thumb := id(`INSERT INTO stitch_thumbnails(project_id,size_preset,spec,status,author_id,author_kind,last_editor_kind)
			VALUES($1,'long','{}','rendered',$2,'human','human') RETURNING id`, p, user)
		exec(`UPDATE stitch_projects SET thumbnail_id=$2 WHERE id=$1`, p, thumb)
		exec(`UPDATE stitch_projects SET thumbnail_ready_id=$2,thumbnail_ready_rev=1,review_status='upload',upload_ready_revision=1 WHERE id=$1`, p, thumb)
		exec(`INSERT INTO stitch_jobs(created_by,title,project_id,project_revision,status,file_path,render_kind)
			VALUES($1,$2,$3,1,'ready',$4,'export')`, user, title, p, missingPath)
		item := id(`INSERT INTO calendar_items(channel_id,project_id,publish_at) VALUES($1,$2,$3) RETURNING id`, channel, p, when)
		return p, item
	}
	now := time.Now()
	_, expired := setup("Expired slot", now.Add(-time.Hour))
	futureProject, future := setup("Missing export file", now.Add(3*time.Hour))
	sweep := func() {
		t.Helper()
		if err := schedule.PublishApproved(ctx, dbc); err != nil {
			t.Fatal(err)
		}
	}
	check := func(item pgtype.UUID, attempts int, retry bool, contains string) {
		t.Helper()
		var got int
		var pending bool
		var message string
		if err := dbc.Pool.QueryRow(ctx, `SELECT auto_publish_attempts, auto_publish_retry_at IS NOT NULL, auto_publish_error FROM calendar_items WHERE id=$1`, item).Scan(&got, &pending, &message); err != nil {
			t.Fatal(err)
		}
		if got != attempts || pending != retry || !strings.Contains(message, contains) {
			t.Fatalf("attempts=%d, retry=%v, message=%q", got, pending, message)
		}
	}
	sweep()
	sweep()
	check(expired, 1, true, "cannot inspect rendered export")
	check(future, 1, true, "cannot inspect rendered export")
	for range 5 {
		exec(`UPDATE calendar_items SET auto_publish_retry_at=now()-interval '1 second' WHERE id=$1`, future)
		sweep()
	}
	sweep()
	check(future, 6, true, "cannot inspect rendered export")
	exec(`UPDATE calendar_items SET publish_at=publish_at+interval '1 day',version=version+1 WHERE id=$1`, expired)
	exec(`INSERT INTO stitch_jobs(created_by,project_id,project_revision,status,file_path,render_kind)
		VALUES($1,$2,1,'ready',$3,'export')`, user, futureProject, missingPath)
	eligible, err := q.ListAutomaticPublishCandidates(ctx)
	if err != nil || len(eligible) != 2 || eligible[0].Attempts != 0 || eligible[1].Attempts != 0 {
		t.Fatalf("changed slot or export did not reset eligibility: %+v, %v", eligible, err)
	}
}
