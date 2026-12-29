package modeldownloads

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/time/rate"
)

var storageFull = errors.New("insufficient space on the model drive. Free up space and resume")
var invalidFile = errors.New("GGUF integrity check failed. Download again or replace the import file")

func (m *manager) blob(hash string) string    { return filepath.Join(m.dir, "blobs", hash) }
func (m *manager) partial(hash string) string { return filepath.Join(m.dir, "partial", hash+".part") }
func regularSize(name string, n int64) bool {
	st, e := os.Lstat(name)
	return e == nil && st.Mode().IsRegular() && st.Size() == n
}

func checkHeader(r io.Reader) error {
	var header [4]byte
	if _, e := io.ReadFull(r, header[:]); e != nil || !bytes.Equal(header[:], []byte("GGUF")) {
		return invalidFile
	}
	return nil
}

func checksum(ctx context.Context, r io.Reader) (string, error) {
	h := sha256.New()
	if err := checkHeader(io.TeeReader(r, h)); err != nil {
		return "", err
	}
	buf := make([]byte, 1<<20)
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, e := r.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", invalidFile
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func verify(ctx context.Context, file string, artifact File) error {
	if !regularSize(file, artifact.Size) {
		return invalidFile
	}
	r, e := os.Open(file)
	if e != nil {
		return invalidFile
	}
	defer r.Close()
	sum, e := checksum(ctx, r)
	if e != nil {
		return e
	}
	if sum != artifact.Hash {
		return invalidFile
	}
	return nil
}

func (m *manager) transferFile(ctx context.Context, j *transfer, f File, completed int64) error {
	blob, part := m.blob(f.Hash), m.partial(f.Hash)
	j.Status, j.Error, j.CompletedBytes = "verifying", "", completed
	if e := m.update(ctx, j, false); e != nil {
		return e
	}
	if verify(ctx, blob, f) == nil {
		j.CompletedBytes = completed + f.Size
		return m.update(ctx, j, false)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var offset int64
	if st, e := os.Lstat(part); e == nil {
		if !st.Mode().IsRegular() {
			return errors.New("unexpected file at download checkpoint")
		}
		if st.Size() > f.Size {
			if e = os.Remove(part); e != nil {
				return errors.New("could not reset invalid partial file")
			}
		} else {
			offset = st.Size()
		}
	}
	if offset < f.Size {
		if e := m.receive(ctx, j, f, offset, completed); e != nil {
			return e
		}
	}
	j.Status, j.CompletedBytes = "verifying", completed+f.Size
	if e := m.update(ctx, j, true); e != nil {
		return e
	}
	if e := verify(ctx, part, f); e != nil {
		if ctx.Err() == nil {
			_ = os.Remove(part)
		}
		return e
	}
	if e := activateFile(ctx, part, blob); e != nil {
		return errors.New("could not save verified weights. Check permissions on model storage")
	}
	return nil
}

func (m *manager) receive(ctx context.Context, j *transfer, f File, offset, completed int64) error {
	const chunk = 256 << 10
	var input io.ReadCloser
	var watch *time.Timer
	transferCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if j.Request.Import != "" {
		src, e := m.openImport(f.Name)
		if e != nil {
			return e
		}
		if _, e = src.Seek(offset, io.SeekStart); e != nil {
			src.Close()
			return errors.New("could not resume import")
		}
		input = src
	} else {
		if !validPath(j.Repo) || strings.Count(j.Repo, "/") != 1 || !revision.MatchString(j.Revision) {
			return errors.New("invalid repository or revision")
		}
		resp, e := m.get(transferCtx, "/"+j.Repo+"/resolve/"+j.Revision+"/"+f.Name, offset)
		if e != nil {
			return e
		}
		if resp.StatusCode == 206 {
			want := fmt.Sprintf("bytes %d-%d/%d", offset, f.Size-1, f.Size)
			if resp.Header.Get("Content-Range") != want {
				resp.Body.Close()
				return errors.New("model host returned an invalid resume range")
			}
		} else {
			offset = 0
		}
		if resp.ContentLength >= 0 && resp.ContentLength != f.Size-offset {
			resp.Body.Close()
			return errors.New("model host returned a different file size than expected")
		}
		watch = time.AfterFunc(90*time.Second, cancel)
		defer watch.Stop()
		input = resp.Body
	}
	defer input.Close()
	free, e := m.free()
	if e != nil {
		return e
	}
	if free < f.Size-offset+reserve {
		return storageFull
	}
	out, e := os.OpenFile(m.partial(f.Hash), os.O_CREATE|os.O_WRONLY, 0600)
	if e != nil {
		return errors.New("cannot open model checkpoint")
	}
	defer out.Close()
	if e = out.Truncate(offset); e != nil {
		return errors.New("could not reset model checkpoint")
	}
	if _, e = out.Seek(offset, io.SeekStart); e != nil {
		return errors.New("could not resume model checkpoint")
	}
	j.Status, j.CompletedBytes = "downloading", completed+offset
	if e = m.update(ctx, j, true); e != nil {
		return e
	}
	span := int64(chunk)
	var limiter *rate.Limiter
	if j.Bandwidth > 0 {
		span = min(span, max(1, j.Bandwidth/4))
		limiter = rate.NewLimiter(rate.Limit(j.Bandwidth), int(span))
	}
	buf := make([]byte, int(span))
	lastCheck := offset
	lastProgress := time.Now()
	for offset < f.Size {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if watch != nil {
			watch.Reset(90 * time.Second)
		}
		n, readErr := input.Read(buf[:min(span, f.Size-offset)])
		if n > 0 {
			if limiter != nil {
				if e = limiter.WaitN(ctx, n); e != nil {
					return e
				}
			}
			if offset-lastCheck >= 64<<20 {
				free, e = m.free()
				if e != nil {
					return e
				}
				if free < reserve+int64(n) {
					return storageFull
				}
				lastCheck = offset
			}
			if _, e = out.Write(buf[:n]); e != nil {
				return errors.New("could not write model data. Check disk space and permissions")
			}
			offset += int64(n)
			j.CompletedBytes = completed + offset
			if time.Since(lastProgress) >= 250*time.Millisecond {
				if e = m.update(ctx, j, false); e != nil {
					return e
				}
				lastProgress = time.Now()
			}
		}
		if readErr != nil && offset < f.Size {
			return transientHubError{errors.New("download interrupted. Retrying from the last saved offset")}
		}
	}
	if e = out.Sync(); e != nil {
		return errors.New("could not flush model data to storage")
	}
	return nil
}

// A scanner or a reader on a Windows-backed Docker share can briefly hold
// the old name open. Keep the verified staging file and retry the atomic
// rename. Never unlink the active version to work around a sharing violation.
func activateFile(ctx context.Context, src, dst string) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := os.Rename(src, dst)
		if err == nil || attempt == 6 || errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After((20 * time.Millisecond) << attempt):
		}
	}
}

