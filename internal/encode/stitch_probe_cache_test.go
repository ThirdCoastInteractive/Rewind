package encode

import (
	"context"
	"errors"
	"testing"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestStitchSourceProbeCacheReusesFullResultByPath(t *testing.T) {
	want := &ffmpeg.ProbeResult{Width: 1080, Height: 1920, FPS: 30, AudioStreams: 1}
	calls := 0
	cache := &stitchSourceProbeCache{
		results: make(map[string]*ffmpeg.ProbeResult),
		probe: func(context.Context, string) (*ffmpeg.ProbeResult, error) {
			calls++
			return want, nil
		},
	}
	for i := 0; i < 2; i++ {
		got, err := cache.get(context.Background(), `videos\source.mp4`)
		if err != nil || got != want {
			t.Fatalf("probe %d = %p, %v; want cached result %p", i, got, err, want)
		}
	}
	if calls != 1 {
		t.Fatalf("probe calls = %d, want one", calls)
	}
}

func TestStitchSourceProbeCacheIsScopedToJobContext(t *testing.T) {
	jobContext := withStitchSourceProbeCache(context.Background())
	posterContext, cancel := context.WithCancel(jobContext)
	defer cancel()
	if stitchSourceProbeCacheFor(posterContext) != stitchSourceProbeCacheFor(jobContext) {
		t.Fatal("poster and export contexts do not share the job probe cache")
	}
	otherJob := withStitchSourceProbeCache(context.Background())
	if stitchSourceProbeCacheFor(otherJob) == stitchSourceProbeCacheFor(jobContext) {
		t.Fatal("separate jobs share a source probe cache")
	}
}

func TestStitchSourceProbeCacheDoesNotCacheFailures(t *testing.T) {
	wantErr := errors.New("probe failed")
	calls := 0
	cache := &stitchSourceProbeCache{
		results: make(map[string]*ffmpeg.ProbeResult),
		probe: func(context.Context, string) (*ffmpeg.ProbeResult, error) {
			calls++
			return nil, wantErr
		},
	}
	for i := 0; i < 2; i++ {
		if _, err := cache.get(context.Background(), "source.mp4"); !errors.Is(err, wantErr) {
			t.Fatalf("probe %d error = %v, want original error", i, err)
		}
	}
	if calls != 2 {
		t.Fatalf("failed probe calls = %d, want retry on second access", calls)
	}
}
