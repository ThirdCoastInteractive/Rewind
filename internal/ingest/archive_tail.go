package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/masterguard"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

const archiveTailKey = "_archive_tail"

type archiveTailResult struct {
	State     string  `json:"state"`
	Reason    string  `json:"reason,omitempty"`
	Duration  float64 `json:"duration,omitempty"`
	Prefix    float64 `json:"prefix,omitempty"`
	Fragments int     `json:"fragments,omitempty"`
	Bytes     int64   `json:"bytes,omitempty"`
	Digest    string  `json:"digest"`
	Expected  string  `json:"expected"`
	Attempts  int     `json:"attempts"`
	After     string  `json:"after,omitempty"`
}

// The asset catchup session already owns the process-wide advisory lock.
// One independent lane prevents long repairs holding up thumbnails and captions.
func runArchiveTailLoop(ctx context.Context, dbc *db.DatabaseConnection) {
	if _, err := os.Stat("/opt/ytdlp/archive_tail.py"); err != nil {
		return
	}
	q := dbc.Queries(ctx)
	for ctx.Err() == nil {
		delay := 8 * time.Minute
		row, err := q.NextArchiveTail(ctx)
		if err == nil {
			runArchiveTail(ctx, dbc, row)
			delay = time.Minute
		} else if !errors.Is(err, pgx.ErrNoRows) {
			slog.WarnContext(ctx, "archive tail candidate lookup", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func nextTailMarker(row *db.NextArchiveTailRow, result archiveTailResult, now time.Time) archiveTailResult {
	var prev archiveTailResult
	b, _ := json.Marshal(row.Previous)
	_ = json.Unmarshal(b, &prev)
	if prev.Digest == row.Digest && prev.Expected == row.Expected {
		result.Attempts = prev.Attempts
	}
	result.Attempts++
	result.Expected = row.Expected
	result.Digest = row.Digest
	if result.State == "retry" {
		if result.Attempts >= 3 {
			result.State = "review"
		} else {
			result.After = now.UTC().Add(time.Duration(result.Attempts) * 30 * time.Minute).Format(time.RFC3339)
		}
	}
	return result
}

func runArchiveTail(parent context.Context, dbc *db.DatabaseConnection, row *db.NextArchiveTailRow) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Hour)
	defer cancel()
	ctx, span := otel.Tracer("rewind/ingest").Start(ctx, "archive.tail.reconcile")
	defer span.End()
	span.SetAttributes(attribute.String("video.id", row.ID.String()))
	conn, err := dbc.Acquire(ctx)
	if err != nil {
		return
	}
	defer conn.Release()
	q := db.New(conn)
	key := advisoryLockID("asset-catchup", row.ID.String())
	if ok, e := q.TryAdvisoryLock(ctx, key); e != nil || !ok {
		return
	}
	defer func() { _, _ = q.AdvisoryUnlock(context.Background(), key) }()
	result, err := checkArchiveTail(ctx, q, row)
	if parent.Err() != nil {
		return
	}
	if err != nil {
		span.RecordError(err)
		result = archiveTailResult{State: "retry", Reason: err.Error()}
	}
	span.SetAttributes(attribute.String("tail.state", result.State), attribute.Int64("tail.bytes", result.Bytes), attribute.Int("tail.fragments", result.Fragments))
	if result.State == "published" {
		slog.InfoContext(ctx, "archive tail published", "video_id", row.ID, "duration", result.Duration, "fragments", result.Fragments, "bytes", result.Bytes)
		EnqueueOpenedVideo(ctx, q, row.ID, row.Path)
		return
	}
	result = nextTailMarker(row, result, time.Now())
	if result.State != "complete" {
		span.SetStatus(codes.Error, result.Reason)
		slog.WarnContext(ctx, "archive tail not published", "video_id", row.ID, "state", result.State, "reason", result.Reason, "attempts", result.Attempts)
	}
	if err := updateVideoAssetsStatus(parent, q, row.ID.String(), map[string]any{archiveTailKey: result}); err != nil {
		slog.WarnContext(parent, "archive tail receipt", "video_id", row.ID, "error", err)
	}
}

var tailDigest = regexp.MustCompile("^[0-9a-f]{64}$")

func checkArchiveTail(ctx context.Context, q *db.Queries, row *db.NextArchiveTailRow) (archiveTailResult, error) {
	var result archiveTailResult
	id := row.ID.String()
	root := filepath.Clean(downloadsDir())
	if !tailDigest.MatchString(row.Digest) || row.Path != filepath.Join(root, id, id+".video.mp4") {
		return archiveTailResult{State: "review", Reason: "expected canonical replay MP4"}, nil
	}
	original, err := os.Lstat(row.Path)
	if err != nil {
		return result, err
	}
	if !original.Mode().IsRegular() {
		return result, errors.New("expected regular replay file")
	}
	work := filepath.Join(root, ".replay-"+id+"-"+row.Digest)
	if err := os.Mkdir(work, 0700); err != nil && !os.IsExist(err) {
		return result, err
	}
	for _, path := range []string{work, filepath.Dir(row.Path)} {
		fi, err := os.Lstat(path)
		if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return result, errors.New("unsafe replay directory")
		}
	}
	candidate := filepath.Join(work, "candidate.mp4")
	backup := filepath.Join(work, "source.bak")
	journal := filepath.Join(work, "verified.json")
	// If interrupted during publication, finish the database commit only after
	// checking the journal, original backup and exact on-disk candidate digest.
	if data, e := os.ReadFile(journal); e == nil {
		if json.Unmarshal(data, &result) != nil || !tailDigest.MatchString(result.Digest) || result.State != "published" {
			return result, errors.New("invalid replay journal")
		}
		if _, e := os.Lstat(candidate); os.IsNotExist(e) {
			if digest, e := tailFileHash(ctx, backup); e != nil || digest != row.Digest {
				return result, errors.New("cannot verify replay backup")
			}
			candidate = row.Path
		}
	} else {
		if original.Size() != row.Bytes {
			return result, errors.New("archive size changed before inspection")
		}
		out, _, err := runSegmentCompactionCommand(ctx, "/opt/ytdlp/bin/python", "/opt/ytdlp/archive_tail.py", row.Path, work, row.URL, row.Rendition, row.Expected)
		if err != nil || json.Unmarshal(out, &result) != nil {
			return result, errors.New("archive replay inspection failed")
		}
		if result.State != "verified" {
			if result.State == "complete" {
				if result.Fragments > 0 {
					cleanTailWork(work)
				}
				_ = os.Remove(work)
			}
			if result.State != "complete" && result.State != "review" && result.State != "retry" {
				return result, errors.New("unexpected replay state")
			}
			return result, nil
		}
		result = nextTailMarker(row, result, time.Now())
		result.Digest = ""
	}
	fi, e := os.Lstat(candidate)
	if e != nil || !fi.Mode().IsRegular() || fi.Size() <= row.Bytes || result.Duration <= result.Prefix+1 || result.Prefix <= 60 || result.Fragments < 1 || result.Bytes <= 0 {
		return result, errors.New("incomplete replay candidate")
	}
	probe, e := ffmpeg.Probe(ctx, candidate)
	if e != nil || probe == nil || math.Abs(probe.Duration-result.Duration) > .1 || probe.VideoStreams != 1 || probe.AudioStreams != 1 {
		return result, errors.New("invalid replay probe")
	}
	raw, e := json.Marshal(probe.RawJSON)
	if e != nil {
		return result, e
	}
	digest, e := tailFileHash(ctx, candidate)
	if e != nil {
		return result, e
	}
	if result.Digest != "" && result.Digest != digest {
		return result, errors.New("replay candidate changed")
	}
	result.Digest = digest
	result.State = "published"
	marker, e := json.Marshal(result)
	if e != nil {
		return result, e
	}
	unlock := masterguard.Lock(row.Path)
	defer unlock()
	if candidate != row.Path {
		if err := preserveReplay(ctx, row.Path, backup, row.Digest); err != nil {
			return result, fmt.Errorf("preserve replay master: %w", err)
		}
		if err := os.WriteFile(journal+".tmp", marker, 0600); err != nil {
			return result, err
		}
		if err := os.Rename(journal+".tmp", journal); err != nil {
			return result, err
		}
	}
	write, tx, e := q.BeginTransaction(ctx)
	if e != nil {
		return result, e
	}
	defer tx.Rollback(ctx)
	_, e = write.LockArchiveTail(ctx, &db.LockArchiveTailParams{ID: row.ID, URL: row.URL, Path: row.Path, Digest: row.Digest, Bytes: row.Bytes})
	if e != nil {
		return result, fmt.Errorf("replay busy, held or changed: %w", e)
	}
	current, e := os.Lstat(row.Path)
	if e != nil || !os.SameFile(current, original) || !current.ModTime().Equal(original.ModTime()) || current.Size() != original.Size() {
		return result, errors.New("original replay changed during check")
	}
	count, e := write.PublishArchiveTail(ctx, &db.PublishArchiveTailParams{ID: row.ID, Seconds: result.Duration, Digest: digest, Bytes: fi.Size(), Probe: raw, Marker: marker})
	if e != nil || count != 1 {
		return result, errors.New("replay metadata update failed")
	}
	if _, e = write.EnqueueAssetRegenerationJob(ctx, &db.EnqueueAssetRegenerationJobParams{VideoID: row.ID}); e != nil {
		return result, e
	}
	if candidate != row.Path {
		if latest, err := os.Lstat(candidate); err != nil || !os.SameFile(latest, fi) || !latest.ModTime().Equal(fi.ModTime()) || latest.Size() != fi.Size() {
			return result, errors.New("verified candidate changed during publication")
		}
		if e := os.Rename(candidate, row.Path); e != nil {
			return result, e
		}
	}
	if e := tx.Commit(ctx); e != nil {
		return result, e
	}
	cleanTailWork(work)
	return result, nil
}

func preserveReplay(ctx context.Context, source, backup, expected string) error {
	if _, err := os.Lstat(backup); os.IsNotExist(err) {
		if err := os.Link(source, backup); err != nil {
			// Some host shares do not support hard links. Copy and verify in
			// one pass, retaining an existing backup across all retries.
			out, err := os.CreateTemp(filepath.Dir(backup), "backup-*.tmp")
			if err != nil {
				return err
			}
			defer os.Remove(out.Name())
			defer out.Close()
			digest, err := copyTailHash(ctx, source, out)
			if err != nil {
				return err
			}
			if digest != expected {
				return errors.New("source changed during replay repair")
			}
			if err := out.Sync(); err != nil {
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			return os.Rename(out.Name(), backup)
		}
	}
	if digest, err := tailFileHash(ctx, backup); err != nil || digest != expected {
		return errors.New("original replay hash changed")
	}
	return nil
}

func tailFileHash(ctx context.Context, path string) (string, error) {
	return copyTailHash(ctx, path, io.Discard)
}

func copyTailHash(ctx context.Context, path string, dst io.Writer) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 4<<20)
	for {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		n, e := f.Read(buf)
		if _, err := dst.Write(buf[:n]); err != nil {
			return "", err
		}
		h.Write(buf[:n])
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", e
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func cleanTailWork(work string) {
	entries, _ := os.ReadDir(work)
	for _, entry := range entries {
		name := entry.Name()
		if name == "tail.mp4" || name == "overlap.mp4" || name == "candidate.ffconcat" || name == "candidate.audio.ffconcat" || (filepath.Ext(name) == ".ts" && tailDigest.MatchString(name[:len(name)-3])) {
			_ = os.Remove(filepath.Join(work, name))
		}
	}
}
