package db

import (
	"strconv"
	"testing"
	"time"
)

func TestTranscriptCache(t *testing.T) {
	var c transcriptCache
	now := time.Now()
	key := transcriptKey{OSSTenant(), "the:*"}
	c.put(key, "1", []byte("[]"), now)
	if hits, ok := c.get(key, "1", now); !ok || string(hits) != "[]" {
		t.Fatal("empty results should be reusable")
	}
	other := key
	other.tenant.Bytes[0]++
	if _, ok := c.get(other, "1", now); ok {
		t.Fatal("reused another tenant's hits")
	}
	if _, ok := c.get(key, "2", now); ok {
		t.Fatal("served obsolete hits")
	}
	if _, ok := c.get(key, "1", now.Add(transcriptCacheTTL)); ok {
		t.Fatal("served expired hits")
	}
	c.put(other, "1", make([]byte, transcriptCacheMaxBytes+1), now)
	if len(c.entries) != 1 {
		t.Fatal("cached an oversized result")
	}
	for i := 1; i <= transcriptCacheEntries; i++ {
		c.put(transcriptKey{OSSTenant(), strconv.Itoa(i)}, "1", []byte("[]"), now.Add(time.Duration(i)))
	}
	if _, ok := c.entries[key]; ok || len(c.entries) != transcriptCacheEntries {
		t.Fatal("expected eviction of oldest entry")
	}
}
