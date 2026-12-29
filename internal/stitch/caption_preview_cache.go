package stitch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/internal/db"
)

const (
	captionPreviewMaxEntry = 32 << 20
	captionPreviewMaxBytes = 64 << 20
	captionPreviewMaxItems = 128
	captionPreviewTTL      = time.Hour
)

type captionFramePreviewEntry struct {
	id        string
	key       string
	png       []byte
	expiresAt time.Time
	usedAt    time.Time
}

type captionFramePreviewCache struct {
	mu      sync.Mutex
	entries map[string]captionFramePreviewEntry
	byKey   map[string]string
	bytes   int
	now     func() time.Time
}

func newCaptionFramePreviewCache(now func() time.Time) *captionFramePreviewCache {
	return &captionFramePreviewCache{entries: make(map[string]captionFramePreviewEntry), byKey: make(map[string]string), now: now}
}

var defaultCaptionFramePreviewCache = newCaptionFramePreviewCache(time.Now)

// CacheCaptionFramePreview stores a bounded, private in-process PNG keyed by
// the immutable render snapshot and requested timestamp. The returned UUID is
// suitable for signing as a frame asset URL. Entries expire after one hour.
func CacheCaptionFramePreview(projectID string, revision int64, snapshot RenderSnapshot, frameTimeUS int64, png []byte) (string, error) {
	return CacheCaptionFramePreviewForViewer("", projectID, revision, snapshot, frameTimeUS, png)
}

// CacheCaptionFramePreviewForViewer stores a preview scoped to the authorized viewer.
func CacheCaptionFramePreviewForViewer(viewerID, projectID string, revision int64, snapshot RenderSnapshot, frameTimeUS int64, png []byte) (string, error) {
	return CacheCaptionFramePreviewForViewerWithFingerprint(viewerID, projectID, "", revision, snapshot, frameTimeUS, png)
}

// CacheCaptionFramePreviewForViewerWithFingerprint caches a preview against its source-file fingerprint.
func CacheCaptionFramePreviewForViewerWithFingerprint(viewerID, projectID, fingerprint string, revision int64, snapshot RenderSnapshot, frameTimeUS int64, png []byte) (string, error) {
	return defaultCaptionFramePreviewCache.put(viewerID, projectID, fingerprint, revision, snapshot, frameTimeUS, png)
}

// CaptionFramePreviewCacheID returns an existing cache ID for the exact immutable render request.
func CaptionFramePreviewCacheID(viewerID, projectID string, revision int64, snapshot RenderSnapshot, frameTimeUS int64) (string, bool) {
	return CaptionFramePreviewCacheIDWithFingerprint(viewerID, projectID, "", revision, snapshot, frameTimeUS)
}

// CaptionFramePreviewCacheIDWithFingerprint looks up a preview for the exact source files and render snapshot.
func CaptionFramePreviewCacheIDWithFingerprint(viewerID, projectID, fingerprint string, revision int64, snapshot RenderSnapshot, frameTimeUS int64) (string, bool) {
	return defaultCaptionFramePreviewCacheCacheID(defaultCaptionFramePreviewCache, viewerID, projectID, fingerprint, revision, snapshot, frameTimeUS)
}

func defaultCaptionFramePreviewCacheCacheID(cache *captionFramePreviewCache, viewerID, projectID, fingerprint string, revision int64, snapshot RenderSnapshot, frameTimeUS int64) (string, bool) {
	key, err := captionFramePreviewKey(viewerID, projectID, fingerprint, revision, snapshot, frameTimeUS)
	if err != nil {
		return "", false
	}
	return cache.idForKey(key)
}

// GetCaptionFramePreview returns a copy of a cached preview PNG by its UUID.
func GetCaptionFramePreview(id string) ([]byte, bool) {
	return defaultCaptionFramePreviewCache.get(id)
}

