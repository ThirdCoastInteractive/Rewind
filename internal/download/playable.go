package download

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/masterguard"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

// errShortCapture means the bytes on disk are not worth a remux yet.
var errShortCapture = errors.New("capture is shorter than a playable snapshot")

// remuxSlot keeps two faststart remuxes from reading one growing capture.
type remuxSlot struct {
	busy      bool
	lastPath  string
	lastSize  int64
	lastMod   time.Time
	lastInfo  os.FileInfo
	completed time.Time
	lastRun   time.Duration
}

var growingRemuxSemaphore = make(chan struct{}, 1)

func acquireGrowingRemux(ctx context.Context) error {
	select {
	case growingRemuxSemaphore <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseGrowingRemux() { <-growingRemuxSemaphore }

func (s *remuxSlot) tryStart() bool {
	if s == nil {
		return true
	}
	if s.busy {
		return false
	}
	s.busy = true
	return true
}

func (s *remuxSlot) done() {
	if s != nil {
		s.busy = false
	}
}

func (s *remuxSlot) shouldRun(path string, info os.FileInfo, now time.Time) bool {
	if s == nil || info == nil {
		return true
	}
	if path == s.lastPath && s.lastInfo != nil && os.SameFile(s.lastInfo, info) && info.Size() == s.lastSize && info.ModTime().Equal(s.lastMod) {
		return false
	}
	if !s.completed.IsZero() {
		// Leave room for other disk users, but a long DVR remux must not
		// turn into hours of idle time while the spool keeps growing.
		wait := min(3*time.Minute, max(30*time.Second, s.lastRun))
		if now.Before(s.completed.Add(wait)) {
			return false
		}
	}
	return true
}

func (s *remuxSlot) record(path string, info os.FileInfo, elapsed time.Duration, now time.Time, published bool) {
	if s == nil {
		return
	}
	s.completed, s.lastRun = now, elapsed
	if published {
		s.lastPath, s.lastSize, s.lastMod, s.lastInfo = path, info.Size(), info.ModTime(), info
	}
}

// publishPlayableDuration is the playable_through value for one probe.
// A non-positive duration (moov still at the end, or an unreadable snapshot)
// publishes nothing. This does not write duration_seconds.
func publishPlayableDuration(probed float64) (float64, bool) {
	if probed <= 0 || math.IsNaN(probed) || math.IsInf(probed, 0) {
		return 0, false
	}
	return probed, true
}

// finalDurationSeconds is the integer duration_seconds stored when the file is
// final. Unknown probes return ok false so close does not invent a length.
func finalDurationSeconds(probed float64) (int32, bool) {
	if probed <= 0 || math.IsNaN(probed) || math.IsInf(probed, 0) {
		return 0, false
	}
	rounded := math.Round(probed)
	if rounded > math.MaxInt32 {
		return 0, false
	}
	seconds := int32(rounded)
	if seconds < 1 {
		seconds = 1
	}
	return seconds, true
}

func closeDurationSeconds(probed *float64) *int32 {
	if probed == nil {
		return nil
	}
	seconds, ok := finalDurationSeconds(*probed)
	if !ok {
		return nil
	}
	return &seconds
}

func playableMasterName(videoID string) string {
	return videoID + ".video.mp4"
}

func canonicalMasterPath(videoID string) (string, error) {
	dir, err := plugin.VideoDir(videoID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(dir, playableMasterName(videoID)), nil
}

func mediaExt(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".part" {
		ext = strings.ToLower(filepath.Ext(strings.TrimSuffix(path, ".part")))
	}
	return ext
}

func mpegTSExt(path string) bool {
	switch mediaExt(path) {
	case ".ts", ".mts", ".m2ts":
		return true
	default:
		return false
	}
}

// snapshotLimit is the byte length already on disk. MPEG-TS drops a torn tail
// packet so the copy is something ffprobe can open. The live file is not read
// past this length.
func snapshotLimit(path string, size int64) int64 {
	if size < 0 {
		return 0
	}
	if mpegTSExt(path) {
		return size - size%188
	}
	return size
}

// growingCapturePath is the file yt-dlp is appending. The largest capture wins,
// including a .part file. That path is never stored as videos.video_path.
func growingCapturePath(cands []captureFile) (string, bool) {
	var best *captureFile
	for i := range cands {
		c := &cands[i]
		if best == nil || c.size > best.size {
			best = c
		}
	}
	if best == nil {
		return "", false
	}
	return best.path, true
}

// snapshotCapturedBytes copies the bytes already captured. ffmpeg must not
// read the filehandle the downloader is appending to. The source is left in place.
func snapshotCapturedBytes(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	limit := snapshotLimit(src, st.Size())
	if limit < minPartialBytes {
		return errShortCapture
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	n, copyErr := io.CopyN(out, in, limit)
	closeErr := out.Close()
	if copyErr != nil && !errors.Is(copyErr, io.EOF) {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n < minPartialBytes {
		return errShortCapture
	}
	return nil
}

func snapshotToTemp(src, dir string) (string, error) {
	ext := mediaExt(src)
	if ext == "" || ext == "." {
		ext = ".bin"
	}
	f, err := os.CreateTemp(dir, ".capture-*"+ext)
	if err != nil {
		return "", err
	}
	path := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	if err := snapshotCapturedBytes(src, path); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

func probePlayable(ctx context.Context, path string) (float64, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, liveProbeTimeout)
	defer cancel()
	probe, err := ffmpeg.Probe(probeCtx, path)
	if err != nil || probe == nil {
		return 0, false
	}
	return publishPlayableDuration(probe.Duration)
}

// candidateKeepsArchive accepts a verified candidate unless it is shorter
// than the currently published master. A missing master has no duration to
// preserve; an existing master with an unknown duration fails closed.
func candidateKeepsArchive(existing float64, existingOK bool, candidate float64, candidateOK bool, exists bool) bool {
	if !candidateOK || candidate <= 0 || math.IsNaN(candidate) || math.IsInf(candidate, 0) {
		return false
	}
	if !exists {
		return true
	}
	return existingOK && existing > 0 && !math.IsNaN(existing) && !math.IsInf(existing, 0) && candidate >= existing
}

func remuxFaststart(ctx context.Context, snapshot, dst string) error {
	adts := mpegTSExt(snapshot)
	err := runRemux(ctx, snapshot, dst, adts)
	if err != nil && adts && ctx.Err() == nil {
		return runRemux(ctx, snapshot, dst, false)
	}
	return err
}

func runRemux(ctx context.Context, snapshot, dst string, adts bool) error {
	return ffmpeg.RunArgs(ctx, remuxArgs(snapshot, dst, adts))
}

func remuxArgs(snapshot, dst string, adts bool) []string {
	args := []string{
		"-hide_banner", "-y",
		"-i", snapshot,
		// Captured MPEG-TS can include timed metadata/data streams that MP4
		// cannot mux. Preserve every audio/video stream and drop non-AV data.
		"-map", "0:v?",
		"-map", "0:a?",
		"-c", "copy",
	}
	if adts {
		// AAC in MPEG-TS is ADTS. MP4 copy needs the headers stripped.
		args = append(args, "-bsf:a", "aac_adtstoasc")
	}
	args = append(args,
		"-movflags", "+faststart",
		"-f", "mp4",
		dst,
	)
	return args
}

// A Kick DVR .mp4.part can actually be an append-only MPEG transport
// stream. Read a fixed packet-aligned prefix via a separate, bounded file
// handle. Leave room for the MP4 index up front so FFmpeg doesn't shift the
// entire media payload a second time to move the index to the front.
func transportPrefixArgs(src, dst string, size int64, seconds float64) []string {
	limit := size - size%188
	input := "subfile,,start,0,end," + strconv.FormatInt(limit, 10) + ",,:file:" + src
	// Allow 4 KiB/s for sample sizes, offsets and timing tables, plus
	// fixed headers. Unusual tracks that don't fit use normal faststart.
	reserve := int64(65536 + min(256<<20, math.Ceil(seconds)*4096))
	return []string{
		"-hide_banner", "-y", "-protocol_whitelist", "file,subfile",
		"-f", "mpegts", "-i", input,
		"-map", "0:v?", "-map", "0:a?", "-c", "copy",
		"-moov_size", strconv.FormatInt(reserve, 10), "-f", "mp4", dst,
	}
}

func remuxCapture(ctx context.Context, src string, info os.FileInfo, dst string) error {
	probeCtx, cancel := context.WithTimeout(ctx, liveProbeTimeout)
	probe, err := ffmpeg.Probe(probeCtx, src)
	cancel()
	if err == nil && probe.FormatName == "mpegts" && info.Size() >= minPartialBytes {
		if seconds, ok := publishPlayableDuration(probe.Duration); ok {
			args := transportPrefixArgs(src, dst, info.Size(), seconds)
			if err := ffmpeg.RunArgs(ctx, args); err == nil {
				after, err := os.Stat(src)
				if err != nil {
					return err
				}
				if !os.SameFile(info, after) || after.Size() < info.Size() {
					return errors.New("capture replaced or truncated during remux")
				}
				return nil
			} else if ctx.Err() == nil {
				slog.Warn("bounded transport remux failed, retrying with snapshot", "error", err)
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	snap, err := snapshotToTemp(src, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer os.Remove(snap)
	if _, ok := probePlayable(ctx, snap); !ok {
		return errShortCapture
	}
	return remuxFaststart(ctx, snap, dst)
}

// replaceFile renames tmp onto dest. On Linux the rename replaces dest in one
// step so a reader never opens a half-written MP4. Windows cannot rename over
// an existing file, so the previous master is moved aside first.
func replaceFile(tmp, dest string) error {
	if err := os.Rename(tmp, dest); err == nil {
		return nil
	}
	if _, err := os.Stat(dest); err != nil {
		return os.Rename(tmp, dest)
	}
	backup := dest + ".replacing"
	_ = os.Remove(backup)
	if err := os.Rename(dest, backup); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Rename(backup, dest)
		return err
	}
	_ = os.Remove(backup)
	return nil
}

// publishGrowingCapture remuxes a snapshot of the growing capture into the
// canonical master and records playable_through. The spool file is not deleted.
// ok is false when the probe has no duration or a remux is already running.
func publishGrowingCapture(ctx context.Context, q *db.Queries, job *db.DownloadJob, destDir string, slot *remuxSlot) (float64, bool, error) {
	if ctx.Err() != nil || job == nil {
		return 0, false, ctx.Err()
	}
	if slot != nil && !slot.tryStart() {
		return 0, false, nil
	}
	if slot != nil {
		defer slot.done()
	}

	cands, err := captureCandidates(destDir)
	if err != nil || len(cands) == 0 {
		return 0, false, nil
	}
	src, ok := growingCapturePath(cands)
	if !ok {
		return 0, false, nil
	}
	info, err := os.Stat(src)
	if err != nil {
		return 0, false, err
	}
	if slot != nil && !slot.shouldRun(src, info, time.Now()) {
		return 0, false, nil
	}
	var published bool
	var started time.Time
	if err := acquireGrowingRemux(ctx); err != nil {
		return 0, false, err
	}
	started = time.Now()
	defer func() {
		releaseGrowingRemux()
		if slot != nil {
			slot.record(src, info, time.Since(started), time.Now(), published)
		}
	}()
	videoID, err := liveSliceVideoID(ctx, q, job, destDir)
	if err != nil || videoID == "" {
		return 0, false, err
	}
	master, err := canonicalMasterPath(videoID)
	if err != nil {
		return 0, false, err
	}

	tmp, err := os.CreateTemp(filepath.Dir(master), ".playable-*.tmp")
	if err != nil {
		return 0, false, err
	}
	tmpName := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return 0, false, err
	}
	defer os.Remove(tmpName)

	if err := remuxCapture(ctx, src, info, tmpName); err != nil {
		if errors.Is(err, errShortCapture) {
			return 0, false, nil
		}
		return 0, false, err
	}
	through, ok := probePlayable(ctx, tmpName)
	if !ok {
		return 0, false, nil
	}
	unlockMaster := masterguard.Lock(master)
	defer unlockMaster()
	existingThrough, existingOK := 0.0, false
	_, statErr := os.Stat(master)
	exists := statErr == nil
	if statErr != nil && !os.IsNotExist(statErr) {
		return 0, false, statErr
	}
	if exists {
		existingThrough, existingOK = probePlayable(ctx, master)
	}
	if !candidateKeepsArchive(existingThrough, existingOK, through, true, exists) {
		slog.Warn("skipping shorter or unverifiable playable prefix", "video_id", videoID, "candidate_through", through, "existing_through", existingThrough, "existing_probe_ok", existingOK)
		if existingOK {
			if q != nil && job.VideoID.Valid {
				if err := q.SetVideoPlayable(ctx, &db.SetVideoPlayableParams{
					ID:      job.VideoID,
					Through: existingThrough,
					Path:    master,
				}); err != nil {
					return 0, false, err
				}
			}
			return existingThrough, true, nil
		}
		return existingThrough, false, nil
	}
	if err := replaceFile(tmpName, master); err != nil {
		return 0, false, err
	}
	if q == nil || !job.VideoID.Valid {
		return through, true, nil
	}
	if err := q.OpenVideoIngest(ctx, job.VideoID); err != nil {
		return 0, false, err
	}
	if err := q.SetVideoPlayable(ctx, &db.SetVideoPlayableParams{
		ID:      job.VideoID,
		Through: through,
		Path:    master,
	}); err != nil {
		return 0, false, err
	}
	published = true
	slog.Info("published playable prefix", "video_id", videoID, "through", through, "path", master,
		"capture_bytes", info.Size(), "elapsed", time.Since(started))
	return through, true, nil
}

// closeDownloadIngest probes the finished capture and stores that length.
// It does not write duration_seconds before the probe succeeds.
func closeDownloadIngest(ctx context.Context, q *db.Queries, job *db.DownloadJob, destDir string) error {
	if q == nil || job == nil {
		return nil
	}
	if !job.VideoID.Valid {
		linked, err := q.GetDownloadJobByID(ctx, job.ID)
		if err != nil {
			return err
		}
		if linked == nil || !linked.VideoID.Valid {
			return nil
		}
		job.VideoID = linked.VideoID
	}
	master, err := canonicalMasterPath(uuidString(job.VideoID))
	if err != nil {
		return err
	}
	var seconds *int32
	if _, statErr := os.Stat(master); statErr == nil {
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		probe, probeErr := ffmpeg.Probe(probeCtx, master)
		cancel()
		if probeErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Warn("final playable probe failed; closing with unknown duration", "video_id", job.VideoID.String(), "error", probeErr)
		} else if probe != nil {
			seconds = closeDurationSeconds(&probe.Duration)
			if seconds != nil {
				data, err := json.Marshal(probe.RawJSON)
				if err != nil {
					return err
				}
				if err := q.UpdateVideoProbeData(ctx, &db.UpdateVideoProbeDataParams{ID: job.VideoID, ProbeData: videoinfo.NewProbeInfo(data)}); err != nil {
					return err
				}
			}
		}
	}
	return q.CloseVideoIngest(ctx, &db.CloseVideoIngestParams{
		ID:              job.VideoID,
		DurationSeconds: seconds,
	})
}

func finishOpenDownload(ctx context.Context, q *db.Queries, job *db.DownloadJob, destDir string) {
	if _, _, err := publishGrowingCapture(ctx, q, job, destDir, &remuxSlot{}); err != nil && ctx.Err() == nil {
		slog.Warn("final playable remux", "job_id", uuidString(job.ID), "error", err)
	}
	if err := closeDownloadIngest(ctx, q, job, destDir); err != nil && ctx.Err() == nil {
		slog.Warn("close video ingest", "job_id", uuidString(job.ID), "error", err)
	}
}
