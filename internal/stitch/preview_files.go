package stitch

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// The short-lived memory cache serves individual editor previews. Keep queued
// results in a private, regenerable disk cache so a worker restart does not
// invalidate another user's in-progress contact sheet.
const queuedPreviewBytes int64 = 512 << 20

var previewDisk sync.Mutex

func previewRoot() string {
	base := strings.TrimSpace(os.Getenv("EXPORTS_DIR"))
	if base == "" {
		base = "/exports"
	}
	return filepath.Join(base, ".editorial-previews")
}

func previewFile(key string) (string, os.FileInfo) {
	u, e := uuid.Parse(key)
	if e != nil || u.String() != key || plugin.LiveIngest() != nil {
		return "", nil
	}
	path := filepath.Join(previewRoot(), key)
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() < 12 || st.Size() > captionPreviewMaxEntry || time.Since(st.ModTime()) >= time.Hour {
		return "", nil
	}
	return path, st
}

func PreviewFileTime(key string) (time.Time, bool) {
	_, st := previewFile(key)
	if st == nil {
		return time.Time{}, false
	}
	return st.ModTime(), true
}
func ReadPreviewFile(key string) ([]byte, string, bool) {
	path, st := previewFile(key)
	if st == nil {
		return nil, "", false
	}
	b, e := os.ReadFile(path)
	if e != nil || int64(len(b)) != st.Size() {
		return nil, "", false
	}
	if string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE" {
		return b, "audio/wav", true
	}
	if string(b[:8]) == "\x89PNG\r\n\x1a\n" {
		return b, "image/png", true
	}
	return nil, "", false
}
func PersistPreview(cacheID string) (string, error) {
	if plugin.LiveIngest() != nil {
		return "", ErrNotFound
	}
	b, ok := GetCaptionFramePreview(cacheID)
	if !ok {
		b, ok = GetAudioPreview(cacheID)
	}
	if !ok {
		return "", errors.New("preview was evicted before being saved")
	}
	previewDisk.Lock()
	defer previewDisk.Unlock()
	dir := previewRoot()
	if e := os.MkdirAll(dir, 0700); e != nil {
		return "", e
	}
	if e := trimPreviewFiles(dir, int64(len(b))); e != nil {
		return "", e
	}
	id := uuid.NewString()
	f, e := os.CreateTemp(dir, ".sample-")
	if e != nil {
		return "", e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	closeErr := f.Close()
	if e != nil {
		return "", e
	}
	if closeErr != nil {
		return "", closeErr
	}
	if e = os.Rename(f.Name(), filepath.Join(dir, id)); e != nil {
		return "", e
	}
	return id, nil
}

func trimPreviewFiles(dir string, pending int64) error {
	rows, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	files := []os.FileInfo{}
	for _, row := range rows {
		st, e := row.Info()
		if e != nil || !st.Mode().IsRegular() {
			continue
		}
		if _, e = uuid.Parse(row.Name()); e != nil && !strings.HasPrefix(row.Name(), ".sample-") {
			continue
		}
		if time.Since(st.ModTime()) >= time.Hour {
			if err := os.Remove(filepath.Join(dir, row.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if strings.HasPrefix(row.Name(), ".sample-") {
			continue
		}
		pending += st.Size()
		files = append(files, st)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
	for _, f := range files {
		if pending <= queuedPreviewBytes {
			break
		}
		if e = os.Remove(filepath.Join(dir, f.Name())); e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		pending -= f.Size()
	}
	return nil
}