// installLink gives llama.cpp its conventional adjacent shard names without
// duplicating common Engram and projector files on the model drive.
func (m *manager) installLink(ctx context.Context, dir string, f File) error {
	blob := m.blob(f.Hash)
	dest := filepath.Join(dir, path.Base(f.Name))
	if a, e := os.Stat(blob); e == nil {
		if b, err := os.Stat(dest); err == nil && os.SameFile(a, b) {
			return nil
		}
	}
	tmp := filepath.Join(dir, ".staging-"+uuid.NewString())
	defer os.Remove(tmp)
	if e := os.Link(blob, tmp); e != nil {
		rel, err := filepath.Rel(dir, blob)
		if err != nil || os.Symlink(rel, tmp) != nil {
			// Some network and Windows shares support neither hard nor symbolic links.
			if free, e := m.free(); e != nil || free < f.Size+reserve {
				return storageFull
			}
			src, e := os.Open(blob)
			if e != nil {
				return invalidFile
			}
			defer src.Close()
			dst, e := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				return errors.New("cannot stage model on this filesystem")
			}
			n, e := io.Copy(dst, &cancelReader{ctx, src})
			if e == nil {
				e = dst.Sync()
			}
			if err := dst.Close(); e == nil {
				e = err
			}
			if e != nil || n != f.Size || verify(ctx, tmp, f) != nil {
				return errors.New("failed to stage a verified copy on this filesystem")
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e := activateFile(ctx, tmp, dest); e != nil {
		return errors.New("could not activate model files. Check the model volume")
	}
	return nil
}

type cancelReader struct {
	ctx context.Context
	r   io.Reader
}

func (cr *cancelReader) Read(b []byte) (int, error) {
	if cr.ctx.Err() != nil {
		return 0, cr.ctx.Err()
	}
	return cr.r.Read(b)
}

func (m *manager) activate(ctx context.Context, j *transfer) error {
	if BeforeMutation != nil {
		done, e := BeforeMutation(j.Model)
		if e != nil {
			return e
		}
		defer done()
	}
	d := digest(j.Files)
	dir := filepath.Join(m.dir, "releases", d)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return errors.New("cannot create release directory")
	}
	v := release{Installation: Installation{ID: j.Model, Repo: j.Repo, Quant: j.Quant, Revision: j.Revision, Digest: d, Size: j.TotalBytes, Engram: j.Request.Engram, InstalledAt: time.Now().UTC(), License: j.License}, Files: j.Files, Source: j.Request.Import}
	for _, f := range j.Files {
		if f.Projector {
			v.Vision = true
		}
		if e := m.installLink(ctx, dir, f); e != nil {
			return e
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	versions := []release{v}
	for _, prev := range m.db.Versions[j.Model] {
		if prev.Digest != d {
			versions = append(versions, prev)
		}
	}
	saved := m.find(j.ID)
	oldVersions := m.db.Versions[j.Model]
	m.db.Versions[j.Model] = versions
	j.Status, j.CompletedBytes, j.File, j.UpdatedAt = "complete", j.TotalBytes, "", time.Now().UTC()
	*saved = *j
	if err := m.save(); err != nil {
		m.db.Versions[j.Model] = oldVersions
		saved.Status = "failed"
		return err
	}
	return nil
}

// collect runs only on the sole writer, between transfers. Remove objects
// known to this journal only. Never sweep imports, external files or links
// selected from arbitrary filesystem listings.
func (m *manager) collect() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fault || m.active != "" {
		return
	}
	keep := map[string]bool{}
	partial := map[string]bool{}
	releases := map[string]bool{}
	for _, versions := range m.db.Versions {
		for _, v := range versions {
			releases[v.Digest] = true
			for _, f := range v.Files {
				keep[f.Hash] = true
			}
		}
	}
	for _, j := range m.db.Queue {
		if !slices.Contains([]string{"complete", "cancelled"}, j.Status) {
			for _, f := range j.Files {
				keep[f.Hash] = true
				partial[f.Hash] = true
			}
		}
	}
	for _, j := range m.db.Queue {
		if len(j.Files) == 0 {
			continue
		}
		d := digest(j.Files)
		dir := filepath.Join(m.dir, "releases", d)
		for _, f := range j.Files {
			if !sha.MatchString(f.Hash) || !validPath(f.Name) {
				continue
			}
			if !releases[d] {
				_ = os.Remove(filepath.Join(dir, path.Base(f.Name)))
			}
			if !keep[f.Hash] {
				_ = os.Remove(m.blob(f.Hash))
			}
			if !partial[f.Hash] {
				_ = os.Remove(m.partial(f.Hash))
			}
		}
		if !releases[d] {
			_ = os.Remove(dir)
		}
	}
}
