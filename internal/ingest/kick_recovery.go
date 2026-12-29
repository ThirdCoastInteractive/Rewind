package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

type kickSpool struct {
	source, receipt, master string
}

// CanRecoverKickSpool checks the saved job, paths and bounded receipt only.
// The worker independently verifies the media before replacing anything.
func CanRecoverKickSpool(job *db.DownloadJob, video *db.Video) bool {
	_, ok := retainedKickSpool(job, video)
	return ok
}

func retainedKickSpool(job *db.DownloadJob, v *db.Video) (kickSpool, bool) {
	var empty kickSpool
	if job == nil || v == nil || !job.ID.Valid || !v.ID.Valid || job.VideoID != v.ID ||
		job.Kind != "video" || job.Refresh || job.Status != db.JobStatusSucceeded || job.FinishPartial ||
		job.SpoolDir == nil || job.InfoJsonPath == nil || v.DeletedAt.Valid || v.IngestOpen ||
		v.VideoPath == nil || v.PlayableThrough == nil || !(*v.PlayableThrough > 0) {
		return empty, false
	}
	u, err := url.Parse(job.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || (!strings.EqualFold(u.Hostname(), "kick.com") && !strings.EqualFold(u.Hostname(), "www.kick.com")) {
		return empty, false
	}
	spoolBase := filepath.Join(spoolDir(), "downloads")
	spool := filepath.Join(spoolBase, job.ID.String())
	archive := filepath.Join(downloadsDir(), v.ID.String())
	master := filepath.Join(archive, v.ID.String()+".video.mp4")
	if *job.SpoolDir != spool || filepath.Dir(*job.InfoJsonPath) != spool || *v.VideoPath != master {
		return empty, false
	}
	for _, dir := range []string{spoolBase, spool, archive} {
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
			return empty, false
		}
	}
	receipt := filepath.Join(spool, "rewind-segment-capture.receipt")
	st, err := os.Lstat(receipt)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 64<<10 {
		return empty, false
	}
	raw, err := os.ReadFile(receipt)
	var r struct {
		Version int    `json:"version"`
		State   string `json:"state"`
		Output  string `json:"output_name"`
		Count   int    `json:"published_count"`
	}
	if err != nil || json.Unmarshal(raw, &r) != nil || r.Version != 1 || r.State != "closed" || r.Count <= 0 {
		return empty, false
	}
	name := strings.TrimSuffix(r.Output, ".part")
	ext := filepath.Ext(name)
	if !filepath.IsLocal(name) || filepath.Base(name) != name || !isVideoExt(strings.ToLower(ext)) ||
		*job.InfoJsonPath != filepath.Join(spool, strings.TrimSuffix(name, ext)+".info.json") {
		return empty, false
	}
	source := filepath.Join(spool, name)
	for _, path := range []string{master, source, filepath.Join(archive, v.ID.String()+".info.json")} {
		if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() || st.Size() <= 0 {
			return empty, false
		}
	}
	return kickSpool{source: source, receipt: receipt, master: master}, true
}

// recoverKickSpool repairs media only. Keep the original video, transcript,
// clips and user metadata, and leave the source until publication is durable.
func recoverKickSpool(ctx context.Context, q *db.Queries, claim *db.DequeueIngestJobRow) (bool, error) {
	job, err := q.GetDownloadJobByID(ctx, claim.DownloadJobID)
	if err != nil {
		return false, err
	}
	v, err := q.GetVideoByIDAndTenant(ctx, &db.GetVideoByIDAndTenantParams{ID: claim.VideoID, TenantID: db.OSSTenant()})
	if err != nil {
		return false, err
	}
	files, ok := retainedKickSpool(job, v)
	if !ok {
		return false, nil
	}
	setIngestStep(ctx, "normalize", ingestDuration(v.DurationSeconds))
	if err := restoreKickMaster(ctx, files); err != nil {
		return true, fmt.Errorf("recover Kick recording: %w", err)
	}
	probe, err := ffmpeg.Probe(ctx, files.master)
	if err != nil {
		return true, err
	}
	if !(probe.Duration > 0 && probe.Duration < math.MaxInt32) {
		return true, errors.New("invalid recovered duration")
	}
	raw, err := json.Marshal(probe.RawJSON)
	if err != nil {
		return true, err
	}
	hash, _, err := computeFileHashAndSize(files.master)
	if err != nil {
		return true, err
	}
	if err := publishIngestMedia(ctx, q, v.ID, files.master, nil, &hash); err != nil {
		return true, err
	}
	n, err := q.UpdateRecoveredVideoPlayback(ctx, &db.UpdateRecoveredVideoPlaybackParams{
		ID: v.ID, ExpectedPath: files.master, ExpectedHash: hash, MeasuredSeconds: probe.Duration,
	})
	if err != nil {
		return true, err
	}
	if n != 1 {
		return true, errors.New("recording changed during recovery")
	}
	if err := q.UpdateVideoProbeData(ctx, &db.UpdateVideoProbeDataParams{ID: v.ID, ProbeData: videoinfo.NewProbeInfo(raw)}); err != nil {
		return true, err
	}
	writeStreamsManifest(ctx, files.master)
	receipt := filepath.Join(filepath.Dir(files.master), v.ID.String()+".segment-capture.json")
	if err := copyFile(files.receipt, receipt); err != nil {
		return true, err
	}
	if err := updateVideoAssetsStatus(ctx, q, v.ID.String(), map[string]any{segmentCaptureStatusKey: segmentCaptureQueuedStatus(time.Now(), files.master)}); err != nil {
		return true, err
	}
	// An unrelated seek job can still be running against the old file.
	// Deduplicate only another all-assets job, as the SQL query does.
	if _, err := q.EnqueuePostIngestAssetsJob(ctx, job.ID); err != nil {
		return true, err
	}
	if err := q.MarkIngestJobSucceeded(ctx, claim.IngestJobID); err != nil {
		return true, err
	}
	// The receipt is now in the archive. Leave the original recording for
	// the normal spool retention period after this successful publication.
	if err := os.Remove(files.receipt); err != nil && !os.IsNotExist(err) {
		slog.Warn("retain source receipt after successful recovery", "video_id", v.ID, "error", err)
	}
	return true, nil
}

func restoreKickMaster(ctx context.Context, files kickSpool) error {
	source, err := ffmpeg.Probe(ctx, files.source)
	if err != nil {
		return err
	}
	if source.VideoStreams == 0 || source.AudioStreams == 0 || !(source.Duration > 0 && source.Duration < math.MaxInt32) {
		return errors.New("retained recording is missing audio, video or duration")
	}
	master, err := ffmpeg.Probe(ctx, files.master)
	if err != nil {
		return err
	}
	// An interrupted retry can have already installed the verified MP4.
	if master.Duration+1 >= source.Duration && master.VideoStreams > 0 && master.AudioStreams >= source.AudioStreams && ffmpeg.IsStreamableMP4(master) {
		return nil
	}
	replaced, err := normalizeReplacementMaster(ctx, files.source, files.master, source, candidateMayReplaceArchive)
	if err != nil {
		return err
	}
	if !replaced {
		return errors.New("could not verify the recovered recording against the published master")
	}
	return nil
}
