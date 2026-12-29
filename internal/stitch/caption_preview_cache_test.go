package stitch

import (
	"testing"
	"time"
)

func TestCaptionFramePreviewCacheKeysAndExpires(t *testing.T) {
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	cache := newCaptionFramePreviewCache(func() time.Time { return now })
	snapshot := RenderSnapshot{}
	id, err := cache.put("viewer-a", "project-a", "source-a", 3, snapshot, 1_000_000, []byte("png"))
	if err != nil {
		t.Fatal(err)
	}
	if cached, ok := cache.idForKey(mustCaptionPreviewKey(t, "viewer-a", "project-a", "source-a", 3, snapshot, 1_000_000)); !ok || cached != id {
		t.Fatalf("expected warm cache lookup to return %q, got %q %v", id, cached, ok)
	}
	same, err := cache.put("viewer-a", "project-a", "source-a", 3, snapshot, 1_000_000, []byte("ignored for same immutable key"))
	if err != nil || same != id {
		t.Fatalf("same snapshot/time should reuse cache entry: %q, %v", same, err)
	}
	if _, ok := cache.get(id); !ok {
		t.Fatal("expected cached PNG")
	}
	if _, err := cache.put("viewer-a", "project-a", "source-a", 3, snapshot, 2_000_000, []byte("png")); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.put("viewer-a", "project-a", "source-a", 4, snapshot, 1_000_000, []byte("png")); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.idForKey(mustCaptionPreviewKey(t, "viewer-b", "project-a", "source-a", 3, snapshot, 1_000_000)); ok {
		t.Fatal("cache entry crossed viewer boundary")
	}
	if _, ok := cache.idForKey(mustCaptionPreviewKey(t, "viewer-a", "project-a", "source-b", 3, snapshot, 1_000_000)); ok {
		t.Fatal("cache entry crossed source fingerprint boundary")
	}
	now = now.Add(captionPreviewTTL)
	if _, ok := cache.get(id); ok {
		t.Fatal("expired signed preview remained available")
	}
}

func TestCaptionFramePreviewCacheCopiesPNGAndBoundsEntry(t *testing.T) {
	cache := newCaptionFramePreviewCache(time.Now)
	snapshot := RenderSnapshot{}
	input := []byte("png")
	id, err := cache.put("viewer-a", "project-a", "", 0, snapshot, 0, input)
	if err != nil {
		t.Fatal(err)
	}
	input[0] = 'x'
	got, ok := cache.get(id)
	if !ok || string(got) != "png" {
		t.Fatalf("cached bytes were not isolated: %q %v", got, ok)
	}
	if _, err := cache.put("viewer-a", "project-a", "", 0, snapshot, 1, make([]byte, captionPreviewMaxEntry+1)); err == nil {
		t.Fatal("accepted oversized PNG")
	}
}

func mustCaptionPreviewKey(t *testing.T, viewer, project, fingerprint string, revision int64, snapshot RenderSnapshot, at int64) string {
	t.Helper()
	key, err := captionFramePreviewKey(viewer, project, fingerprint, revision, snapshot, at)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
