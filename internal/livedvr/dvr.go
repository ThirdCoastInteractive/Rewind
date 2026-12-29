// Package livedvr publishes a seekable EVENT playlist and an append-only
// transport stream shared by the browser and the ranged transcription worker.
package livedvr

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
)

type receipt struct {
	Version   int
	State     string
	Output    string `json:"output_name"`
	Session   string `json:"session_id"`
	Rendition string `json:"rendition_id"`
	Cache     string `json:"cache_directory"`
	Count     int    `json:"published_count"`
}

type origin struct{ Sequence, Discontinuity int64 }
type fragment struct {
	Sequence, Discontinuity, Size int64
	Duration                      float64
	SHA256, Status                string
}
type manifest struct {
	Version  int
	Origin   *origin
	Segments map[string]fragment
}

// The cache writer holds its capture lock for the entire broadcast. Read
// its atomic checkpoint plus complete journal records without taking that
// lock. A checkpoint racing this read can only defer an update until next tick.
func readManifest(dir string) (*manifest, error) {
	m := &manifest{Version: 1, Segments: map[string]fragment{}}
	f, err := os.Open(filepath.Join(dir, "manifest.json"))
	if err == nil {
		defer f.Close()
		if err = json.NewDecoder(f).Decode(m); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if m.Version != 1 || m.Segments == nil {
		return nil, errors.New("invalid segment manifest")
	}
	j, err := os.Open(filepath.Join(dir, "manifest.journal"))
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	defer j.Close()
	b := bufio.NewReader(j)
	for {
		line, err := b.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		var event struct {
			Op     string
			Origin *origin
			Entry  fragment
		}
		if err := json.Unmarshal(line, &event); err != nil {
			return nil, err
		}
		switch event.Op {
		case "origin":
			m.Origin = event.Origin
		case "upsert":
			e := event.Entry
			m.Segments[fmt.Sprintf("%d:%d", e.Discontinuity, e.Sequence)] = e
		default:
			return nil, errors.New("unrecognized capture journal entry")
		}
	}
	return m, nil
}

func Name(videoID, jobID string) string { return videoID + ".live-" + jobID + ".ts" }
func IsPreview(videoID, path string) bool {
	name := filepath.Base(path)
	return strings.HasPrefix(name, videoID+".live-") && strings.HasSuffix(name, ".ts")
}

type Publisher struct {
	scope   string
	count   int
	bytes   int64
	through float64
	target  int
	body    strings.Builder
	last    os.FileInfo
}

type Result struct {
	Supported bool
	Through   float64
	Bytes     int64
	Fragments int
}

// The playlist is atomically published after syncing the preview. A matching
// index and unmodified length let a restart sample just the two boundaries.
// Otherwise fall back to checking each fragment and repairing from the spool.
func (p *Publisher) restore(dst string, out *os.File, prev os.FileInfo, m *manifest, count int) {
	index, err := os.Stat(dst + ".m3u8")
	if err != nil || prev.ModTime().After(index.ModTime()) || index.Size() > 64<<20 {
		return
	}
	raw, err := os.ReadFile(dst + ".m3u8")
	if err != nil {
		return
	}
	n := strings.Count(string(raw), "#EXTINF:")
	if n < 2 || n > count {
		return
	}
	var saved Publisher
	for i := 0; i < n; i++ {
		seq := m.Origin.Sequence + int64(i)
		e := m.Segments[fmt.Sprintf("%d:%d", m.Origin.Discontinuity, seq)]
		if e.Sequence != seq || e.Discontinuity != m.Origin.Discontinuity || e.Status != "cached" || e.Size <= 0 || e.Size > 128<<20 || e.Size%188 != 0 || e.Duration <= 0 || e.Duration > 60 {
			return
		}
		if i == 0 || i == n-1 {
			b := make([]byte, e.Size)
			if _, err := out.ReadAt(b, saved.bytes); err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != e.SHA256 {
				return
			}
		}
		saved.record(e)
	}
	if saved.bytes != prev.Size() || !strings.HasSuffix(string(raw), saved.body.String()) {
		return
	}
	p.bytes, p.count, p.through, p.target = saved.bytes, n, saved.through, saved.target
	p.body.WriteString(saved.body.String())
}

func (p *Publisher) record(e fragment) {
	fmt.Fprintf(&p.body, "#EXTINF:%.6f,\n#EXT-X-BYTERANGE:%d@%d\nstream?dvr=1\n", e.Duration, e.Size, p.bytes)
	p.bytes += e.Size
	p.through += e.Duration
	p.target = max(p.target, 6, int(math.Ceil(e.Duration)))
	p.count++
}

// Update publishes only the consecutive fragments acknowledged in the
// spool receipt. All paths are derived locally, never opened from cache JSON.
func (p *Publisher) Update(ctx context.Context, spool, cacheRoot, dst string) (Result, error) {
	var result Result
	raw, err := os.ReadFile(filepath.Join(spool, "rewind-segment-capture.receipt"))
	if os.IsNotExist(err) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	var r receipt
	if err := json.Unmarshal(raw, &r); err != nil {
		return result, err
	}
	closed := r.State == "closed" && (strings.HasSuffix(r.Output, ".mp4") || strings.HasSuffix(r.Output, ".ts"))
	if r.Version != 1 || r.Count <= 0 || (!strings.HasSuffix(r.Output, ".part") && !closed) || filepath.Base(r.Output) != r.Output || r.Session == "" || r.Rendition == "" {
		return result, nil
	}
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(r.Session+"\x00"+r.Rendition)))
	dir := filepath.Join(cacheRoot, scope)
	if cacheRoot == "" || filepath.Clean(r.Cache) != filepath.Clean(dir) {
		return result, errors.New("segment cache scope mismatch")
	}
	if p.scope != "" && p.scope != scope {
		return result, errors.New("changed capture identity")
	}
	if p.count == r.Count && p.last != nil && p.last.Size() == p.bytes {
		return Result{true, p.through, p.bytes, p.count}, nil
	}
	if p.count > r.Count {
		return result, errors.New("capture receipt moved backwards")
	}
	src := filepath.Join(spool, r.Output)
	st, err := os.Lstat(src)
	if err != nil {
		return result, err
	}
	if !st.Mode().IsRegular() {
		return result, errors.New("invalid capture spool")
	}
	in, err := os.Open(src)
	if err != nil {
		return result, err
	}
	defer in.Close()
	var sync [377]byte
	if _, err = io.ReadFull(in, sync[:]); err != nil {
		return result, err
	}
	if sync[0] != 0x47 || sync[188] != 0x47 || sync[376] != 0x47 {
		return result, nil
	}
	result.Supported = true
	m, err := readManifest(dir)
	if err != nil {
		return result, err
	}
	if m.Origin == nil || r.Count > len(m.Segments) {
		return result, errors.New("incomplete capture checkpoint")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return result, err
	}
	prev, err := os.Lstat(dst)
	if err != nil && !os.IsNotExist(err) {
		return result, err
	}
	if prev != nil && (!prev.Mode().IsRegular() || prev.Size() < p.bytes || prev.Size() > st.Size() || (p.last != nil && !os.SameFile(prev, p.last))) {
		return result, errors.New("unexpected live preview file")
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return result, err
	}
	defer out.Close()
	p.scope = scope
	if p.count == 0 && prev != nil {
		p.restore(dst, out, prev, m, r.Count)
	}
	var buf []byte
	// Revalidate a prior preview on restart. On a normal tick only new
	// fragments are read. Overwrite any torn, unpublished suffix in place.
	for p.count < r.Count {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		seq := m.Origin.Sequence + int64(p.count)
		key := fmt.Sprintf("%d:%d", m.Origin.Discontinuity, seq)
		e, ok := m.Segments[key]
		if !ok || e.Sequence != seq || e.Discontinuity != m.Origin.Discontinuity || e.Status != "cached" || e.Duration <= 0 || e.Duration > 60 || e.Size <= 0 || e.Size > 128<<20 || e.Size%188 != 0 || e.Size > st.Size()-p.bytes {
			return result, fmt.Errorf("invalid or missing transport fragment %s", key)
		}
		if cap(buf) < int(e.Size) {
			buf = make([]byte, e.Size)
		}
		buf = buf[:e.Size]
		matches := func(f *os.File) bool {
			if _, err := f.ReadAt(buf, p.bytes); err != nil {
				return false
			}
			sum := sha256.Sum256(buf)
			return buf[0] == 0x47 && hex.EncodeToString(sum[:]) == e.SHA256
		}
		if prev == nil || prev.Size() < p.bytes+e.Size || !matches(out) {
			if !matches(in) {
				return result, fmt.Errorf("spool digest mismatch for fragment %s", key)
			}
			if _, err = out.WriteAt(buf, p.bytes); err != nil {
				return result, err
			}
		}
		p.record(e)
	}
	if err := out.Sync(); err != nil {
		return result, err
	}
	info, err := out.Stat()
	if err != nil {
		return result, err
	}
	if info.Size() != p.bytes {
		return result, errors.New("preview extent differs from checkpoint")
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".dvr-*.tmp")
	if err != nil {
		return result, err
	}
	defer os.Remove(tmp.Name())
	_, err = fmt.Fprintf(tmp, "#EXTM3U\n#EXT-X-VERSION:4\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:0\n%s", p.target, p.body.String())
	closeErr := tmp.Close()
	if err != nil {
		return result, err
	}
	if closeErr != nil {
		return result, closeErr
	}
	if err = os.Rename(tmp.Name(), dst+".m3u8"); err != nil {
		return result, err
	}
	p.last = info
	return Result{true, p.through, p.bytes, p.count}, nil
}
