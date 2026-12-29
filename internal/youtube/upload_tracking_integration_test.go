//go:build integration

package youtube

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

const youtubeTrackingTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func TestUncensoredUploadRequiresEverySourceShowToOptIn(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := youtubeTrackingTestDB(t, ctx)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := dbc.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	redbar, regular := uuid.New(), uuid.New()
	exec("INSERT INTO creators(id,name,export_censor) VALUES($1,'Redbar',false),($2,'Regular show',true)", redbar, regular)
	video := func(show any) string {
		t.Helper()
		id := uuid.NewString()
		exec("INSERT INTO videos(id,src,title,archived_by,show_creator_id) VALUES($1,$2,'upload policy',$3,$4)", id, "show-policy-"+id, owner, show)
		return id
	}
	redbarVideo, regularVideo, unknownVideo := video(redbar), video(regular), video(nil)
	for _, tc := range []struct {
		name    string
		videos  []string
		allowed bool
	}{
		{"only Redbar", []string{redbarVideo}, true},
		{"regular show", []string{regularVideo}, false},
		{"unlinked source", []string{unknownVideo}, false},
		{"mixed show", []string{redbarVideo, regularVideo}, false},
		{"partly unlinked", []string{redbarVideo, unknownVideo}, false},
		{"no source", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := stitch.Document{Version: 1}
			for _, id := range tc.videos {
				doc.Segments = append(doc.Segments, stitch.Segment{Type: "video", VideoID: id})
			}
			raw, err := json.Marshal(stitch.RenderSnapshot{Document: doc})
			if err != nil {
				t.Fatal(err)
			}
			job := stitch.RenderJob{ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Document: raw}
			if _, err := dbc.Exec(ctx, "INSERT INTO stitch_jobs(id,created_by,project_id,title,status,file_path,document_snapshot) VALUES($1,$2,$3,'policy','ready','unused',$4)", job.ID, owner, project, raw); err != nil {
				t.Fatal(err)
			}
			err = validateStitchUploadCensor(ctx, dbc, job)
			if (err == nil) != tc.allowed {
				t.Fatalf("allow uncensored = %v, error %v", tc.allowed, err)
			}
			if tc.allowed {
				return
			}
			if !strings.Contains(err.Error(), "censor timing evidence") {
				t.Fatalf("expected missing censor evidence, got %v", err)
			}
			// A confirmed reupload follows an early path that previously skipped the gate.
			export := Export{Kind: "stitch", ID: job.ID, CreatedBy: owner, ProjectID: project}
			_, err = Publish(WithReuploadConfirm(ctx), dbc, Client{}, export, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
			if err == nil || !strings.Contains(err.Error(), "censor timing evidence") {
				t.Fatalf("uncensored reupload passed the show gate: %v", err)
			}
		})
	}
	for _, tc := range []struct {
		name    string
		video   string
		allowed bool
	}{{"Redbar clip", redbarVideo, true}, {"regular clip", regularVideo, false}, {"unlinked clip", unknownVideo, false}} {
		t.Run(tc.name, func(t *testing.T) {
			clipID := uuid.New()
			export := Export{Kind: "clip", ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, CreatedBy: owner}
			if _, err := dbc.Exec(ctx, "INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,0,10,10,$3,'policy')", clipID, tc.video, owner); err != nil {
				t.Fatal(err)
			}
			if _, err := dbc.Exec(ctx, "INSERT INTO clip_exports(id,clip_id,created_by,file_path,status) VALUES($1,$2,$3,'unused','ready')", export.ID, clipID, owner); err != nil {
				t.Fatal(err)
			}
			err := validateClipUploadCensor(ctx, dbc, export)
			if (err == nil) != tc.allowed {
				t.Fatalf("allow standalone clip = %v, error %v", tc.allowed, err)
			}
			if !tc.allowed {
				_, err = Publish(WithReuploadConfirm(ctx), dbc, Client{}, export, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
				if err == nil || !strings.Contains(err.Error(), "needs verified censor timing") {
					t.Fatalf("clip reupload passed the show gate: %v", err)
				}
			}
		})
	}

}

func TestYouTubeUploadTrackingEndToEnd(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := youtubeTrackingTestDB(t, ctx)
	q := dbc.Queries(ctx)
	otherUser := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", otherUser, otherUser.String(), otherUser.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.InsertYouTubeAccount(ctx, &db.InsertYouTubeAccountParams{Label: "fixture", ClientID: "client", ClientSecret: "secret", RefreshToken: "refresh"}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "exports")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXPORTS_DIR", root)

	var putCalls atomic.Int32
	var sawNotifySubscribers atomic.Bool
	var retryDeletedUpload atomic.Bool
	var failToken atomic.Bool
	var failPut atomic.Bool
	var readbackFixture atomic.Bool
	var failReadback atomic.Bool
	var blockPut atomic.Bool
	putEntered := make(chan struct{}, 1)
	releasePut := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if failToken.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
		case "/upload":
			if r.URL.Query().Get("notifySubscribers") == "true" {
				sawNotifySubscribers.Store(true)
			}
			w.Header().Set("Location", "http://"+r.Host+"/put")
			w.WriteHeader(http.StatusOK)
		case "/put":
			putCalls.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			if blockPut.Load() {
				select {
				case putEntered <- struct{}{}:
				default:
				}
				<-releasePut
			}
			if failPut.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if readbackFixture.Load() {
				_, _ = io.WriteString(w, `{"id":"yt-readback"}`)
			} else if retryDeletedUpload.Load() {
				_, _ = io.WriteString(w, `{"id":"yt-recreated"}`)
			} else {
				_, _ = io.WriteString(w, `{"id":"yt-confirmed"}`)
			}
		case "/videos":
			w.Header().Set("Content-Type", "application/json")
			if failReadback.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if r.URL.Query().Get("id") == "yt-readback" {
				_, _ = io.WriteString(w, `{"items":[{"id":"yt-readback","processingDetails":{"processingStatus":"succeeded"}}]}`)
			} else if retryDeletedUpload.Load() {
				_, _ = io.WriteString(w, `{"items":[{"id":"yt-recreated","processingDetails":{"processingStatus":"processing"}}]}`)
			} else {
				_, _ = io.WriteString(w, `{"items":[{"id":"yt-confirmed","processingDetails":{"processingStatus":"processing"}}]}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", UploadURL: server.URL + "/upload", APIBase: server.URL}

	newExport := func(createdBy, proj pgtype.UUID, title string) Export {
		t.Helper()
		videoID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		clipID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		exportID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := dbc.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,duration_seconds) VALUES($1,$2,$3,$4,10)", videoID, "youtube-tracking-"+videoID.String(), createdBy, title); err != nil {
			t.Fatal(err)
		}
		if _, err := dbc.Exec(ctx, "INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,0,10,10,$3,$4)", clipID, videoID, createdBy, title); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, exportID.String()+".mp4")
		if err := os.WriteFile(path, []byte("fake video bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := dbc.Exec(ctx, "INSERT INTO clip_exports(id,clip_id,created_by,file_path,status,size_bytes) VALUES($1,$2,$3,$4,'ready',16)", exportID, clipID, createdBy, path); err != nil {
			t.Fatal(err)
		}
		return Export{Kind: "clip", ID: exportID, CreatedBy: createdBy, ProjectID: proj, Title: title, FilePath: path}
	}

	confirmed := newExport(owner, pgtype.UUID{}, "confirmed")
	scheduledAt := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	got, err := publish(ctx, q, client, confirmed, "Upload title", "A show discussion", []string{"show"}, "scheduled", scheduledAt, pgtype.UUID{}, "", "", false)
	if err != nil || got["published"] != true || got["youtube_video_id"] != "yt-confirmed" || got["privacy"] != "private" || got["file_deleted_after_upload"] != false || got["uploaded_at"] == nil {
		t.Fatalf("confirmed upload result=%v err=%v", got, err)
	}
	if _, err = os.Stat(confirmed.FilePath); err != nil {
		t.Fatalf("confirmed export file was not retained: %v", err)
	}
	tracked, err := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "clip", ExportID: confirmed.ID})
	if err != nil || tracked.Status != "uploaded" || tracked.YoutubeVideoID != "yt-confirmed" || tracked.Privacy != "private" || !tracked.ScheduledPublishAt.Valid || !tracked.UploadedAt.Valid || tracked.FileDeletedAt.Valid || tracked.ProcessingStatus != "processing" {
		t.Fatalf("tracking row=%+v err=%v", tracked, err)
	}
	if err := UpdateTrackedVideoVisibility(ctx, q, tracked.YoutubeVideoID, "public", ""); err != nil {
		t.Fatalf("reconcile public visibility: %v", err)
	}
	tracked, err = q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "clip", ExportID: confirmed.ID})
	if err != nil || tracked.Privacy != "public" || tracked.ScheduledPublishAt.Valid {
		t.Fatalf("public tracking did not clear schedule: row=%+v err=%v", tracked, err)
	}
	rescheduledAt := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	if err := UpdateTrackedVideoVisibility(ctx, q, tracked.YoutubeVideoID, "private", rescheduledAt); err != nil {
		t.Fatalf("reconcile scheduled visibility: %v", err)
	}
	tracked, err = q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "clip", ExportID: confirmed.ID})
	if err != nil || tracked.Privacy != "private" || !tracked.ScheduledPublishAt.Valid {
		t.Fatalf("scheduled tracking was not saved: row=%+v err=%v", tracked, err)
	}
	if err := UpdateTrackedVideoVisibility(ctx, q, tracked.YoutubeVideoID, "public", ""); err != nil {
		t.Fatalf("cancel schedule on public visibility: %v", err)
	}
	tracked, err = q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "clip", ExportID: confirmed.ID})
	if err != nil || tracked.Privacy != "public" || tracked.ScheduledPublishAt.Valid {
		t.Fatalf("schedule cancellation was not saved: row=%+v err=%v", tracked, err)
	}
	publicUpload := newExport(owner, pgtype.UUID{}, "public upload")
	publicResult, publicErr := publish(ctx, q, client, publicUpload, "Upload title", "A show discussion", []string{"show"}, "public", "", pgtype.UUID{}, "", "", true)
	if publicErr != nil || publicResult["published"] != true || publicResult["privacy"] != "public" || !sawNotifySubscribers.Load() {
		t.Fatalf("public upload result=%v err=%v", publicResult, publicErr)
	}
	publicTracked, publicTrackErr := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "clip", ExportID: publicUpload.ID})
	if publicTrackErr != nil || publicTracked.Privacy != "public" || publicTracked.Status != "uploaded" {
		t.Fatalf("public upload tracking=%+v err=%v", publicTracked, publicTrackErr)
	}
	putCount := putCalls.Load()
	// Replays after the scheduled time remain idempotent and never upload again.
	replayed, replayErr := publish(ctx, q, client, confirmed, "Upload title", "A show discussion", []string{"show"}, "scheduled", "2020-01-01T00:00:00Z", pgtype.UUID{}, "", "", false)
	if replayErr != nil || replayed["youtube_video_id"] != "yt-confirmed" || putCalls.Load() != putCount {
		t.Fatalf("replay=%v err=%v puts=%d", replayed, replayErr, putCalls.Load())
	}

	failToken.Store(true)
	failed := newExport(owner, pgtype.UUID{}, "failed")
	if _, err = publish(ctx, q, client, failed, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false); err == nil {
		t.Fatal("expected token failure")
	}
	failToken.Store(false)
	failedRow, err := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "clip", ExportID: failed.ID})
	if err != nil || failedRow.Status != "failed" {
		t.Fatalf("definitive failure tracking=%+v err=%v", failedRow, err)
	}
	if _, err = os.Stat(failed.FilePath); err != nil {
		t.Fatalf("failed upload removed export: %v", err)
	}

	failPut.Store(true)
	unknown := newExport(owner, pgtype.UUID{}, "unknown")
	unknownResult, err := publish(ctx, q, client, unknown, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if err != nil || unknownResult["state"] != StateNeedsReconciliation || unknownResult["allowed_action"] != ActionStop || unknownResult["retryable"] != false {
		t.Fatalf("ambiguous upload result=%v err=%v", unknownResult, err)
	}
	failPut.Store(false)
	unknownRow, err := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "clip", ExportID: unknown.ID})
	if err != nil || unknownRow.Status != "unknown" {
		t.Fatalf("unknown tracking=%+v err=%v", unknownRow, err)
	}
	if _, err = os.Stat(unknown.FilePath); err != nil {
		t.Fatalf("ambiguous upload removed export: %v", err)
	}

	concurrent := newExport(owner, project, "concurrent")
	blockPut.Store(true)
	first := make(chan error, 1)
	go func() {
		_, e := publish(ctx, q, client, concurrent, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
		first <- e
	}()
	select {
	case <-putEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("first upload did not reach PUT")
	}
	secondResult, secondErr := publish(ctx, q, client, concurrent, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if secondErr != nil || secondResult["state"] != StateAlreadyInProgress || secondResult["allowed_action"] != ActionWait || secondResult["retryable"] != false || secondResult["published"] == true {
		t.Fatalf("duplicate upload result=%v err=%v", secondResult, secondErr)
	}
	blockPut.Store(false)
	close(releasePut)
	if err = <-first; err != nil {
		t.Fatalf("first concurrent upload: %v", err)
	}
	if got := putCalls.Load(); got != putCount+2 {
		t.Fatalf("unexpected PUT count %d; only unknown and one concurrent upload should add PUTs", got)
	}
	sharedJobID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	// Access checks need an unpublished project; the earlier project is confirmed.
	sharedProject := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'Shared project','[]','[]')", sharedProject, owner); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Exec(ctx, "INSERT INTO stitch_jobs(id,created_by,project_id,title,status,file_path) VALUES($1,$2,$3,'shared stitch','ready','/exports/shared-stitch.mp4')", sharedJobID, owner, sharedProject); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Exec(ctx, "INSERT INTO stitch_project_grants(project_id,user_id,role) VALUES($1,$2,'editor')", sharedProject, otherUser); err != nil {
		t.Fatal(err)
	}

	foreign := newExport(otherUser, pgtype.UUID{}, "foreign")
	rows, err := q.ListNotUploaded(ctx, &db.ListNotUploadedParams{UserID: owner, RowLimit: 100, RowOffset: 0})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.ExportID.String()] = true
	}
	if !seen[failed.ID.String()] || !seen[unknown.ID.String()] || !seen[sharedJobID.String()] || seen[confirmed.ID.String()] || seen[foreign.ID.String()] || len(seen) != 3 {
		t.Fatalf("not-uploaded scope/content mismatch: seen=%v foreign=%s project=%s", seen, foreign.ID.String(), project.String())
	}
	sharedRows, err := q.ListNotUploaded(ctx, &db.ListNotUploadedParams{UserID: otherUser, RowLimit: 100, RowOffset: 0})
	if err != nil {
		t.Fatal(err)
	}
	sharedSeen := map[string]bool{}
	for _, row := range sharedRows {
		sharedSeen[row.ExportID.String()] = true
	}
	if !sharedSeen[sharedJobID.String()] || !sharedSeen[foreign.ID.String()] || sharedSeen[failed.ID.String()] || sharedSeen[unknown.ID.String()] || len(sharedSeen) != 2 {
		t.Fatalf("shared-project not-uploaded scope mismatch: seen=%v", sharedSeen)
	}

	if err := UpdateTrackedVideoDeleted(ctx, q, "  "+tracked.YoutubeVideoID+"  "); err != nil {
		t.Fatalf("mark confirmed remote deletion: %v", err)
	}
	deletedRow, err := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "clip", ExportID: confirmed.ID})
	if err != nil || deletedRow.Status != "deleted" || !deletedRow.DeletedAt.Valid || deletedRow.YoutubeVideoID != tracked.YoutubeVideoID {
		t.Fatalf("deleted upload tracking=%+v err=%v", deletedRow, err)
	}
	deletedExports, err := q.ListNotUploaded(ctx, &db.ListNotUploadedParams{UserID: owner, RowLimit: 100, RowOffset: 0})
	if err != nil {
		t.Fatal(err)
	}
	deletedExportListed := false
	for _, row := range deletedExports {
		deletedExportListed = deletedExportListed || row.ExportID == confirmed.ID
	}
	if !deletedExportListed {
		t.Fatal("deleted upload's existing export was not available for reupload")
	}
	beforeReplay := putCalls.Load()
	retryDeletedUpload.Store(true)
	recreated, retryErr := publish(ctx, q, client, confirmed, "new title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", true)
	if retryErr != nil || recreated["published"] != true || recreated["youtube_video_id"] != "yt-recreated" || !sawNotifySubscribers.Load() {
		t.Fatalf("deleted upload retry result=%v err=%v", recreated, retryErr)
	}
	if putCalls.Load() != beforeReplay+1 {
		t.Fatalf("deleted upload retry PUT count: before=%d after=%d", beforeReplay, putCalls.Load())
	}
	if _, err = os.Stat(confirmed.FilePath); err != nil {
		t.Fatalf("deleted upload retry lost the existing export file: %v", err)
	}
	deletedRow, err = q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "clip", ExportID: confirmed.ID})
	if err != nil || deletedRow.Status != "uploaded" || deletedRow.YoutubeVideoID != "yt-recreated" || deletedRow.DeletedAt.Valid {
		t.Fatalf("reuploaded tracking=%+v err=%v", deletedRow, err)
	}
	remaining, err := q.ListNotUploaded(ctx, &db.ListNotUploadedParams{UserID: owner, RowLimit: 100, RowOffset: 0})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range remaining {
		if row.ExportID == confirmed.ID {
			t.Fatal("deleted upload was listed as ready for upload")
		}
	}

	readback := newExport(owner, pgtype.UUID{}, "readback recovery")
	readbackFixture.Store(true)
	failReadback.Store(true)
	beforeReadback := putCalls.Load()
	held, err := publish(ctx, q, client, readback, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if err != nil || held["state"] != StateNeedsReconciliation {
		t.Fatalf("temporary readback outcome=%v err=%v", held, err)
	}
	key := &db.GetYouTubeUploadByExportParams{ExportKind: readback.Kind, ExportID: readback.ID}
	record, err := q.GetYouTubeUploadByExport(ctx, key)
	if err != nil || record.Status != "unknown" || record.YoutubeVideoID != "yt-readback" || !record.ReadbackAccountID.Valid {
		t.Fatalf("accepted ID was not saved: row=%+v err=%v", record, err)
	}
	for _, fail := range []bool{true, false} {
		failReadback.Store(fail)
		if _, err := dbc.Exec(ctx, "UPDATE youtube_uploads SET updated_at=now()-interval '16 minutes' WHERE export_id=$1", readback.ID); err != nil {
			t.Fatal(err)
		}
		if err := ReconcileAcceptedUploads(ctx, dbc, client); err != nil {
			t.Fatal(err)
		}
		record, err := q.GetYouTubeUploadByExport(ctx, key)
		if err != nil || record.YoutubeVideoID != "yt-readback" || (record.Status == "uploaded") == fail {
			t.Fatalf("readback failure=%t row=%+v err=%v", fail, record, err)
		}
	}
	if putCalls.Load() != beforeReadback+1 {
		t.Fatal("readback recovery transferred the video again")
	}
}

func TestYouTubeProjectPublishGuard(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := youtubeTrackingTestDB(t, ctx)
	q := dbc.Queries(ctx)
	if _, err := q.InsertYouTubeAccount(ctx, &db.InsertYouTubeAccountParams{Label: "fixture", ClientID: "client", ClientSecret: "secret", RefreshToken: "refresh"}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "exports")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXPORTS_DIR", root)

	origConfirm := confirmYouTubeUploadFn
	t.Cleanup(func() { confirmYouTubeUploadFn = origConfirm })

	var putCalls atomic.Int32
	var sessionFail atomic.Bool
	var blockPut atomic.Bool
	var videoID atomic.Value
	videoID.Store("yt-one")
	putEntered := make(chan struct{}, 1)
	releasePut := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
		case "/upload":
			if sessionFail.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"invalid"}}`)
				return
			}
			w.Header().Set("Location", "http://"+r.Host+"/put")
			w.WriteHeader(http.StatusOK)
		case "/put":
			putCalls.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			if blockPut.Load() {
				select {
				case putEntered <- struct{}{}:
				default:
				}
				<-releasePut
			}
			id, _ := videoID.Load().(string)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":"%s"}`, id)
		case "/videos":
			id, _ := videoID.Load().(string)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"items":[{"id":"%s","status":{"privacyStatus":"private"},"processingDetails":{"processingStatus":"processing"}}]}`, id)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", UploadURL: server.URL + "/upload", APIBase: server.URL}

	newProject := func() pgtype.UUID {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := dbc.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'Guard','[]','[]')", id, owner); err != nil {
			t.Fatal(err)
		}
		return id
	}
	newExport := func(proj pgtype.UUID, title string) Export {
		t.Helper()
		video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		clipID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		exportID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := dbc.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,duration_seconds) VALUES($1,$2,$3,$4,10)", video, "youtube-guard-"+video.String(), owner, title); err != nil {
			t.Fatal(err)
		}
		if _, err := dbc.Exec(ctx, "INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,0,10,10,$3,$4)", clipID, video, owner, title); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, exportID.String()+".mp4")
		if err := os.WriteFile(path, []byte("fake video bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := dbc.Exec(ctx, "INSERT INTO clip_exports(id,clip_id,created_by,file_path,status,size_bytes) VALUES($1,$2,$3,$4,'ready',16)", exportID, clipID, owner, path); err != nil {
			t.Fatal(err)
		}
		return Export{Kind: "clip", ID: exportID, CreatedBy: owner, ProjectID: proj, Title: title, FilePath: path}
	}
	projectVideo := func(id pgtype.UUID) string {
		t.Helper()
		var got string
		if err := dbc.QueryRow(ctx, "SELECT COALESCE(youtube_video_id,'') FROM stitch_projects WHERE id=$1", id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	failedEvents := func(id pgtype.UUID) int {
		t.Helper()
		var n int
		if err := dbc.QueryRow(ctx, "SELECT count(*) FROM domain_events WHERE type='youtube.failed' AND data->>'export_id'=$1", id.String()).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	first := newExport(project, "first cut")
	second := newExport(project, "second cut")
	scheduledAt := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second).Format(time.RFC3339)
	blockPut.Store(true)
	done := make(chan error, 1)
	go func() {
		_, e := publish(ctx, q, client, first, "Upload title", "A show discussion", []string{"show"}, "scheduled", scheduledAt, pgtype.UUID{}, "", "", false)
		done <- e
	}()
	select {
	case <-putEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("first project upload did not reach PUT")
	}
	if putCalls.Load() != 1 {
		t.Fatalf("PUT count before the sibling publish: %d", putCalls.Load())
	}
	waiting, waitErr := publish(ctx, q, client, second, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if waitErr != nil || waiting["state"] != StateAlreadyInProgress || waiting["allowed_action"] != ActionWait || waiting["retryable"] != false || waiting["published"] == true {
		t.Fatalf("sibling upload result=%v err=%v", waiting, waitErr)
	}
	if putCalls.Load() != 1 {
		t.Fatalf("sibling publish started a second PUT: %d", putCalls.Load())
	}
	blockPut.Store(false)
	close(releasePut)
	if err := <-done; err != nil {
		t.Fatalf("first project upload: %v", err)
	}
	if putCalls.Load() != 1 {
		t.Fatalf("PUT count after the first upload finished: %d", putCalls.Load())
	}
	if got := projectVideo(project); got != "yt-one" {
		t.Fatalf("project youtube id = %q", got)
	}
	replayed, replayErr := publish(ctx, q, client, second, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if replayErr != nil || replayed["state"] != StateConfirmedOnYouTube || replayed["youtube_video_id"] != "yt-one" || replayed["allowed_action"] != ActionRepairCover || replayed["retryable"] != false || putCalls.Load() != 1 {
		t.Fatalf("confirmed sibling result=%v err=%v puts=%d", replayed, replayErr, putCalls.Load())
	}
	if failedEvents(first.ID) != 0 || failedEvents(second.ID) != 0 {
		t.Fatal("project publish inserted youtube.failed")
	}
	for _, candidate := range []Export{first, second} {
		for _, privacy := range []string{"private", "public", "scheduled", "unlisted"} {
			// Public entry point used by both automation and MCP. A caller's new
			// visibility must neither start another transfer nor erase the schedule.
			got, err := Publish(ctx, dbc, client, candidate, "Upload title", "A show discussion", []string{"show"}, privacy, "", pgtype.UUID{}, "", "", false)
			if err != nil || got["youtube_video_id"] != "yt-one" || got["publish_at"] != scheduledAt || got["privacy"] != "private" || putCalls.Load() != 1 {
				t.Fatalf("repeated %s publish changed confirmed upload: result=%v err=%v puts=%d", privacy, got, err, putCalls.Load())
			}
		}
	}
	var publishedEvents int
	if err := dbc.QueryRow(ctx, "SELECT count(*) FROM domain_events WHERE type='youtube.published' AND data->>'project_id'=$1", project.String()).Scan(&publishedEvents); err != nil || publishedEvents != 1 {
		t.Fatalf("retries emitted extra publication events: count=%d err=%v", publishedEvents, err)
	}
	videoID.Store("yt-explicit-replacement")
	replacement, replacementErr := publish(WithReuploadConfirm(ctx), q, client, first, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if replacementErr != nil || replacement["youtube_video_id"] != "yt-explicit-replacement" || putCalls.Load() != 2 || projectVideo(project) != "yt-explicit-replacement" {
		t.Fatalf("explicit reupload failed: result=%v err=%v puts=%d", replacement, replacementErr, putCalls.Load())
	}

	confirmYouTubeUploadFn = func(context.Context, *db.Queries, Export, string, string) error {
		return fmt.Errorf("lost confirmation")
	}
	videoID.Store("yt-lost")
	crashProject := newProject()
	lost := newExport(crashProject, "lost confirmation")
	lostPuts := putCalls.Load()
	lostResult, lostErr := publish(ctx, q, client, lost, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if lostErr != nil || lostResult["state"] != StateNeedsReconciliation || lostResult["allowed_action"] != ActionStop || lostResult["retryable"] != false || putCalls.Load() != lostPuts+1 {
		t.Fatalf("lost confirmation result=%v err=%v puts=%d", lostResult, lostErr, putCalls.Load())
	}
	lostRow, err := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "clip", ExportID: lost.ID})
	if err != nil || lostRow.Status != "unknown" || lostRow.YoutubeVideoID != "yt-lost" {
		t.Fatalf("lost tracking=%+v err=%v", lostRow, err)
	}
	if projectVideo(crashProject) != "" {
		t.Fatal("lost confirmation wrote the project youtube id")
	}
	again, againErr := publish(ctx, q, client, lost, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if againErr != nil || again["state"] != StateNeedsReconciliation || again["retryable"] != false || putCalls.Load() != lostPuts+1 {
		t.Fatalf("retry after lost confirmation result=%v err=%v puts=%d", again, againErr, putCalls.Load())
	}
	attached, attachErr := AttachConfirmedVideoID(ctx, dbc, owner, crashProject, "yt-lost")
	if attachErr != nil || attached["state"] != StateConfirmedOnYouTube || attached["youtube_video_id"] != "yt-lost" || putCalls.Load() != lostPuts+1 {
		t.Fatalf("attach result=%v err=%v puts=%d", attached, attachErr, putCalls.Load())
	}
	if got := projectVideo(crashProject); got != "yt-lost" {
		t.Fatalf("attached project youtube id = %q", got)
	}
	lostRow, err = q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "clip", ExportID: lost.ID})
	if err != nil || lostRow.Status != "uploaded" || lostRow.YoutubeVideoID != "yt-lost" {
		t.Fatalf("attached tracking=%+v err=%v", lostRow, err)
	}
	afterAttach, afterErr := publish(ctx, q, client, lost, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if afterErr != nil || afterAttach["state"] != StateConfirmedOnYouTube || afterAttach["youtube_video_id"] != "yt-lost" || putCalls.Load() != lostPuts+1 {
		t.Fatalf("publish after attach result=%v err=%v puts=%d", afterAttach, afterErr, putCalls.Load())
	}
	if failedEvents(lost.ID) != 0 {
		t.Fatal("lost confirmation inserted youtube.failed")
	}

	confirmYouTubeUploadFn = confirmYouTubeUpload
	videoID.Store("yt-auth")
	authProject := newProject()
	stuck := newExport(authProject, "authorize once")
	confirmYouTubeUploadFn = func(context.Context, *db.Queries, Export, string, string) error {
		return fmt.Errorf("lost confirmation")
	}
	authPuts := putCalls.Load()
	stuckResult, stuckErr := publish(ctx, q, client, stuck, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if stuckErr != nil || stuckResult["state"] != StateNeedsReconciliation || putCalls.Load() != authPuts+1 {
		t.Fatalf("authorize setup result=%v err=%v puts=%d", stuckResult, stuckErr, putCalls.Load())
	}
	confirmYouTubeUploadFn = confirmYouTubeUpload
	// Recovery still enforces the source show's censor policy.
	recoveryShow := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, "INSERT INTO creators(id,name,export_censor) VALUES($1,'Uncensored recovery fixture',false)", recoveryShow); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, "UPDATE videos SET show_creator_id=$1 WHERE id=(SELECT c.video_id FROM clips c JOIN clip_exports e ON e.clip_id=c.id WHERE e.id=$2)", recoveryShow, stuck.ID); err != nil {
		t.Fatal(err)
	}
	authorized, authErr := AuthorizeOneAttempt(ctx, dbc, client, owner, authProject, "checked YouTube; that video is not there")
	if authErr == nil || !strings.Contains(authErr.Error(), "upload blocked") || putCalls.Load() != authPuts+1 {
		t.Fatalf("recovery without metadata must not upload: result=%v err=%v puts=%d", authorized, authErr, putCalls.Load())
	}
	// Missing packaging does not consume recovery permission. Supply it and retry.
	authorized, authErr = publish(ctx, q, client, stuck, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if authErr != nil || authorized["published"] != true || authorized["youtube_video_id"] != "yt-auth" || putCalls.Load() != authPuts+2 {
		t.Fatalf("authorized upload result=%v err=%v puts=%d", authorized, authErr, putCalls.Load())
	}
	if got := projectVideo(authProject); got != "yt-auth" {
		t.Fatalf("authorized project youtube id = %q", got)
	}
	if _, err = AuthorizeOneAttempt(ctx, dbc, client, owner, authProject, "a second attempt is not allowed"); err == nil || putCalls.Load() != authPuts+2 {
		t.Fatalf("second authorize err=%v puts=%d", err, putCalls.Load())
	}

	videoID.Store("yt-session")
	sessionFail.Store(true)
	failProject := newProject()
	rejected := newExport(failProject, "session failed")
	sessionPuts := putCalls.Load()
	firstFail, firstFailErr := publish(ctx, q, client, rejected, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if firstFailErr == nil || firstFail["state"] != "failed" || firstFail["retryable"] != false || putCalls.Load() != sessionPuts || failedEvents(rejected.ID) != 1 {
		t.Fatalf("first session failure result=%v err=%v events=%d", firstFail, firstFailErr, failedEvents(rejected.ID))
	}
	secondFail, secondFailErr := publish(ctx, q, client, rejected, "Upload title", "A show discussion", []string{"show"}, "private", "", pgtype.UUID{}, "", "", false)
	if secondFailErr == nil || secondFail["retryable"] != false || putCalls.Load() != sessionPuts || failedEvents(rejected.ID) != 1 {
		t.Fatalf("repeat session failure result=%v err=%v events=%d puts=%d", secondFail, secondFailErr, failedEvents(rejected.ID), putCalls.Load())
	}
}

func youtubeTrackingTestDB(t *testing.T, ctx context.Context) (*db.DatabaseConnection, pgtype.UUID, pgtype.UUID) {
	t.Helper()
	adminConfig, err := pgxpool.ParseConfig(youtubeTrackingTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminConfig)
	if err != nil {
		t.Fatal(err)
	}
	schema := "youtube_tracking_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA \""+schema+"\""); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(youtubeTrackingTestDSN)
	if err != nil {
		admin.Close()
		t.Fatal(err)
	}
	var extensionSchemas string
	if err = admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname), ','), '') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&extensionSchemas); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = `"` + schema + `",` + strings.Trim(extensionSchemas, ",") + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		admin.Close()
		t.Fatal(err)
	}
	goose.SetTableName(`"` + schema + `".goose_db_version`)
	dbc := &db.DatabaseConnection{Pool: pool}
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	if err != nil {
		pool.Close()
		_, _ = admin.Exec(ctx, `DROP SCHEMA "`+schema+`" CASCADE`)
		admin.Close()
		t.Fatal(err)
	}
	owner, project := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", owner, owner.String(), owner.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'Upload fixture','[]','[]')", project, owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), `DROP SCHEMA "`+schema+`" CASCADE`)
		admin.Close()
	})
	return dbc, owner, project
}
