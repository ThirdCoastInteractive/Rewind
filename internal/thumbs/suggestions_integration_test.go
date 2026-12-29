package thumbs

import (
	"context"
	"errors"
	"math"
	"os/exec"
	"path/filepath"
	"testing"

	"thirdcoast.systems/rewind/internal/frames"
)

type fixtureAssetSource struct{ asset frames.Asset }

func (s fixtureAssetSource) Asset(_ context.Context, id string) (frames.Asset, error) {
	if id != "source" {
		return frames.Asset{}, errors.New("unknown source")
	}
	return s.asset, nil
}

func TestSuggestFramesUsesCachedRMSNearbyFramesAndProjectSpacing(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is required for the media integration test")
	}
	path := filepath.Join(t.TempDir(), "synthetic.mp4")
	cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=12:duration=45", "-f", "lavfi", "-i", "aevalsrc=0.03*sin(2*PI*440*t)+0.8*sin(2*PI*440*t)*between(t\\,4\\,6)+0.9*sin(2*PI*440*t)*between(t\\,30\\,32):s=8000:d=45", "-shortest", "-c:v", "mpeg4", "-q:v", "4", "-c:a", "aac", "-movflags", "+faststart", path)
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make fixture: %v: %s", err, raw)
	}
	asset := frames.Asset{ID: "00000000-0000-4000-8000-000000000001", Directory: filepath.Dir(path), File: path, Duration: 45}
	first, err := frames.Loudness(context.Background(), asset)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) < 40 {
		t.Fatalf("got %d RMS buckets", len(first))
	}
	original := first[0].RMS
	first[0].RMS = 999
	second, err := frames.Loudness(context.Background(), asset)
	if err != nil {
		t.Fatal(err)
	}
	if second[0].RMS != original {
		t.Fatal("loudness cache returned mutable internal slice")
	}
	request := SuggestionRequest{Limit: 5, Segments: []ProjectSegment{{VideoID: "source", ProjectStartUS: 5_000_000, SourceInUS: 0, DurationUS: 45_000_000}}}
	got, err := SuggestFrames(context.Background(), request, fixtureAssetSource{asset: asset}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 2 {
		t.Fatalf("expected separated loudness moments, got %+v", got)
	}
	for i, item := range got {
		if item.Width <= 0 || item.Height <= 0 || item.FrameRef == "" {
			t.Fatalf("missing shared frame evidence: %+v", item)
		}
		if item.ProjectTimeUS != int64(math.Round((item.SourceTime+5)*1e6)) {
			t.Fatalf("source/project mapping mismatch: %+v", item)
		}
		if i > 0 && math.Abs(float64(got[i-1].ProjectTimeUS-got[i].ProjectTimeUS))/1e6 < 20 {
			t.Fatalf("suggestions closer than 20 project seconds: %+v", got)
		}
	}
	if (got[0].SourceTime < 3 || got[0].SourceTime > 7) && (got[0].SourceTime < 29 || got[0].SourceTime > 33) {
		t.Fatalf("top suggestion missed loud bursts: %+v", got)
	}
}
