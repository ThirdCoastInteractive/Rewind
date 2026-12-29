package modeldownloads

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type transfer struct {
	Job
	Request Request
	Files   []File
	License string
}
type release struct {
	Installation
	Files  []File
	Source string
}
type receipt struct {
	Hash  string
	JobID string
}
type journal struct {
	Queue    []*transfer
	Versions map[string][]release
	Receipts map[string]receipt
}
type manager struct {
	mu       sync.Mutex
	dir, hub string
	client   *http.Client
	db       journal
	wake     chan struct{}
	active   string
	stop     context.CancelFunc
	fault    bool
}

func openManager(dir string) (*manager, error) {
	m := &manager{dir: dir, hub: "https://huggingface.co", client: newClient(), wake: make(chan struct{}, 1), db: journal{Versions: map[string][]release{}, Receipts: map[string]receipt{}}}
	for _, folder := range []string{"import", "blobs", "releases", "partial"} {
		if e := os.MkdirAll(filepath.Join(dir, folder), 0700); e != nil {
			return nil, e
		}
	}
	raw, e := os.ReadFile(m.journalPath())
	if e == nil {
		if e = json.Unmarshal(raw, &m.db); e != nil {
			return nil, e
		}
		if m.db.Receipts == nil || m.db.Versions == nil {
			return nil, errors.New("invalid download state")
		}
		for _, j := range m.db.Queue {
			if j == nil || !modelID.MatchString(j.Model) {
				return nil, errors.New("invalid queued model")
			}
			if j.Status == "planning" || j.Status == "downloading" || j.Status == "verifying" || j.Status == "retrying" {
				j.Status = "queued"
			}
		}
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	return m, nil
}

func (m *manager) journalPath() string { return filepath.Join(m.dir, "downloads.json") }

func (m *manager) save() error {
	// Never expose a half-written queue to the next worker after a restart.
	f, e := os.CreateTemp(m.dir, ".journal-")
	if e == nil {
		defer os.Remove(f.Name())
		e = json.NewEncoder(f).Encode(m.db)
		if e == nil {
			e = f.Sync()
		}
		if err := f.Close(); e == nil {
			e = err
		}
		if e == nil {
			e = activateFile(context.Background(), f.Name(), m.journalPath())
		}
	}
	if e != nil {
		m.fault = true
		return errors.New("could not persist the model queue. Restore write access and restart the ML worker")
	}
	if dir, err := os.Open(m.dir); err == nil {
		_ = dir.Sync()
		dir.Close()
	}
	return nil
}

func (m *manager) installed() []Installation {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current()
}
func (m *manager) current() []Installation {
	out := []Installation{}
	for _, versions := range m.db.Versions {
		if len(versions) == 0 {
			continue
		}
		v := versions[0]
		if !sha.MatchString(v.Digest) || v.Digest != digest(v.Files) {
			continue
		}
		model := v.Installation
		for _, f := range v.Files {
			if !validPath(f.Name) || !sha.MatchString(f.Hash) {
				model.NeedsRepair = true
				continue
			}
			target := filepath.Join(m.dir, "releases", v.Digest, path.Base(f.Name))
			// Use Stat to support the relative symlinks used on volumes without
			// hard links. Full hashing of multi-GB files belongs in the worker.
			if st, err := os.Stat(target); err != nil || !st.Mode().IsRegular() || st.Size() != f.Size {
				model.NeedsRepair = true
			}
			if f.Projector {
				model.ProjectorPath = target
			} else if model.ModelPath == "" {
				model.ModelPath = target
			}
		}
		if model.ModelPath != "" {
			out = append(out, model)
		}
	}
	slices.SortFunc(out, func(a, b Installation) int { return strings.Compare(a.ID, b.ID) })
	return out
}
func (m *manager) find(id string) *transfer {
	for _, j := range m.db.Queue {
		if j.ID == id {
			return j
		}
	}
	return nil
}

func (m *manager) snapshot(id string) Response {
	resp := Response{Installed: m.current(), Downloads: []Job{}}
	resp.FreeBytes, _ = m.free()
	for _, versions := range m.db.Versions {
		for i, v := range versions {
			if i > 0 {
				resp.History = append(resp.History, v.Installation)
			}
		}
	}
	for i := len(m.db.Queue) - 1; i >= 0; i-- {
		j := m.db.Queue[i].Job
		if j.Status == "paused" || j.Status == "queued" || j.Status == "failed" {
			// Checkpoint bytes can be newer than the last progress update.
			j.CompletedBytes = 0
			for _, f := range m.db.Queue[i].Files {
				if !sha.MatchString(f.Hash) {
					continue
				}
				if regularSize(m.blob(f.Hash), f.Size) {
					j.CompletedBytes += f.Size
				} else if st, err := os.Lstat(m.partial(f.Hash)); err == nil && st.Mode().IsRegular() && st.Size() <= f.Size {
					j.CompletedBytes += st.Size()
				}
			}
		}
		if j.ID == id {
			resp.Download = &j
		}
		if len(resp.Downloads) < 100 || j.Status != "complete" && j.Status != "cancelled" {
			resp.Downloads = append(resp.Downloads, j)
		}
	}
	return resp
}

func (m *manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in Request
	switch r.Method {
	case "GET":
		in.Action = "list"
	case "POST":
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF {
			http.Error(w, "invalid model download request", 400)
			return
		}
	default:
		http.Error(w, "use GET or POST", 405)
		return
	}
	out, e := m.apply(r.Context(), in)
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(out)
}

func (m *manager) apply(ctx context.Context, in Request) (Response, error) {
	if in.Action == "plan" {
		p, e := m.plan(ctx, in)
		return Response{Plan: &p, FreeBytes: p.FreeBytes}, e
	}
	// Never take a runtime lease until the request and replay key are
	// checked. A retry of a previous removal cannot unload a newer model.
	var unlock func()
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fault {
		return Response{}, errors.New("model queue unavailable. Check storage and restart the ML worker")
	}
	if in.Action == "list" {
		return m.snapshot(in.ID), nil
	}
	if strings.TrimSpace(in.OperationKey) == "" || len(in.OperationKey) > 200 {
		return Response{}, errors.New("operation_key required (1–200 characters)")
	}
	raw, _ := json.Marshal(in)
	digest := sha256.Sum256(raw)
	key := sha256.Sum256([]byte(in.OperationKey))
	k := hex.EncodeToString(key[:])
	hash := hex.EncodeToString(digest[:])
	if old, ok := m.db.Receipts[k]; ok {
		if old.Hash != hash {
			return Response{}, errors.New("operation key was already used with different settings")
		}
		return m.snapshot(old.JobID), nil
	}
	if in.Bandwidth < 0 || in.Bandwidth > 1<<40 || in.Priority < -100 || in.Priority > 100 {
		return Response{}, errors.New("bandwidth must be in bytes per second and priority between -100 and 100")
	}
	id := in.ID
	switch in.Action {
	case "install", "import", "repair", "remove", "rollback":
		if !modelID.MatchString(in.Model) {
			return Response{}, errors.New("choose a model with a gguf: identifier")
		}
		if m.pending(in.Model) {
			return Response{}, errors.New("a model operation is already pending")
		}
		versions := m.db.Versions[in.Model]
		switch in.Action {
		case "remove":
			if len(versions) == 0 {
				return Response{}, errors.New("model is not installed")
			}
			// Hooks may inspect the inventory and must run outside mu. Check
			// that nobody changed the installation while acquiring the lease.
			m.mu.Unlock()
			var err error
			if BeforeRemoval != nil {
				err = BeforeRemoval(in.Model)
			}
			if err == nil && BeforeMutation != nil {
				unlock, err = BeforeMutation(in.Model)
			}
			m.mu.Lock()
			if err != nil {
				return Response{}, err
			}
			if old, ok := m.db.Receipts[k]; ok {
				if old.Hash != hash {
					return Response{}, errors.New("operation key was already used with different settings")
				}
				return m.snapshot(old.JobID), nil
			}
			now := m.db.Versions[in.Model]
			if m.fault || len(now) == 0 || now[0].Digest != versions[0].Digest || !now[0].InstalledAt.Equal(versions[0].InstalledAt) || m.pending(in.Model) {
				return Response{}, errors.New("model changed during removal. Refresh the model list and try again")
			}
			delete(m.db.Versions, in.Model)
			for _, j := range m.db.Queue {
				if j.Model == in.Model && j.Status == "failed" {
					j.Status = "cancelled"
				}
			}
		case "rollback", "repair":
			idx := 0
			if in.Action == "rollback" {
				idx = 1
			}
			if in.Revision != "" {
				idx = slices.IndexFunc(versions, func(v release) bool { return v.Revision == in.Revision || v.Digest == in.Revision })
			}
			if idx < 0 || idx >= len(versions) {
				return Response{}, errors.New("requested model revision is not retained")
			}
			v := versions[idx]
			in.Repo, in.Revision, in.Quant, in.Import, in.Engram = v.Repo, v.Revision, v.Quant, v.Source, v.Engram
			if len(v.Files) == 0 {
				return Response{}, errors.New("empty retained revision")
			}
			id = m.enqueue(in, v.Files, v.License)
		case "install", "import":
			if !in.AcceptLicense {
				return Response{}, errors.New("review and accept the model license before installing")
			}
			if in.Action == "import" {
				if !validPath(in.Import) || in.Repo != "" {
					return Response{}, errors.New("select a file or folder relative to the GGUF import directory")
				}
			} else if in.Import != "" || !validPath(in.Repo) || strings.Count(in.Repo, "/") != 1 || !component.MatchString(in.Quant) {
				return Response{}, errors.New("provide a Hugging Face organization/repository and quantization")
			}
			id = m.enqueue(in, nil, "")
		}
	case "pause", "cancel", "resume", "prioritize":
		j := m.find(id)
		if j == nil || in.Model != "" && in.Model != j.Model {
			return Response{}, errors.New("download not found")
		}
		if j.Status == "complete" || j.Status == "cancelled" {
			return Response{}, errors.New("download is already closed")
		}
		switch in.Action {
		case "pause", "cancel":
			if in.Action == "pause" && j.Status == "failed" {
				return Response{}, errors.New("failed downloads can be resumed or cancelled")
			}
			j.Status = "paused"
			if in.Action == "cancel" {
				j.Status = "cancelled"
			}
			if m.active == j.ID && m.stop != nil {
				m.stop()
			}
		case "resume":
			if j.Status != "paused" && j.Status != "failed" {
				return Response{}, errors.New("pause a download before resuming it")
			}
			for _, other := range m.db.Queue {
				if other.Model == j.Model && other.CreatedAt.After(j.CreatedAt) {
					return Response{}, errors.New("a newer operation exists for this model. Start a new download")
				}
			}
			j.Status, j.Error = "queued", ""
		case "prioritize":
			j.Priority, j.Bandwidth, j.StartAt = in.Priority, in.Bandwidth, in.StartAt
			if m.active == j.ID && m.stop != nil {
				j.Status = "queued"
				m.stop()
			}
		}
		j.UpdatedAt = time.Now().UTC()
	default:
		return Response{}, errors.New("unknown model download action")
	}
	m.db.Receipts[k] = receipt{Hash: hash, JobID: id}
	if e := m.save(); e != nil {
		return Response{}, e
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
	return m.snapshot(id), nil
}

func (m *manager) pending(model string) bool {
	for _, j := range m.db.Queue {
		if j.Model == model && j.Status != "complete" && j.Status != "cancelled" && j.Status != "failed" {
			return true
		}
	}
	return false
}

func (m *manager) enqueue(in Request, files []File, license string) string {
	now := time.Now().UTC()
	in.OperationKey = ""
	j := &transfer{Request: in, Files: files, License: license, Job: Job{ID: uuid.NewString(), Model: in.Model, Action: in.Action, Repo: in.Repo, Revision: in.Revision, Quant: in.Quant, Status: "queued", CreatedAt: now, UpdatedAt: now, Priority: in.Priority, Bandwidth: in.Bandwidth, StartAt: in.StartAt}}
	for _, f := range files {
		j.TotalBytes += f.Size
	}
	m.db.Queue = append(m.db.Queue, j)
	return j.ID
}

func (m *manager) claim(parent context.Context) (*transfer, context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fault {
		return nil, nil
	}
	var picked *transfer
	for _, j := range m.db.Queue {
		if j.Status == "queued" && !j.StartAt.After(time.Now()) && (picked == nil || picked.Priority < j.Priority) {
			picked = j
		}
	}
	if picked == nil {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(parent)
	m.active, m.stop = picked.ID, cancel
	picked.Status, picked.UpdatedAt = "planning", time.Now().UTC()
	copy := *picked
	return &copy, ctx
}

func (m *manager) work(parent context.Context) {
	m.collect()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for parent.Err() == nil {
		j, ctx := m.claim(parent)
		if j == nil {
			select {
			case <-parent.Done():
				return
			case <-m.wake:
				m.collect()
			case <-ticker.C:
			}
			continue
		}
		e := m.execute(ctx, j)
		m.mu.Lock()
		m.stop()
		m.active, m.stop = "", nil
		saved := m.find(j.ID)
		if saved.Status != "paused" && saved.Status != "cancelled" && saved.Status != "queued" && saved.Status != "complete" {
			saved.Status = "failed"
			if e != nil {
				saved.Error = e.Error()
			}
			if parent.Err() != nil {
				saved.Status = "queued"
				saved.Error = ""
			}
			saved.UpdatedAt = time.Now().UTC()
			_ = m.save()
		}
		m.mu.Unlock()
		m.collect()
	}
}

func (m *manager) update(ctx context.Context, j *transfer, save bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if m.fault {
		return errors.New("download journal needs recovery")
	}
	j.UpdatedAt = time.Now().UTC()
	*m.find(j.ID) = *j
	if save {
		return m.save()
	}
	return nil
}

func (m *manager) execute(ctx context.Context, j *transfer) error {
	if len(j.Files) == 0 {
		var p Plan
		e := m.attempt(ctx, j, func() error {
			var err error
			p, err = m.plan(ctx, j.Request)
			return err
		})
		if e != nil {
			return e
		}
		j.TotalBytes, j.Revision, j.Files, j.License = p.TotalBytes, p.Revision, p.Files, p.License
		j.Request.Revision = p.Revision
		if e = m.update(ctx, j, true); e != nil {
			return e
		}
		if !p.Fits {
			return fmt.Errorf("insufficient model storage. Free at least %d more bytes", p.RequiredBytes+reserve-p.FreeBytes)
		}
	}
	if !revision.MatchString(j.Revision) && !(j.Request.Import != "" && sha.MatchString(j.Revision)) {
		return errors.New("invalid pinned revision")
	}
	j.CompletedBytes = 0
	var completed int64
	for _, f := range j.Files {
		if !sha.MatchString(f.Hash) || !validPath(f.Name) {
			return errors.New("invalid stored file reference")
		}
		j.File = f.Name
		if err := m.attempt(ctx, j, func() error { return m.transferFile(ctx, j, f, completed) }); err != nil {
			return err
		}
		completed += f.Size
	}
	return m.activate(ctx, j)
}

// Scheduled downloads may start before the network is ready. Retry both
// metadata and interrupted transfers, but fail fast for permanent errors.
func (m *manager) attempt(ctx context.Context, j *transfer, fn func() error) error {
	for i := 1; ; i++ {
		j.Attempt, j.Error = i, ""
		e := fn()
		if e == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var transient transientHubError
		if i >= 4 || j.Request.Import != "" || !(errors.As(e, &transient) || errors.Is(e, invalidFile)) {
			return e
		}
		j.Status, j.Error = "retrying", e.Error()
		if e = m.update(ctx, j, true); e != nil {
			return e
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second << (i - 1)):
		}
	}
}
