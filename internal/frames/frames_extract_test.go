package frames

import (
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDetailArgsInputSeek(t *testing.T) {
	args := detailArgs("video.mp4", 12.5, 960)
	ss := indexArg(args, "-ss")
	in := indexArg(args, "-i")
	if ss < 0 || in < 0 || ss > in {
		t.Fatalf("-ss must come before -i: %v", args)
	}
	if args[ss+1] != "12.500000000" {
		t.Fatalf("-ss = %s, want the requested timestamp", args[ss+1])
	}
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "select=") {
		t.Fatalf("select filter keeps decoding: %s", joined)
	}
	for _, want := range []string{"-copyts", "-start_at_zero", "-frames:v", "1"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in %s", want, joined)
		}
	}
	if maxParallelFrames != 4 || frameGrabTimeout != 10*time.Second || frameCallTimeout != 30*time.Second {
		t.Fatalf("grab bounds = %d %s %s", maxParallelFrames, frameGrabTimeout, frameCallTimeout)
	}
}

func TestFindProxySkipsPreview(t *testing.T) {
	dir := t.TempDir()
	id := "00000000-0000-0000-0000-000000000001"
	if err := os.MkdirAll(filepath.Join(dir, "streams"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(path string, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, id+".preview.mp4"), "preview")
	write(filepath.Join(dir, "streams", "large.mp4"), "large-stream")
	write(filepath.Join(dir, "streams", "small.mp4"), "sm")
	asset := Asset{ID: id, Directory: dir, File: filepath.Join(dir, id+".video.mp4")}
	got, ok := findProxy(asset)
	if !ok || got != filepath.Join(dir, "streams", "small.mp4") {
		t.Fatalf("stream proxy = %s ok=%v", got, ok)
	}
	write(filepath.Join(dir, id+".proxy.mp4"), "named")
	got, ok = findProxy(asset)
	if !ok || got != filepath.Join(dir, id+".proxy.mp4") {
		t.Fatalf("named proxy = %s ok=%v", got, ok)
	}
}

func TestGetVideoFramesRejectsSeekSpriteWithoutProxy(t *testing.T) {
	dir := t.TempDir()
	id := "00000000-0000-0000-0000-000000000001"
	root := filepath.Join(dir, "seek")
	if err := os.MkdirAll(filepath.Join(root, "levels", "fine"), 0755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"format":"rewind-seek-v1","levels":[{"name":"fine","interval_seconds":1,"thumb_width":160,"thumb_height":90,"vtt_path":"levels/fine/seek.vtt"}]}`
	if err := os.WriteFile(filepath.Join(root, "seek.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	vtt := "WEBVTT\n\n00:00:00.000 --> 00:00:01.000\nseek-000.jpg#xywh=0,0,160,90\n\n00:00:01.000 --> 00:00:02.000\nseek-000.jpg#xywh=160,0,160,90\n"
	if err := os.WriteFile(filepath.Join(root, "levels", "fine", "seek.vtt"), []byte(vtt), 0600); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 320, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 320; x++ {
			img.Set(x, y, color.RGBA{G: 255, A: 255})
		}
	}
	f, err := os.Create(filepath.Join(root, "levels", "fine", "seek-000.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	f.Close()
	master := filepath.Join(dir, id+".video.mp4")
	if err := os.WriteFile(master, []byte("not a video"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := New().GetVideoFrames(context.Background(), Asset{ID: id, Directory: dir, File: master, Duration: 2}, []float64{0, 1, 9}, "detail", 960)
	if err != nil {
		if !strings.Contains(err.Error(), id) {
			t.Fatalf("error %v does not name the video", err)
		}
		return
	}
	if len(got) != 3 || got[2].Error == "" || !strings.Contains(got[2].Error, "outside") {
		t.Fatalf("missing timestamp: %+v", got)
	}
	for _, frame := range got[:2] {
		if frame.Source == "seek_sprite" || len(frame.JPEG) != 0 || frame.Error == "" || !strings.Contains(frame.Error, id) {
			t.Fatalf("seek sprite or unnamed error: %+v", frame)
		}
	}
}

func TestGetVideoFramesMissingTimestamp(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	dir := t.TempDir()
	id := "00000000-0000-0000-0000-000000000001"
	path := filepath.Join(dir, id+".video.mp4")
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10:duration=2", "-c:v", "mpeg4", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	times := []float64{0, 0.25, 0.5, 0.75, 1, 1.25, 1.5, 9}
	got, err := New().GetVideoFrames(context.Background(), Asset{ID: id, Directory: dir, File: path, Duration: 2}, times, "detail", 320)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(times) {
		t.Fatalf("len = %d", len(got))
	}
	images := 0
	for i, frame := range got {
		if i == len(got)-1 {
			if frame.Error == "" || !strings.Contains(frame.Error, "outside") || len(frame.JPEG) != 0 {
				t.Fatalf("missing timestamp: %+v", frame)
			}
			continue
		}
		if frame.Error != "" || len(frame.JPEG) == 0 || frame.Actual == nil {
			t.Fatalf("frame %d: %+v", i, frame)
		}
		if frame.Source != "video_frame" {
			t.Fatalf("frame %d source %s", i, frame.Source)
		}
		images++
	}
	if images != 7 {
		t.Fatalf("images = %d, want 7 plus one error", images)
	}
}

func TestGetVideoFramesPrefersProxy(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	dir := t.TempDir()
	id := "00000000-0000-0000-0000-000000000001"
	master := filepath.Join(dir, id+".video.mp4")
	if err := os.WriteFile(master, []byte("not a video"), 0600); err != nil {
		t.Fatal(err)
	}
	proxy := filepath.Join(dir, id+".proxy.mp4")
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c=blue:s=160x90:r=10:d=1", "-c:v", "mpeg4", proxy)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("proxy fixture: %v %s", err, out)
	}
	got, err := New().GetVideoFrames(context.Background(), Asset{ID: id, Directory: dir, File: master, Duration: 1}, []float64{0}, "detail", 320)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Error != "" || got[0].Source != "proxy" || len(got[0].JPEG) == 0 {
		t.Fatalf("proxy frame: %+v", got)
	}
}

func indexArg(args []string, name string) int {
	for i, arg := range args {
		if arg == name {
			return i
		}
	}
	return -1
}
