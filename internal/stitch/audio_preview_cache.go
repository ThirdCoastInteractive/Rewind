package stitch

import (
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	audioPreviewMaxEntry = 2 << 20
	audioPreviewMaxItems = 16
	audioPreviewTTL      = time.Hour
)

type audioPreviewEntry struct {
	wav       []byte
	expiresAt time.Time
}

type audioPreviewCache struct {
	mu      sync.Mutex
	entries map[string]audioPreviewEntry
	now     func() time.Time
}

func newAudioPreviewCache(now func() time.Time) *audioPreviewCache {
	return &audioPreviewCache{entries: map[string]audioPreviewEntry{}, now: now}
}

var defaultAudioPreviewCache = newAudioPreviewCache(time.Now)

// CacheAudioPreview stores a short mixed WAV and returns the id used in a signed frame URL.
func CacheAudioPreview(wav []byte) (string, error) {
	if len(wav) < 44 || len(wav) > audioPreviewMaxEntry {
		return "", errors.New("audio preview is empty or too large")
	}
	if string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		return "", errors.New("audio preview is not a WAV")
	}
	now := defaultAudioPreviewCache.now()
	id := uuid.NewString()
	defaultAudioPreviewCache.mu.Lock()
	defer defaultAudioPreviewCache.mu.Unlock()
	defaultAudioPreviewCache.prune(now)
	for len(defaultAudioPreviewCache.entries) >= audioPreviewMaxItems {
		defaultAudioPreviewCache.evictOldest()
	}
	defaultAudioPreviewCache.entries[id] = audioPreviewEntry{wav: append([]byte(nil), wav...), expiresAt: now.Add(audioPreviewTTL)}
	return id, nil
}

// GetAudioPreview returns a cached WAV by the id in its signed URL.
func GetAudioPreview(id string) ([]byte, bool) {
	now := defaultAudioPreviewCache.now()
	defaultAudioPreviewCache.mu.Lock()
	defer defaultAudioPreviewCache.mu.Unlock()
	entry, ok := defaultAudioPreviewCache.entries[id]
	if !ok || !entry.expiresAt.After(now) {
		delete(defaultAudioPreviewCache.entries, id)
		return nil, false
	}
	return append([]byte(nil), entry.wav...), true
}

func (c *audioPreviewCache) prune(now time.Time) {
	for id, entry := range c.entries {
		if !entry.expiresAt.After(now) {
			delete(c.entries, id)
		}
	}
}

func (c *audioPreviewCache) evictOldest() {
	var oldest string
	var at time.Time
	for id, entry := range c.entries {
		if oldest == "" || entry.expiresAt.Before(at) {
			oldest = id
			at = entry.expiresAt
		}
	}
	if oldest != "" {
		delete(c.entries, oldest)
	}
}
