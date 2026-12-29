package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const segmentCaptureStatusKey = "_segment_capture"

var segmentCompactionWorkers = struct {
	sync.Mutex
	active map[string]bool
	slots  chan struct{}
}{active: make(map[string]bool), slots: make(chan struct{}, 1)}

func tryStartSegmentCompactionWorker(videoID string) bool {
	segmentCompactionWorkers.Lock()
	defer segmentCompactionWorkers.Unlock()
	if segmentCompactionWorkers.active[videoID] {
		return false
	}
	select {
	case segmentCompactionWorkers.slots <- struct{}{}:
		segmentCompactionWorkers.active[videoID] = true
		return true
	default:
		return false
	}
}

func finishSegmentCompactionWorker(videoID string) {
	segmentCompactionWorkers.Lock()
	delete(segmentCompactionWorkers.active, videoID)
	segmentCompactionWorkers.Unlock()
	<-segmentCompactionWorkers.slots
}

type segmentCompactionResult struct {
	Status    string `json:"status"`
	Canonical struct {
		Size    int64  `json:"size"`
		MtimeNS int64  `json:"mtime_ns"`
		Inode   uint64 `json:"inode"`
		SHA256  string `json:"sha256"`
	} `json:"canonical"`
	Compacted int `json:"compacted"`
}

type segmentCompactionError struct {
	Temporary bool
	Terminal  bool
	Reason    string
	Message   string
}

func (e *segmentCompactionError) Error() string { return e.Message }

type segmentCommandRunner func(context.Context, string, string) ([]byte, int, error)

// compactPublishedSegmentCache compacts a capture only after videos.video_path
// is durable. The receipt is retained as the durable replay/rebase record.
func compactPublishedSegmentCache(ctx context.Context, receiptPath, canonicalPath string) (segmentCompactionResult, bool, error) {
	return compactPublishedSegmentCacheWithRunner(ctx, receiptPath, canonicalPath, runSegmentCompaction)
}

func runSegmentCompaction(ctx context.Context, receiptPath, canonicalPath string) ([]byte, int, error) {
	return runSegmentCompactionCommand(ctx, "/opt/ytdlp/bin/python", "-m", "yt_dlp.downloader.local_ranges",
		"--compact-receipt", receiptPath, "--canonical", canonicalPath)
}

const segmentCompactionOutputLimit = 64 << 10

func runSegmentCompactionCommand(ctx context.Context, executable string, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.WaitDelay = 5 * time.Second
	finishTree := configureSegmentCompactionProcessTree(cmd)
	output := &boundedSegmentOutput{limit: segmentCompactionOutputLimit}
	cmd.Stdout = output
	cmd.Stderr = output
	err := cmd.Run()
	treeErr := finishTree()
	if treeErr != nil {
		err = errors.Join(err, treeErr)
	}
	raw := output.Bytes()
	if err == nil {
		return raw, 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return raw, exitErr.ExitCode(), err
	}
	return raw, -1, err
}

type boundedSegmentOutput struct {
	mu    sync.Mutex
	data  []byte
	limit int
}

func (b *boundedSegmentOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.data) < b.limit {
		remaining := b.limit - len(b.data)
		if remaining > len(p) {
			remaining = len(p)
		}
		b.data = append(b.data, p[:remaining]...)
	}
	return len(p), nil
}

func (b *boundedSegmentOutput) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.data...)
}

func compactPublishedSegmentCacheWithRunner(ctx context.Context, receiptPath, canonicalPath string, run segmentCommandRunner) (segmentCompactionResult, bool, error) {
	var result segmentCompactionResult
	if strings.TrimSpace(receiptPath) == "" || strings.TrimSpace(canonicalPath) == "" {
		return result, false, nil
	}
	if _, err := os.Lstat(receiptPath); os.IsNotExist(err) {
		return result, false, nil
	} else if err != nil {
		return result, true, fmt.Errorf("inspect segment capture receipt %s: %w", receiptPath, err)
	}
	output, exitCode, err := run(ctx, receiptPath, canonicalPath)
	if exitCode == 75 {
		return result, true, &segmentCompactionError{Temporary: true, Message: namedSegmentError(output, err, "segment capture is still active")}
	}
	if err != nil || exitCode != 0 {
		message := namedSegmentError(output, err, "segment compaction failed")
		compactionErr := &segmentCompactionError{Message: message}
		if strings.Contains(message, "capture cache directory is missing") {
			compactionErr.Terminal = true
			compactionErr.Reason = "cache_missing"
		}
		return result, true, compactionErr
	}
	if err := json.Unmarshal(output, &result); err != nil {
		return result, true, fmt.Errorf("segment compaction returned invalid completion JSON: %w", err)
	}
	if result.Status != "complete" || result.Canonical.Size <= 0 {
		return result, true, fmt.Errorf("segment compaction returned incomplete result (status %q, canonical size %d)", result.Status, result.Canonical.Size)
	}
	return result, true, nil
}

func namedSegmentError(output []byte, err error, defaultMessage string) string {
	message := strings.TrimSpace(string(output))
	if message == "" && err != nil {
		message = strings.TrimSpace(err.Error())
	}
	if message == "" {
		message = defaultMessage
	}
	if len(message) > 1024 {
		message = message[:1024]
	}
	return "segment capture: " + message
}

