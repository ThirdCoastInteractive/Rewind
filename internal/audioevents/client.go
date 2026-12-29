// Package audioevents provides the Go client and event validation for the local audio analysis sidecar.
package audioevents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	// ModelYAMNet selects Google's pinned YAMNet AudioSet classifier.
	ModelYAMNet = "yamnet"
	// ConfigVersion identifies thresholds and interval aggregation semantics.
	ConfigVersion = "yamnet-events-v2"
	// Priority is parked archive extraction. Backfill keeps this name.
	// Claim stops below 200 unless catchup is on.
	Priority = 420
	// RunnablePriority is explicit work a worker will claim.
	RunnablePriority = 100
)

// Event is one detected audio event interval. Times are absolute seconds in the source recording.
type Event struct {
	Start     float64 `json:"start_ts"`
	End       float64 `json:"end_ts"`
	Kind      string  `json:"kind"`
	ScorePeak float64 `json:"score_peak"`
	ScoreMean float64 `json:"score_mean"`
}

// Model reports one installed sidecar model.
type Model struct {
	Name        string `json:"name"`
	Ready       bool   `json:"ready"`
	Fingerprint string `json:"fingerprint"`
	Revision    string `json:"revision"`
	License     string `json:"license"`
	Recipe      string `json:"recipe"`
	Kind        string `json:"kind"`
	Error       string `json:"error,omitempty"`
}

// ModelsResponse is the sidecar's installed-model inventory.
type ModelsResponse struct {
	Models []Model `json:"models"`
}

// Capabilities reports supported models and service limits.
type Capabilities struct {
	Protocol string  `json:"protocol"`
	Models   []Model `json:"models"`
	MaxBytes int     `json:"max_bytes"`
}

// Coverage bounds the source range analyzed by the detector.
type Coverage struct {
	Start float64 `json:"start_ts"`
	End   float64 `json:"end_ts"`
}

// Result contains validated event intervals and the model identity used to produce them.
type Result struct {
	Events            []Event  `json:"events"`
	Fingerprint       string   `json:"model_digest"`
	Coverage          Coverage `json:"coverage"`
	SourceFingerprint string   `json:"source_fingerprint"`
}

// Client calls the optional local YAMNet sidecar.
type Client struct {
	URL, Token string
	HTTP       *http.Client
}

// FromEnv builds a client from AUDIO_EVENTS_URL and AUDIO_EVENTS_TOKEN.
func FromEnv() *Client {
	return &Client{URL: strings.TrimRight(os.Getenv("AUDIO_EVENTS_URL"), "/"), Token: os.Getenv("AUDIO_EVENTS_TOKEN")}
}

