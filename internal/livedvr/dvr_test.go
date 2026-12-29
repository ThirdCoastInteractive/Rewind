package livedvr

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublisherIncrementalRecovery(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte("show\x00hd"))))
	if err := os.Mkdir(cache, 0755); err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	encode := func(data any) []byte {
		v, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	part := filepath.Join(dir, "show.mp4.part")
	master := filepath.Join(dir, Name("vid", "job"))
	first := bytes.Repeat([]byte{0x47}, 188*5)
	second := bytes.Clone(first)
	second[14] = 9
	both := append(bytes.Clone(first), second...)
	write(part, both)
	r := receipt{Version: 1, Count: 1, Output: filepath.Base(part), Rendition: "hd", Cache: cache, Session: "show", State: "active"}
	save := func() { write(filepath.Join(dir, "rewind-segment-capture.receipt"), encode(r)) }
	save()
	newEntry := func(seq int64, data []byte) fragment {
		return fragment{Sequence: seq, Discontinuity: 3, Size: int64(len(data)), Duration: 4.25, Status: "cached", SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	m := manifest{Version: 1, Origin: &origin{Sequence: 40, Discontinuity: 3}, Segments: map[string]fragment{"3:40": newEntry(40, first)}}
	write(filepath.Join(cache, "manifest.json"), encode(m))
	var p Publisher
	tick := func() (Result, error) { return p.Update(context.Background(), dir, dir, master) }
	result, err := tick()
	if err != nil || result.Through != 4.25 || result.Bytes != int64(len(first)) {
		t.Fatalf("first tick %+v %v", result, err)
	}
	read := func(path string) string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	before := read(master + ".m3u8")
	if !strings.Contains(before, "#EXT-X-BYTERANGE:940@0") || strings.Contains(before, "#EXT-X-ENDLIST") {
		t.Fatal(before)
	}
	r.Count = 2
	save()
	if _, err = tick(); err == nil {
		t.Fatal("published past missing journal entry")
	}
	journal := append(encode(map[string]any{"op": "upsert", "entry": newEntry(41, second)}), '\n', '{')
	write(filepath.Join(cache, "manifest.journal"), journal)
	write(part, append(bytes.Clone(first), first...))
	if _, err = tick(); err == nil || read(master+".m3u8") != before {
		t.Fatal("failed digest replaced published playlist")
	}
	// Altering the already published first fragment cannot affect a suffix update.
	write(part, append(bytes.Clone(second), second...))
	result, err = tick()
	if err != nil || result.Through != 8.5 || read(master) != string(both) || !strings.Contains(read(master+".m3u8"), "#EXT-X-BYTERANGE:940@940") {
		t.Fatalf("append %+v %v", result, err)
	}
	write(part, both)
	write(master, both[:len(first)+7])
	p = Publisher{}
	if _, err = tick(); err != nil || read(master) != string(both) {
		t.Fatalf("restart: %v", err)
	}
	if _, err = tick(); err != nil || read(master) != string(both) {
		t.Fatalf("duplicate: %v", err)
	}
	r.Output, r.State = "show.mp4", "closed"
	write(filepath.Join(dir, r.Output), both)
	save()
	p = Publisher{}
	if final, err := tick(); err != nil || !final.Supported || final.Fragments != 2 || read(master) != string(both) {
		t.Fatalf("closed checkpoint: %+v %v", final, err)
	}
	r.Cache = dir
	save()
	if _, err = tick(); err == nil {
		t.Fatal("foreign cache accepted")
	}
}
