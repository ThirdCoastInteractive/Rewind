// Package modeldownloads owns the local GGUF store. Its journal, incomplete
// bytes and verified weights share one persistent ML volume. Only rewind-ml
// opens the store. The web process uses the authenticated control endpoint.
package modeldownloads

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Request is the wire contract for the private ML control endpoint.
// Credentials are read by the worker, never supplied by API callers.
type Request struct {
	Action        string    `json:"action"`
	Model         string    `json:"model,omitempty"`
	ID            string    `json:"id,omitempty"`
	Repo          string    `json:"repo,omitempty"`
	Quant         string    `json:"quant,omitempty"`
	Revision      string    `json:"revision,omitempty"`
	Projector     string    `json:"projector,omitempty"`
	Import        string    `json:"import,omitempty"`
	OperationKey  string    `json:"operation_key,omitempty"`
	AcceptLicense bool      `json:"accept_license,omitempty"`
	Engram        bool      `json:"engram,omitempty"`
	Bandwidth     int64     `json:"bandwidth,omitempty"` // bytes per second, zero is unlimited
	Priority      int       `json:"priority,omitempty"`
	StartAt       time.Time `json:"start_at,omitempty"`
}

type File struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Hash      string `json:"sha256"`
	Projector bool   `json:"projector,omitempty"`
}

type Plan struct {
	Repo          string `json:"repo,omitempty"`
	Revision      string `json:"revision"`
	License       string `json:"license,omitempty"`
	Gated         bool   `json:"gated,omitempty"`
	Files         []File `json:"files"`
	TotalBytes    int64  `json:"total_bytes"`
	RequiredBytes int64  `json:"required_bytes"`
	FreeBytes     int64  `json:"free_bytes"`
	Fits          bool   `json:"fits"`
}

type Installation struct {
	ID            string    `json:"model"`
	Repo          string    `json:"repo,omitempty"`
	Quant         string    `json:"quant,omitempty"`
	Revision      string    `json:"revision"`
	Digest        string    `json:"digest"`
	Size          int64     `json:"size"`
	Engram        bool      `json:"engram,omitempty"`
	Vision        bool      `json:"vision"`
	NeedsRepair   bool      `json:"needs_repair,omitempty"`
	InstalledAt   time.Time `json:"installed_at"`
	License       string    `json:"license,omitempty"`
	ModelPath     string    `json:"-"`
	ProjectorPath string    `json:"-"`
}

type Job struct {
	ID             string    `json:"id"`
	Model          string    `json:"model"`
	Repo           string    `json:"repo,omitempty"`
	Quant          string    `json:"quant,omitempty"`
	Revision       string    `json:"revision,omitempty"`
	Action         string    `json:"action"`
	Priority       int       `json:"priority"`
	Bandwidth      int64     `json:"bandwidth"`
	StartAt        time.Time `json:"start_at"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	Status         string    `json:"status"`
	Error          string    `json:"error,omitempty"`
	CompletedBytes int64     `json:"completed_bytes"`
	TotalBytes     int64     `json:"total_bytes"`
	File           string    `json:"file,omitempty"`
	Attempt        int       `json:"attempt,omitempty"`
}

type Response struct {
	Downloads []Job          `json:"downloads"`
	Installed []Installation `json:"installed"`
	History   []Installation `json:"history,omitempty"`
	Download  *Job           `json:"download,omitempty"`
	Plan      *Plan          `json:"plan,omitempty"`
	FreeBytes int64          `json:"free_bytes"`
}

// BeforeMutation protects existing models against concurrent inference.
// BeforeRemoval additionally rejects removal of a configured default.
var BeforeMutation func(model string) (release func(), err error)
var BeforeRemoval func(model string) error

var current struct {
	sync.RWMutex
	store *manager
}

func Installed() []Installation {
	current.RLock()
	defer current.RUnlock()
	if current.store == nil {
		return nil
	}
	return current.store.installed()
}

func Lookup(model string) (Installation, error) {
	for _, m := range Installed() {
		if m.ID == model {
			if m.NeedsRepair {
				return Installation{}, errors.New("GGUF files are missing or incomplete. Repair this model in the model manager")
			}
			return m, nil
		}
	}
	return Installation{}, errors.New("GGUF model is not installed")
}

// Register is called only on the authenticated ML control mux. An unavailable
// model volume must not take down other runtimes.
func Register(ctx context.Context, mux *http.ServeMux) {
	dir := os.Getenv("GGUF_MODEL_DIR")
	if dir == "" {
		dir = "/models/gguf"
	}
	root, err := filepath.Abs(dir)
	var m *manager
	if err == nil {
		m, err = openManager(root)
	}
	if err != nil {
		mux.HandleFunc("/v1/downloads", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "GGUF storage unavailable. Check the model volume, permissions and download journal.", http.StatusServiceUnavailable)
		})
		return
	}
	current.Lock()
	current.store = m
	current.Unlock()
	mux.Handle("/v1/downloads", m)
	go m.work(ctx)
}