func (c *captionFramePreviewCache) put(viewerID, projectID, fingerprint string, revision int64, snapshot RenderSnapshot, frameTimeUS int64, png []byte) (string, error) {
	if len(png) == 0 || len(png) > captionPreviewMaxEntry {
		return "", errors.New("caption preview image exceeds cache size limit")
	}
	key, err := captionFramePreviewKey(viewerID, projectID, fingerprint, revision, snapshot, frameTimeUS)
	if err != nil {
		return "", err
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	if id, ok := c.byKey[key]; ok {
		entry := c.entries[id]
		entry.usedAt = now
		entry.expiresAt = now.Add(captionPreviewTTL)
		c.entries[id] = entry
		return id, nil
	}
	id := uuid.NewString()
	entry := captionFramePreviewEntry{id: id, key: key, png: append([]byte(nil), png...), expiresAt: now.Add(captionPreviewTTL), usedAt: now}
	c.entries[id] = entry
	c.byKey[key] = id
	c.bytes += len(entry.png)
	for len(c.entries) > captionPreviewMaxItems || c.bytes > captionPreviewMaxBytes {
		c.evictOldest()
	}
	if _, ok := c.entries[id]; !ok {
		return "", errors.New("caption preview cache is full")
	}
	return id, nil
}

func captionFramePreviewKey(viewerID, projectID, fingerprint string, revision int64, snapshot RenderSnapshot, frameTimeUS int64) (string, error) {
	raw, err := json.Marshal(struct {
		ViewerID    string         `json:"viewer_id"`
		ProjectID   string         `json:"project_id"`
		Fingerprint string         `json:"source_fingerprint"`
		Revision    int64          `json:"revision"`
		FrameTimeUS int64          `json:"frame_time_us"`
		Snapshot    RenderSnapshot `json:"snapshot"`
	}{viewerID, projectID, fingerprint, revision, frameTimeUS, snapshot})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// CaptionFrameSourceFingerprint hashes source metadata so replaced media cannot reuse an old preview.
func CaptionFrameSourceFingerprint(ctx context.Context, dbc *db.DatabaseConnection, snapshot RenderSnapshot) (string, error) {
	videoIDs := map[string]bool{}
	exportIDs := map[string]bool{}
	clipIDs := map[string]bool{}
	for _, segment := range snapshot.Resolved {
		if id := strings.TrimSpace(segment.VideoID); id != "" {
			videoIDs[id] = true
		}
		if id := strings.TrimSpace(segment.ClipID); id != "" {
			clipIDs[id] = true
		}
		if id := strings.TrimSpace(segment.ExportJobID); id != "" {
			exportIDs[id] = true
		}
	}
	ids := make([]string, 0, len(clipIDs))
	for id := range clipIDs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) > 0 {
		rows, err := sqlcQueries(dbc).CaptionPreviewCacheCaptionFrameSourceFingerprintArgs(ctx, ids)
		if err != nil {
			return "", err
		}
		for _, sqlcRow := range rows {
			var id, videoID string
			if err := func() error {
				if sqlcRow == nil {
					return nil
				}
				if err := sqlcAssign(&id, sqlcRow.ID); err != nil {
					return err
				}
				if err := sqlcAssign(&videoID, sqlcRow.VideoID); err != nil {
					return err
				}
				return nil
			}(); err != nil {
				return "", err
			}
			videoIDs[videoID] = true
		}
		if err != nil {
			return "", err
		}
	}
	ids = make([]string, 0, len(videoIDs))
	for id := range videoIDs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	parts := make([]string, 0, len(ids)+len(exportIDs))
	if len(ids) > 0 {
		rows, err := sqlcQueries(dbc).CaptionPreviewCacheCaptionFrameSourceFingerprint2Args(ctx, ids)
		if err != nil {
			return "", err
		}
		for _, sqlcRow := range rows {
			var id, hash, size, updated string
			if err := func() error {
				if sqlcRow == nil {
					return nil
				}
				if err := sqlcAssign(&id, sqlcRow.ID); err != nil {
					return err
				}
				if err := sqlcAssign(&hash, sqlcRow.FileHash); err != nil {
					return err
				}
				if err := sqlcAssign(&size, sqlcRow.Column3); err != nil {
					return err
				}
				if err := sqlcAssign(&updated, sqlcRow.UpdatedAt); err != nil {
					return err
				}
				return nil
			}(); err != nil {
				return "", err
			}
			parts = append(parts, strings.Join([]string{"video", id, hash, size, updated}, ":"))
		}
		if err != nil {
			return "", err
		}
	}
	ids = ids[:0]
	for id := range exportIDs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) > 0 {
		rows, err := sqlcQueries(dbc).CaptionPreviewCacheCaptionFrameSourceFingerprint3Args(ctx, ids)
		if err != nil {
			return "", err
		}
		for _, sqlcRow := range rows {
			var id, path, size, updated string
			if err := func() error {
				if sqlcRow == nil {
					return nil
				}
				if err := sqlcAssign(&id, sqlcRow.ID); err != nil {
					return err
				}
				if err := sqlcAssign(&path, sqlcRow.FilePath); err != nil {
					return err
				}
				if err := sqlcAssign(&size, sqlcRow.Column3); err != nil {
					return err
				}
				if err := sqlcAssign(&updated, sqlcRow.UpdatedAt); err != nil {
					return err
				}
				return nil
			}(); err != nil {
				return "", err
			}
			parts = append(parts, strings.Join([]string{"export", id, path, size, updated}, ":"))
		}
		if err != nil {
			return "", err
		}
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:]), nil
}

func (c *captionFramePreviewCache) idForKey(key string) (string, bool) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	id, ok := c.byKey[key]
	if !ok {
		return "", false
	}
	entry := c.entries[id]
	entry.usedAt = now
	c.entries[id] = entry
	return id, true
}

func (c *captionFramePreviewCache) get(id string) ([]byte, bool) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, false
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	entry, ok := c.entries[id]
	if !ok {
		return nil, false
	}
	entry.usedAt = now
	c.entries[id] = entry
	return append([]byte(nil), entry.png...), true
}

func (c *captionFramePreviewCache) prune(now time.Time) {
	for id, entry := range c.entries {
		if !entry.expiresAt.After(now) {
			c.remove(id)
		}
	}
}

func (c *captionFramePreviewCache) evictOldest() {
	ids := make([]string, 0, len(c.entries))
	for id := range c.entries {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return c.entries[ids[i]].usedAt.Before(c.entries[ids[j]].usedAt) })
	if len(ids) > 0 {
		c.remove(ids[0])
	}
}

func (c *captionFramePreviewCache) remove(id string) {
	entry, ok := c.entries[id]
	if !ok {
		return
	}
	c.bytes -= len(entry.png)
	delete(c.entries, id)
	delete(c.byKey, entry.key)
}
