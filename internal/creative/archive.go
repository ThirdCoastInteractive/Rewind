package creative

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/storage"
)

func init() {
	register("archive_media", "Queue an uploaded or rendered asset for the shared Rewind archive. Pass id and expected_revision. Use status_only=true to check progress, retry=true to requeue the same failed job, or repeat with the current revision to link the resulting video_id for Stitch. Audio gets a black video stream.", true, archiveMedia)
}

// Queue and write the job ID in the same transaction. If the caller loses
// the response, the committed document already knows about the job.
func archiveMedia(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	if s.TenantID != db.OSSTenant() {
		return Result{}, errors.New("local ingest is available in the self-hosted archive only")
	}
	if int64(vnum(a, "expected_revision")) != p.Revision {
		return Result{}, ErrConflict
	}
	i := p.Items[vstr(a, "id")]
	if i.Data == nil || i.Status == "locked" {
		return Result{}, errors.New("choose an unlocked media item")
	}
	if vstr(i.Data, "video_id") != "" {
		return Result{Value: p}, nil
	}
	i.Data = maps.Clone(i.Data)
	q := s.DB.Queries(ctx)
	if id := vstr(i.Data, "archive_job"); id != "" {
		u, e := projectID(id)
		if e != nil {
			return Result{}, e
		}
		job, e := q.GetDownloadJobByID(ctx, u)
		if e != nil || job.ArchivedBy != s.UserID || !strings.HasPrefix(job.URL, "upload://creative/") {
			return Result{}, errors.New("archive job unavailable")
		}
		rows, e := q.ListIngestJobsByDownloadJobIDs(ctx, []pgtype.UUID{u})
		if e != nil || len(rows) == 0 {
			return Result{}, errors.New("ingest unavailable")
		}
		row := rows[0]
		if a["status_only"] == true || !row.VideoID.Valid || string(row.Status) != "succeeded" {
			if row.Status == "failed" && a["retry"] == true && a["status_only"] != true {
				n, err := q.CreativeRetryIngest(ctx, &db.CreativeRetryIngestParams{ID: row.ID, ArchivedBy: s.UserID})
				if err != nil {
					return Result{}, err
				}
				if n > 0 {
					row.Status = "queued"
					row.Progress = nil
				}
			}
			return Result{Value: map[string]any{"status": row.Status, "archive_job": id, "progress": json.RawMessage(row.Progress)}}, nil
		}
		i.Data["video_id"] = row.VideoID.String()
		saved, e := s.Apply(ctx, p.ID, Change{ExpectedRevision: p.Revision, OperationKey: uuid.NewString(), Summary: "Link archive source", Put: []Item{i}})
		return Result{Value: saved}, e
	}
	if a["status_only"] == true {
		return Result{}, errors.New("no archive job")
	}
	if vstr(i.Data, "blob") == "" && vstr(i.Data, "bed_id") == "" {
		return Result{}, errors.New("choose uploaded media or an audio bed")
	}
	path, e := s.Source(ctx, p, i.ID)
	if e != nil {
		return Result{}, e
	}
	info, e := os.Stat(path)
	if e != nil {
		return Result{}, e
	}
	limit := max(16<<20, info.Size()*3)
	release, e := storage.ReserveMedia(ctx, uint64(limit))
	if e != nil {
		return Result{}, e
	}
	var actual uint64
	defer func() { release(actual) }()
	root := os.Getenv("DOWNLOADS_DIR")
	if root == "" {
		root = "/downloads"
	}
	key := uuid.NewString()
	dir := filepath.Join(root, ".upload-spool", key)
	if e = os.MkdirAll(dir, 0755); e != nil {
		return Result{}, e
	}
	file := filepath.Join(dir, key+".mp4")
	meta := filepath.Join(dir, key+".info.json")
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(file)
			os.Remove(meta)
			os.Remove(dir)
		}
	}()
	args := []string{"-nostdin", "-v", "error"}
	audio := strings.HasPrefix(vstr(i.Data, "mime"), "audio/") || i.Data["bed_id"] != nil
	if audio {
		args = append(args, "-f", "lavfi", "-i", "color=c=black:s=320x180:r=10")
	}
	args = append(args, "-protocol_whitelist", "file,pipe", "-format_whitelist", "mov,matroska,webm,wav,mp3,flac,ogg,aac,mp4,m4a,3gp,3g2,mj2", "-i", path)
	if audio {
		args = append(args, "-map", "0:v", "-map", "1:a:0", "-shortest")
	} else {
		args = append(args, "-map", "0:v:0", "-map", "0:a:0?")
	}
	args = append(args, "-c:v", "libx264", "-preset", "veryfast", "-crf", "17", "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "256k", "-fs", fmt.Sprint(limit), file)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if e = exec.CommandContext(ctx, "ffmpeg", args...).Run(); e != nil {
		return Result{}, errors.New("could not prepare this media for the archive")
	}
	out, e := os.Stat(file)
	if e != nil || out.Size() >= limit || out.Size() < 512 {
		return Result{}, errors.New("archive conversion failed or exceeded its storage reservation")
	}
	url := "upload://creative/" + key
	raw, _ := json.Marshal(map[string]string{"id": key, "title": i.Name, "extractor": "local_upload", "webpage_url": url, "original_url": url, "upload_date": time.Now().Format("20060102")})
	if e = os.WriteFile(meta, raw, 0644); e != nil {
		return Result{}, e
	}
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return Result{}, e
	}
	defer tx.Rollback(ctx)
	s.writer = db.New(tx)
	job, e := s.writer.EnqueueUploadIngestJob(ctx, &db.EnqueueUploadIngestJobParams{URL: url, ArchivedBy: s.UserID, SpoolDir: &dir, InfoJsonPath: &meta})
	if e != nil {
		return Result{}, e
	}
	i.Data["archive_job"] = job.DownloadJobID.String()
	saved, e := s.Apply(ctx, p.ID, Change{ExpectedRevision: p.Revision, OperationKey: uuid.NewString(), Summary: "Queue archive ingest", Put: []Item{i}})
	if e != nil {
		return Result{}, e
	}
	// A transport failure at commit leaves the outcome uncertain. Preserve the spool.
	cleanup = false
	actual = uint64(out.Size())
	if e = tx.Commit(ctx); e != nil {
		return Result{}, e
	}
	return Result{Value: saved}, nil
}
