package mcp

import (
	"context"
	"fmt"
	"net"
	"strings"
	"net/http"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/thumbs"
)

func TestThumbnailSuggestionBodyPartial(t *testing.T) {
	body := thumbnailSuggestionBody(thumbs.SuggestionSet{Partial: true})
	if body["partial"] != true {
		t.Fatalf("body = %#v", body)
	}
	if _, ok := body["face_fallback"]; ok {
		t.Fatalf("face_fallback returned: %#v", body)
	}
	suggestions, ok := body["suggestions"].([]thumbs.Suggestion)
	if !ok || suggestions == nil || len(suggestions) != 0 {
		t.Fatalf("suggestions = %#v", body["suggestions"])
	}
}

func TestSuggestThumbnailFramesFaceServiceDown(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is required")
	}
	asset := suggestionFixture(t, 12)
	segments := []thumbs.ProjectSegment{{
		VideoID: "source", ProjectStartUS: 0, SourceInUS: 0, DurationUS: 12_000_000,
	}}
	assets := suggestionAssets{asset: asset}

	t.Run("closed port", func(t *testing.T) {
		faces := &countingFaceSource{inner: httpFaceSource{url: "http://127.0.0.1:1/predict"}}
		assertFaceModelDown(t, segments, assets, faces)
		if faces.n.Load() > 2 {
			t.Fatalf("closed port was queried %d times", faces.n.Load())
		}
	})
	t.Run("hung listener", func(t *testing.T) {
		faces := &countingFaceSource{inner: httpFaceSource{url: hungFaceURL(t)}}
		assertFaceModelDown(t, segments, assets, faces)
		if faces.n.Load() > 2 {
			t.Fatalf("hung face service was queried %d times", faces.n.Load())
		}
	})
}

func TestSuggestThumbnailFramesBudgetKeepsPartial(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is required")
	}
	asset := suggestionFixture(t, 24)
	if _, err := frames.Loudness(context.Background(), asset); err != nil {
		t.Fatal(err)
	}
	segments := []thumbs.ProjectSegment{{
		VideoID: "source", ProjectStartUS: 0, SourceInUS: 0, DurationUS: 24_000_000,
	}}
	start := time.Now()
	body, err := suggestThumbnailFramesWithin(context.Background(), segments, 4, suggestionAssets{asset: asset}, slowFaces{delay: 1500 * time.Millisecond}, 4*time.Second)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("partial call took %s", elapsed)
	}
	suggestions := body["suggestions"].([]thumbs.Suggestion)
	if body["partial"] != true || len(suggestions) < 1 {
		t.Fatalf("after %s body=%#v", elapsed, body)
	}
}

func assertFaceModelDown(t *testing.T, segments []thumbs.ProjectSegment, assets suggestionAssets, faces thumbs.SuggestionFaceSource) {
	t.Helper()
	start := time.Now()
	body, err := suggestThumbnailFrames(context.Background(), segments, 4, assets, faces)
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "face model is down") {
		t.Fatalf("err = %v body = %#v", err, body)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("suggest_thumbnail_frames took %s with the face service stopped", elapsed)
	}
}

type suggestionAssets struct{ asset frames.Asset }

func (s suggestionAssets) Asset(context.Context, string) (frames.Asset, error) {
	return s.asset, nil
}

type countingFaceSource struct {
	inner thumbs.SuggestionFaceSource
	n     atomic.Int32
}

func (c *countingFaceSource) Faces(ctx context.Context, video string, t float64) ([]poster.Face, error) {
	c.n.Add(1)
	return c.inner.Faces(ctx, video, t)
}

// httpFaceSource mimics the vision client: a long client timeout that only
// returns early when the request context is cancelled.
type httpFaceSource struct{ url string }

func (h httpFaceSource) Faces(ctx context.Context, _ string, _ float64) ([]poster.Face, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 150 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return nil, fmt.Errorf("face service HTTP %d", resp.StatusCode)
}

func hungFaceURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				time.Sleep(30 * time.Second)
				_ = conn.Close()
			}()
		}
	}()
	return "http://" + ln.Addr().String() + "/predict"
}

// slowFaces answers successfully, but slowly enough that several cached-miss
// lookups overrun a short suggestion budget. The delay stays under the per-lookup
// probe so a late answer is not mistaken for a dead detector.
type slowFaces struct{ delay time.Duration }

func (s slowFaces) Faces(ctx context.Context, _ string, _ float64) ([]poster.Face, error) {
	timer := time.NewTimer(s.delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return []poster.Face{{X: 80, Y: 60, W: 360, H: 420}}, nil
	}
}

func suggestionFixture(t *testing.T, seconds int) frames.Asset {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "synthetic.mp4")
	audio := fmt.Sprintf("aevalsrc=0.2*sin(2*PI*440*t)+0.8*sin(2*PI*440*t)*between(t\\,2\\,4)+0.9*sin(2*PI*440*t)*between(t\\,22\\,24):s=8000:d=%d", seconds)
	video := fmt.Sprintf("testsrc2=size=320x180:rate=8:duration=%d", seconds)
	cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", video, "-f", "lavfi", "-i", audio, "-shortest", "-c:v", "mpeg4", "-q:v", "6", "-c:a", "aac", "-movflags", "+faststart", path)
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make fixture: %v: %s", err, raw)
	}
	return frames.Asset{ID: "00000000-0000-4000-8000-0000000000ab", Directory: filepath.Dir(path), File: path, Duration: float64(seconds)}
}
