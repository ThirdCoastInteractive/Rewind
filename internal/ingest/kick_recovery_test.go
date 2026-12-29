package ingest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestCanRecoverKickSpool(t *testing.T) {
	t.Setenv("SPOOL_DIR", t.TempDir())
	t.Setenv("DOWNLOADS_DIR", t.TempDir())
	id := pgtype.UUID{Valid: true, Bytes: [16]byte{1}}
	videoID := pgtype.UUID{Valid: true, Bytes: [16]byte{2}}
	spool := filepath.Join(spoolDir(), "downloads", id.String())
	archive := filepath.Join(downloadsDir(), videoID.String())
	for _, dir := range []string{archive, spool} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	through := 12990.0
	master := filepath.Join(archive, videoID.String()+".video.mp4")
	info := filepath.Join(spool, "kick_live.info.json")
	receipt := filepath.Join(spool, "rewind-segment-capture.receipt")
	v := &db.Video{ID: videoID, PlayableThrough: &through, VideoPath: &master}
	job := &db.DownloadJob{ID: id, VideoID: videoID, Kind: "video", Status: db.JobStatusSucceeded, SpoolDir: &spool, InfoJsonPath: &info, URL: "https://kick.com/channel"}
	write(master, "prefix")
	write(filepath.Join(archive, videoID.String()+".info.json"), "{}")
	write(filepath.Join(spool, "kick_live.mp4"), "complete")
	for _, r := range []string{
		`{"version":1,"output_name":"../kick_live.mp4","state":"closed","published_count":10}`,
		`{"version":1,"output_name":"kick_live.mp4","state":"active","published_count":10}`,
		`{"version":1,"output_name":"wrong.mp4","state":"closed","published_count":10}`,
	} {
		write(receipt, r)
		if CanRecoverKickSpool(job, v) {
			t.Fatalf("unsafe receipt accepted: %s", r)
		}
	}
	write(receipt, `{"version":1,"output_name":"kick_live.mp4","state":"closed","published_count":11359}`)
	if !CanRecoverKickSpool(job, v) {
		t.Fatal("missing info sidecar in the original spool hid the retained capture")
	}
	v.IngestOpen = true
	if CanRecoverKickSpool(job, v) {
		t.Fatal("open capture was reused")
	}
	v.IngestOpen = false
	job.Refresh = true
	if CanRecoverKickSpool(job, v) {
		t.Fatal("reused asset job")
	}
	job.Refresh = false
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if CanRecoverKickSpool(job, v) {
		t.Fatal("re-promoted already committed source")
	}
}

func TestRecoverKickTransportStreamAsVerifiedMP4(t *testing.T) {
	for _, tool := range []string{"ffprobe", "ffmpeg"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is unavailable")
		}
	}
	dir := t.TempDir()
	files := kickSpool{master: filepath.Join(dir, "published.mp4"), source: filepath.Join(dir, "kick_live.mp4")}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	fixture := func(path, duration, format string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=blue:s=160x90:r=20", "-f", "lavfi", "-i", "sine=frequency=440", "-t", duration, "-c:v", "libx264", "-c:a", "aac", "-f", format, path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generate %s: %v %s", format, err, out)
		}
	}
	fixture(files.master, "1", "mp4")
	fixture(files.source, "4", "mpegts")
	if err := restoreKickMaster(ctx, files); err != nil {
		t.Fatal(err)
	}
	probe, err := ffmpeg.Probe(ctx, files.master)
	if err != nil || !ffmpeg.IsStreamableMP4(probe) || probe.Duration < 3.95 || probe.AudioStreams != 1 || !mp4HasFaststart(files.master) {
		t.Fatalf("bad published MP4: %#v %v", probe, err)
	}
	if _, err := os.Stat(files.source); err != nil {
		t.Fatalf("lost recovery source: %v", err)
	}
	before, err := os.Stat(files.master)
	if err != nil {
		t.Fatal(err)
	}
	if err := restoreKickMaster(ctx, files); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(files.master)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("repeat recovery replaced verified master")
	}
}