func segmentCaptureStatus(result segmentCompactionResult, err error, now time.Time, canonicalPath string) map[string]any {
	status := map[string]any{"updated_at": now.UTC().Format(time.RFC3339Nano)}
	if err == nil {
		status["state"] = "complete"
		status["canonical_path"] = canonicalPath
		status["canonical"] = map[string]any{
			"size": strconv.FormatInt(result.Canonical.Size, 10), "mtime_ns": strconv.FormatInt(result.Canonical.MtimeNS, 10),
			"inode": result.Canonical.Inode, "sha256": result.Canonical.SHA256,
		}
		status["compacted"] = result.Compacted
		return status
	}
	status["error"] = err.Error()
	var compactionErr *segmentCompactionError
	if errors.As(err, &compactionErr) && compactionErr.Terminal {
		status["state"] = "error"
		reason := compactionErr.Reason
		if reason == "" {
			reason = "error"
		}
		status["reason"] = reason
		if canonicalPath != "" {
			status["canonical_path"] = canonicalPath
		}
		return status
	}
	status["state"] = "pending"
	if errors.As(err, &compactionErr) && compactionErr.Temporary {
		status["reason"] = "busy"
		status["retry_at"] = now.Add(20 * time.Second).UTC().Format(time.RFC3339Nano)
	} else {
		status["reason"] = "error"
		status["retry_at"] = now.Add(2 * time.Minute).UTC().Format(time.RFC3339Nano)
	}
	return status
}

func segmentCaptureQueuedStatus(now time.Time, canonicalPath string) map[string]any {
	return map[string]any{
		"state": "pending", "reason": "queued", "canonical_path": canonicalPath,
		"retry_at": now.UTC().Format(time.RFC3339Nano), "updated_at": now.UTC().Format(time.RFC3339Nano),
	}
}

func segmentCaptureWorkingStatus(now time.Time, canonicalPath string) map[string]any {
	retryAt := now.Add(45 * time.Minute)
	return map[string]any{
		"state": "pending", "reason": "working", "canonical_path": canonicalPath,
		"retry_at": retryAt.UTC().Format(time.RFC3339Nano), "updated_at": now.UTC().Format(time.RFC3339Nano),
	}
}

func segmentCaptureWorkerBusyStatus(now time.Time, canonicalPath string) map[string]any {
	retryAt := now.Add(30 * time.Second)
	return map[string]any{
		"state": "pending", "reason": "worker_busy", "canonical_path": canonicalPath,
		"retry_at": retryAt.UTC().Format(time.RFC3339Nano), "updated_at": now.UTC().Format(time.RFC3339Nano),
	}
}

func segmentCaptureRetryDue(status any, now time.Time) bool {
	marker := existingSegmentCaptureMarker(status)
	if marker == nil || marker["state"] != "pending" {
		return false
	}
	retryAt, ok := marker["retry_at"].(string)
	if !ok || strings.TrimSpace(retryAt) == "" {
		return true
	}
	retry, err := time.Parse(time.RFC3339Nano, retryAt)
	return err != nil || !retry.After(now)
}

func segmentCaptureNeedsRebase(status any, canonicalPath string, fileHash *string) bool {
	marker := existingSegmentCaptureMarker(status)
	return marker != nil && marker["state"] == "complete" && !segmentCaptureMatchesCanonical(status, canonicalPath, fileHash)
}

// segmentCaptureMatchesCanonical avoids launching Python for unrelated asset
// jobs when the retained receipt already proves this exact canonical file.
func segmentCaptureMatchesCanonical(status any, canonicalPath string, fileHash *string) bool {
	marker := existingSegmentCaptureMarker(status)
	if marker == nil || marker["state"] != "complete" || fileHash == nil || strings.TrimSpace(*fileHash) == "" {
		return false
	}
	if marker["canonical_path"] != canonicalPath {
		return false
	}
	canonical := stringAnyMap(marker["canonical"])
	if canonical == nil || strings.TrimSpace(fmt.Sprint(canonical["sha256"])) != strings.TrimSpace(*fileHash) {
		return false
	}
	info, err := os.Stat(canonicalPath)
	if err != nil {
		return false
	}
	return int64Value(canonical["size"]) == info.Size() && int64Value(canonical["mtime_ns"]) == info.ModTime().UnixNano()
}

func int64Value(value any) int64 {
	switch v := value.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	default:
		return 0
	}
}

func mergeSegmentCaptureStatus(status any, capture map[string]any) map[string]any {
	merged := assetStatusMap(status)
	out := make(map[string]any, len(merged)+1)
	for key, value := range merged {
		out[key] = value
	}
	if capture != nil {
		out[segmentCaptureStatusKey] = capture
	} else if marker, ok := merged[segmentCaptureStatusKey]; ok {
		out[segmentCaptureStatusKey] = marker
	}
	return out
}

func existingSegmentCaptureMarker(status any) map[string]any {
	return stringAnyMap(assetStatusMap(status)[segmentCaptureStatusKey])
}

func segmentCapturePending(status any) bool {
	root := assetStatusMap(status)
	marker := stringAnyMap(root[segmentCaptureStatusKey])
	return marker != nil && marker["state"] == "pending"
}

func isTemporarySegmentCompaction(err error) bool {
	var compactionErr *segmentCompactionError
	return errors.As(err, &compactionErr) && compactionErr.Temporary
}

func isTerminalSegmentCompaction(err error) bool {
	var compactionErr *segmentCompactionError
	return errors.As(err, &compactionErr) && compactionErr.Terminal
}
