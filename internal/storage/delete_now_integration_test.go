//go:build integration

package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDeleteNowSourceLeavesGeneratedFilesAndTheRow(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.MkdirAll(filepath.Join(dir, "seek"), 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, video.String()+".video.mp4")
	preview := filepath.Join(dir, video.String()+".preview.mp4")
	seek := filepath.Join(dir, "seek", "seek.json")
	for _, path := range []string{source, preview, seek} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$3,decode('00','hex'))`, user, user.String(), user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,video_path,file_size,thumbnail_path) VALUES($1,$2,$3,'source only',$4,7,$5)`, video, video.String(), user, source, preview); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,0,1,1,$3,'kept')`, uuid.New(), video, user); err != nil {
		t.Fatal(err)
	}
	results, err := DeleteNow(ctx, dbc, DeleteOptions{IDs: []uuid.UUID{video}, Explicit: true, Actor: user.String(), Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Refused || results[0].MetadataDeleted {
		t.Fatalf("result=%+v", results)
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source remains: %v", err)
	}
	for _, path := range []string{preview, seek} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("generated file missing %s: %v", path, err)
		}
	}
	var clips int
	var path *string
	var deleted *time.Time
	if err := dbc.QueryRow(ctx, `SELECT video_path, deleted_at, (SELECT count(*) FROM clips WHERE video_id=$1) FROM videos WHERE id=$1`, video).Scan(&path, &deleted, &clips); err != nil {
		t.Fatal(err)
	}
	if path != nil || deleted != nil || clips != 1 {
		t.Fatalf("path=%v deleted=%v clips=%d", path, deleted, clips)
	}
}

func TestDeleteNowAlsoDeleteGeneratedClearsSourceAndThumbnail(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.MkdirAll(filepath.Join(dir, "seek"), 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, video.String()+".video.mp4")
	preview := filepath.Join(dir, video.String()+".preview.mp4")
	seek := filepath.Join(dir, "seek", "seek.json")
	wave := filepath.Join(dir, video.String()+".waveform.json")
	for _, path := range []string{source, preview, seek, wave} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$3,decode('00','hex'))`, user, user.String(), user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,video_path,file_size,thumbnail_path) VALUES($1,$2,$3,'generated',$4,7,$5)`, video, video.String(), user, source, preview); err != nil {
		t.Fatal(err)
	}
	results, err := DeleteNow(ctx, dbc, DeleteOptions{IDs: []uuid.UUID{video}, DeleteGenerated: true, Explicit: true, Actor: user.String(), Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Refused {
		t.Fatalf("result=%+v", results)
	}
	// The dialog and MCP both offer generated files in addition to the source.
	if results[0].SourceBytesDeleted != 7 || results[0].GeneratedBytesDeleted != 21 || results[0].MetadataDeleted {
		t.Fatalf("unexpected deletion totals: %+v", results[0])
	}
	for _, path := range []string{source, preview, seek, wave} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("selected file remains %s: %v", path, err)
		}
	}
	var thumb, videoPath *string
	if err := dbc.QueryRow(ctx, `SELECT thumbnail_path, video_path FROM videos WHERE id=$1`, video).Scan(&thumb, &videoPath); err != nil {
		t.Fatal(err)
	}
	if thumb != nil || videoPath != nil {
		t.Fatalf("thumbnail_path=%v video_path=%v", thumb, videoPath)
	}
}

func TestDeleteNowMetadataLeavesGeneratedFilesListedAsOrphan(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, video.String()+".video.mp4")
	preview := filepath.Join(dir, video.String()+".preview.mp4")
	for _, path := range []string{source, preview} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$3,decode('00','hex'))`, user, user.String(), user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,video_path,file_size) VALUES($1,$2,$3,'metadata',$4,7)`, video, video.String(), user, source); err != nil {
		t.Fatal(err)
	}
	results, err := DeleteNow(ctx, dbc, DeleteOptions{IDs: []uuid.UUID{video}, DeleteMetadata: true, Explicit: true, Actor: user.String(), Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || !results[0].MetadataDeleted || results[0].Refused {
		t.Fatalf("result=%+v", results)
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source remains: %v", err)
	}
	if _, err := os.Stat(preview); err != nil {
		t.Fatalf("generated file missing: %v", err)
	}
	var count int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM videos WHERE id=$1`, video).Scan(&count); err != nil || count != 0 {
		t.Fatalf("row count=%d err=%v", count, err)
	}
	list, err := ListStoragePage(ctx, dbc, root, StorageListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range list.Rows {
		if row.ID == video.String() && row.Title == "Generated files, no video" {
			found = true
		}
	}
	if !found {
		t.Fatalf("orphan missing: %+v", list.Rows)
	}
}

func TestPreviewMarkedEarlierChecksGeneratedAndMetadata(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.MkdirAll(filepath.Join(dir, "seek"), 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, video.String()+".video.mp4")
	seek := filepath.Join(dir, "seek", "seek.json")
	for _, path := range []string{source, seek} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$3,decode('00','hex'))`, user, user.String(), user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,video_path,file_size,deleted_at,purge_after) VALUES($1,$2,$3,'marked',$4,7,now(),now()+interval '1 day')`, video, video.String(), user, source); err != nil {
		t.Fatal(err)
	}
	preview, err := PreviewDelete(ctx, dbc, []uuid.UUID{video}, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview) != 1 || !preview[0].CheckGenerated || !preview[0].CheckMetadata || !preview[0].MarkedEarlier {
		t.Fatalf("preview=%+v", preview)
	}
	results, err := DeleteNow(ctx, dbc, DeleteOptions{IDs: []uuid.UUID{video}, Explicit: true, Actor: user.String(), Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Refused {
		t.Fatalf("result=%+v", results)
	}
	if _, err := os.Stat(seek); err != nil {
		t.Fatalf("seek removed when generated was not chosen: %v", err)
	}
}
