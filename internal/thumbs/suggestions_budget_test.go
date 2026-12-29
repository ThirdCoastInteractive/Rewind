package thumbs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/poster"
)

type suggestionAssetFunc func(context.Context, string) (frames.Asset, error)

func (f suggestionAssetFunc) Asset(ctx context.Context, videoID string) (frames.Asset, error) {
	return f(ctx, videoID)
}

type suggestionFaceFunc func(context.Context, string, float64) ([]poster.Face, error)

func (f suggestionFaceFunc) Faces(ctx context.Context, video string, t float64) ([]poster.Face, error) {
	return f(ctx, video, t)
}

func TestSuggestFrameSetBudgetReturnsPartial(t *testing.T) {
	start := time.Now()
	set, err := SuggestFrameSet(context.Background(), SuggestionRequest{
		Budget: 200 * time.Millisecond,
		Limit:  2,
		Segments: []ProjectSegment{{
			VideoID: "video", ProjectStartUS: 0, SourceInUS: 0, DurationUS: 5_000_000,
		}},
	}, suggestionAssetFunc(func(ctx context.Context, _ string) (frames.Asset, error) {
		<-ctx.Done()
		return frames.Asset{}, ctx.Err()
	}), suggestionFaceFunc(func(ctx context.Context, _ string, _ float64) ([]poster.Face, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !set.Partial {
		t.Fatal("budget expiry was not partial")
	}
	if len(set.Suggestions) != 0 {
		t.Fatalf("scored frames before the budget: %+v", set.Suggestions)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("budget did not stop the call: %s", time.Since(start))
	}
}

func TestSuggestFrameSetParentCancelIsError(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := SuggestFrameSet(parent, SuggestionRequest{
		Budget: time.Second,
		Limit:  1,
		Segments: []ProjectSegment{{
			VideoID: "video", ProjectStartUS: 0, SourceInUS: 0, DurationUS: 1_000_000,
		}},
	}, suggestionAssetFunc(func(context.Context, string) (frames.Asset, error) {
		t.Fatal("asset lookup ran after the caller cancelled")
		return frames.Asset{}, nil
	}), nil)
	if err == nil {
		t.Fatal("cancelled caller returned suggestions")
	}
}

func TestSuggestionFaceMemoCachesBucket(t *testing.T) {
	calls := 0
	memo := newSuggestionFaceMemo(suggestionFaceFunc(func(ctx context.Context, _ string, _ float64) ([]poster.Face, error) {
		calls++
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return []poster.Face{{X: 1, Y: 2, W: 3, H: 4}}, nil
	}))
	if _, err := memo.Faces(context.Background(), "video", 3.2); err != nil {
		t.Fatal(err)
	}
	if _, err := memo.Faces(context.Background(), "video", 3.4); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("same-second lookups = %d, want 1", calls)
	}
	if _, err := memo.Faces(context.Background(), "video", 4.2); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("next-second lookups = %d, want 2", calls)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := memo.Faces(cancelled, "video", 8); err == nil {
		t.Fatal("cancelled lookup cached a success")
	}
	if _, err := memo.Faces(context.Background(), "video", 8); err != nil {
		t.Fatal(err)
	}
	if calls != 4 {
		t.Fatalf("context errors were cached: calls=%d", calls)
	}
}

func TestSuggestionFaceMemoCachesDetectorError(t *testing.T) {
	calls := 0
	memo := newSuggestionFaceMemo(suggestionFaceFunc(func(context.Context, string, float64) ([]poster.Face, error) {
		calls++
		return nil, errors.New("face detection unavailable")
	}))
	if _, err := memo.Faces(context.Background(), "video", 1.1); err == nil {
		t.Fatal("expected detector error")
	}
	if _, err := memo.Faces(context.Background(), "video", 1.2); err == nil {
		t.Fatal("cached lookup missed the detector error")
	}
	if calls != 1 {
		t.Fatalf("error lookups = %d, want 1", calls)
	}
}

func TestFaceModelDownNamesTheOutage(t *testing.T) {
	err := errFaceModelDown(errors.New("connection refused"))
	if err == nil || !strings.Contains(err.Error(), "face model is down") || !strings.Contains(err.Error(), "connection refused") {
		t.Fatal(err)
	}
	if errFaceModelDown(nil) != nil {
		t.Fatal("nil error was wrapped")
	}
}