func (c *Client) request(ctx context.Context, method, path string, body io.Reader, out any, timeout time.Duration) error {
	if c.URL == "" {
		return fmt.Errorf("waiting_model: AUDIO_EVENTS_URL is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: timeout}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("audio_events HTTP %d: %.1200s", resp.StatusCode, raw)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// Health checks sidecar readiness.
func (c *Client) Health(ctx context.Context) error {
	var out map[string]any
	return c.request(ctx, http.MethodGet, "/health", nil, &out, 10*time.Second)
}

// Models lists installed models without triggering downloads.
func (c *Client) Models(ctx context.Context) (ModelsResponse, error) {
	var out ModelsResponse
	err := c.request(ctx, http.MethodGet, "/v1/models", nil, &out, 10*time.Second)
	return out, err
}

// CheckReady verifies that the configured sidecar reports YAMNet ready without
// triggering model installation or downloads.
func CheckReady(ctx context.Context) error {
	if !Enabled(ctx) {
		return fmt.Errorf("sound event detection is turned off")
	}
	c := FromEnv()
	if c.URL == "" {
		return fmt.Errorf("audio events runtime unavailable: AUDIO_EVENTS_URL is not configured")
	}
	models, err := c.Models(ctx)
	if err != nil {
		return fmt.Errorf("audio events runtime unavailable: %w", err)
	}
	if _, ok := Ready(models.Models, ModelYAMNet); !ok {
		return fmt.Errorf("audio events runtime unavailable: %s is not ready", ModelYAMNet)
	}
	return nil
}

// Capabilities returns installed-model readiness and service limits without loading weights.
func (c *Client) Capabilities(ctx context.Context) (Capabilities, error) {
	var out Capabilities
	err := c.request(ctx, http.MethodGet, "/v1/capabilities", nil, &out, 10*time.Second)
	return out, err
}

// Install explicitly asks the sidecar to install the pinned model artifact.
func (c *Client) Install(ctx context.Context, model string) error {
	return c.manage(ctx, model, "install")
}

// Load asks the sidecar to load an installed model into memory. Unlike install,
// this does not fetch artifacts and is safe to repeat after a sidecar restart.
func (c *Client) Load(ctx context.Context, model string) error {
	return c.manage(ctx, model, "load")
}

func (c *Client) manage(ctx context.Context, model, action string) error {
	raw, err := json.Marshal(map[string]string{"model": model, "action": action})
	if err != nil {
		return err
	}
	return c.request(ctx, http.MethodPost, "/v1/models/manage", bytes.NewReader(raw), &map[string]any{}, 30*time.Minute)
}

// EnsureReady installs the model only when it is absent, loads it, and verifies
// the sidecar reports a ready model with a fingerprint. It never downloads from
// the inference endpoint.
func (c *Client) EnsureReady(ctx context.Context, model string) (string, error) {
	if model == "" {
		model = ModelYAMNet
	}
	models, err := c.Models(ctx)
	if err != nil {
		return "", err
	}
	if _, ok := Ready(models.Models, model); !ok {
		if err := c.Install(ctx, model); err != nil {
			return "", fmt.Errorf("install %s: %w", model, err)
		}
	}
	if err := c.Load(ctx, model); err != nil {
		return "", fmt.Errorf("load %s: %w", model, err)
	}
	models, err = c.Models(ctx)
	if err != nil {
		return "", fmt.Errorf("verify %s: %w", model, err)
	}
	if fingerprint, ok := Ready(models.Models, model); ok {
		return fingerprint, nil
	}
	return "", fmt.Errorf("%s is not ready after install and load", model)
}

// Region is one absolute source interval the sidecar should leave out.
type Region struct {
	Start float64 `json:"start_ts"`
	End   float64 `json:"end_ts"`
}

// Analyze runs YAMNet over a mono 16 kHz WAV path shared with the sidecar.
func (c *Client) Analyze(ctx context.Context, audioPath, model, sourceFingerprint, configVersion string) (Result, error) {
	return c.AnalyzeSkipping(ctx, audioPath, model, sourceFingerprint, configVersion, nil)
}

// AnalyzeSkipping runs YAMNet and asks the sidecar to skip excluded intervals.
// An empty excluded list sends the same request body as Analyze.
func (c *Client) AnalyzeSkipping(ctx context.Context, audioPath, model, sourceFingerprint, configVersion string, excluded []Region) (Result, error) {
	if model == "" {
		model = ModelYAMNet
	}
	if configVersion == "" {
		configVersion = ConfigVersion
	}
	raw, err := json.Marshal(struct {
		AudioPath         string   `json:"audio_path"`
		Model             string   `json:"model"`
		SourceFingerprint string   `json:"source_fingerprint"`
		ConfigVersion     string   `json:"config_version"`
		Excluded          []Region `json:"excluded_regions,omitempty"`
	}{
		AudioPath: audioPath, Model: model, SourceFingerprint: sourceFingerprint, ConfigVersion: configVersion, Excluded: excluded,
	})
	if err != nil {
		return Result{}, err
	}
	var out Result
	if err = c.request(ctx, http.MethodPost, "/v1/audio-events", bytes.NewReader(raw), &out, 90*time.Minute); err != nil {
		return Result{}, err
	}
	if out.SourceFingerprint != sourceFingerprint {
		return Result{}, fmt.Errorf("audio events source fingerprint mismatch")
	}
	if err = Validate(out); err != nil {
		return Result{}, err
	}
	return out, nil
}

// Validate rejects malformed detector output before it can be published.
func Validate(result Result) error {
	if result.Fingerprint == "" {
		return fmt.Errorf("audio events missing model digest")
	}
	if !finite(result.Coverage.Start) || !finite(result.Coverage.End) || result.Coverage.Start < 0 || result.Coverage.End <= result.Coverage.Start {
		return fmt.Errorf("audio events have invalid coverage")
	}
	for i, event := range result.Events {
		if !finite(event.Start) || !finite(event.End) || !finite(event.ScorePeak) || !finite(event.ScoreMean) || event.Start < result.Coverage.Start || event.End <= event.Start || event.End > result.Coverage.End+0.05 || event.ScorePeak < 0 || event.ScorePeak > 1 || event.ScoreMean < 0 || event.ScoreMean > 1 {
			return fmt.Errorf("audio event %d has invalid bounds or score", i)
		}
		if event.Kind != "laughter" && event.Kind != "applause" && event.Kind != "speech" && event.Kind != "music" {
			return fmt.Errorf("audio event %d has unsupported kind %q", i, event.Kind)
		}
		if event.ScoreMean > event.ScorePeak+1e-9 {
			return fmt.Errorf("audio event %d mean score exceeds peak", i)
		}
	}
	return nil
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

// Ready returns the pinned model digest when the selected model is installed.
func Ready(models []Model, name string) (string, bool) {
	if name == "" {
		name = ModelYAMNet
	}
	for _, model := range models {
		if model.Name == name && model.Ready && model.Fingerprint != "" {
			return model.Fingerprint, true
		}
	}
	return "", false
}
