package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCaptureReceiptMovesBesideCanonicalVideo(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DOWNLOADS_DIR", filepath.Join(root, "downloads"))
	spool := filepath.Join(root, "spool")
	if err := os.MkdirAll(spool, 0o755); err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"version":1,"session_id":"capture"}`)
	if err := os.WriteFile(filepath.Join(spool, "rewind-segment-capture.receipt"), want, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := moveVideoToPermanentStorageWithComparer(context.Background(), "video-id", spool,
		func(context.Context, string, string) (bool, error) { return true, nil }, nil); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(root, "downloads", "video-id", "video-id.segment-capture.json")
	got, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("receipt content=%q want %q", got, want)
	}
}

func TestSegmentCompactionWithoutReceiptIsNoop(t *testing.T) {
	_, found, err := compactPublishedSegmentCache(context.Background(), filepath.Join(t.TempDir(), "missing"), "archive.mp4")
	if err != nil {
		t.Fatalf("missing optional receipt: %v", err)
	}
	if found {
		t.Fatal("missing receipt reported as found")
	}
}

func TestSegmentCompactionRequiresCompleteResultAndRetainsReceipt(t *testing.T) {
	receipt := filepath.Join(t.TempDir(), "capture.receipt")
	if err := os.WriteFile(receipt, []byte("receipt"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, found, err := compactPublishedSegmentCacheWithRunner(context.Background(), receipt, "canonical.mp4", func(context.Context, string, string) ([]byte, int, error) {
		return []byte(`{"status":"complete","canonical":{"size":123,"mtime_ns":456,"inode":789,"sha256":"abc"},"compacted":2}`), 0, nil
	})
	if err != nil || !found {
		t.Fatalf("result=%+v found=%v err=%v", result, found, err)
	}
	if result.Canonical.Size != 123 || result.Compacted != 2 {
		t.Fatalf("unexpected completion result: %+v", result)
	}
	if _, err := os.Stat(receipt); err != nil {
		t.Fatalf("completed receipt must remain for canonical rebase: %v", err)
	}
}

func TestSegmentCompactionMapsBusyAndRejectsFalseSuccess(t *testing.T) {
	receipt := filepath.Join(t.TempDir(), "capture.receipt")
	if err := os.WriteFile(receipt, []byte("receipt"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, found, err := compactPublishedSegmentCacheWithRunner(context.Background(), receipt, "canonical.mp4", func(context.Context, string, string) ([]byte, int, error) {
		return []byte("capture lock is busy"), 75, errors.New("exit status 75")
	})
	if !found || !isTemporarySegmentCompaction(err) {
		t.Fatalf("busy outcome: found=%v err=%v", found, err)
	}
	if !strings.Contains(err.Error(), "capture lock is busy") {
		t.Fatalf("busy failure must remain named: %v", err)
	}
	_, _, err = compactPublishedSegmentCacheWithRunner(context.Background(), receipt, "canonical.mp4", func(context.Context, string, string) ([]byte, int, error) {
		return []byte(`{"status":"pending","canonical":{"size":123}}`), 0, nil
	})
	if err == nil || !strings.Contains(err.Error(), "incomplete result") {
		t.Fatalf("exit 0 without complete state must fail: %v", err)
	}
}

func TestSegmentCapturePendingMarkerMergesAndUsesBoundedBackoff(t *testing.T) {
	now := time.Date(2026, 10, 19, 10, 0, 0, 0, time.UTC)
	marker := segmentCaptureStatus(segmentCompactionResult{}, &segmentCompactionError{Temporary: true, Message: "segment capture: active"}, now, "archive.mp4")
	merged := mergeSegmentCaptureStatus(map[string]any{"thumbnail": true}, marker)
	if !segmentCapturePending(merged) || merged["thumbnail"] != true {
		t.Fatalf("pending marker did not preserve asset status: %#v", merged)
	}
	inner := stringAnyMap(merged[segmentCaptureStatusKey])
	if inner["retry_at"] != now.Add(20*time.Second).Format(time.RFC3339Nano) {
		t.Fatalf("unexpected busy retry time: %#v", inner)
	}
}

func TestSegmentCaptureCompletedMarkerSkipsOnlyUnchangedCanonical(t *testing.T) {
	canonical := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(canonical, []byte("canonical"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(canonical)
	if err != nil {
		t.Fatal(err)
	}
	hash := "abc"
	result := segmentCompactionResult{}
	result.Canonical.Size = info.Size()
	result.Canonical.MtimeNS = info.ModTime().UnixNano()
	result.Canonical.SHA256 = hash
	status := mergeSegmentCaptureStatus(nil, segmentCaptureStatus(result, nil, time.Now(), canonical))
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if !segmentCaptureMatchesCanonical(decoded, canonical, &hash) {
		t.Fatal("unchanged canonical should reuse completed receipt result")
	}
	otherHash := "different"
	if segmentCaptureMatchesCanonical(decoded, canonical, &otherHash) {
		t.Fatal("changed canonical hash must re-run compaction")
	}
	if segmentCaptureMatchesCanonical(decoded, canonical+".other", &hash) {
		t.Fatal("changed canonical path must re-run compaction")
	}
	marker := existingSegmentCaptureMarker(decoded)
	canonicalMarker := stringAnyMap(marker["canonical"])
	if canonicalMarker["mtime_ns"] != fmt.Sprint(info.ModTime().UnixNano()) {
		t.Fatalf("nanosecond timestamp must survive JSON decode as text: %#v", canonicalMarker)
	}
}

func TestSegmentCompactionWorkerSlotIsSingleAndReleases(t *testing.T) {
	if !tryStartSegmentCompactionWorker("first") {
		t.Fatal("expected first compaction to claim the slot")
	}
	if tryStartSegmentCompactionWorker("first") {
		t.Fatal("same video must not be claimed twice")
	}
	if tryStartSegmentCompactionWorker("second") {
		t.Fatal("second proof must wait for the bounded single worker")
	}
	finishSegmentCompactionWorker("first")
	if !tryStartSegmentCompactionWorker("second") {
		t.Fatal("released worker slot should accept the next pending video")
	}
	finishSegmentCompactionWorker("second")
}

func TestMissingSegmentCacheStopsWithoutRetry(t *testing.T) {
	receipt := filepath.Join(t.TempDir(), "capture.receipt")
	if err := os.WriteFile(receipt, []byte("receipt"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, found, err := compactPublishedSegmentCacheWithRunner(context.Background(), receipt, "canonical.mp4", func(context.Context, string, string) ([]byte, int, error) {
		return []byte("local-range-error: capture cache directory is missing: /spool/segments/gone"), 1, errors.New("exit status 1")
	})
	if !found || !isTerminalSegmentCompaction(err) {
		t.Fatalf("missing cache: found=%v err=%v", found, err)
	}
	now := time.Date(2026, 11, 3, 13, 10, 0, 0, time.UTC)
	marker := segmentCaptureStatus(segmentCompactionResult{}, err, now, "canonical.mp4")
	if marker["state"] != "error" || marker["reason"] != "cache_missing" || marker["retry_at"] != nil {
		t.Fatalf("terminal marker: %#v", marker)
	}
	if segmentCaptureRetryDue(map[string]any{segmentCaptureStatusKey: marker}, now.Add(24*time.Hour)) {
		t.Fatal("missing cache must not be queued again")
	}
}

func TestWorkerBusyMarkerDefersRetryWithoutConsumingAssetRetry(t *testing.T) {
	now := time.Date(2026, 10, 19, 10, 0, 0, 0, time.UTC)
	status := map[string]any{segmentCaptureStatusKey: segmentCaptureWorkerBusyStatus(now, "video.mp4")}
	if segmentCaptureRetryDue(status, now.Add(29*time.Second)) {
		t.Fatal("worker-busy marker should not be claimed before its retry time")
	}
	if !segmentCaptureRetryDue(status, now.Add(31*time.Second)) {
		t.Fatal("worker-busy marker should become eligible after bounded backoff")
	}
}
