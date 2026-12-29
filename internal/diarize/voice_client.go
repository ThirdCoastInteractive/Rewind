package diarize

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
)

// VoiceRegions runs local speaker separation with GPU acceleration when available.
func (c *Client) VoiceRegions(ctx context.Context, path string, turns []Turn, refs, out any, priority bool) error {
	raw, err := json.Marshal(map[string]any{"audio_path": path, "turns": turns, "references": refs, "priority": priority})
	if err != nil {
		return err
	}
	return c.request(ctx, http.MethodPost, "/v1/voice-regions", "application/json", bytes.NewReader(raw), out)
}

// VoiceEmbedding is one local, normalized speaker centroid.
type VoiceEmbedding struct {
	Speaker       string      `json:"speaker"`
	Vector        []float64   `json:"vector"`
	Checks        [][]float64 `json:"checks,omitempty"`
	SampleCount   int         `json:"sample_count"`
	SpeechSeconds float64     `json:"speech_seconds"`
}

// VoiceModel describes readiness for the separately managed embedding recipe.
type VoiceModel struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Ready       bool   `json:"ready"`
	Fingerprint string `json:"fingerprint"`
	Error       string `json:"error,omitempty"`
}

// VoiceEmbeddingsResponse contains per-video speaker centroids and recipe identity.
type VoiceEmbeddingsResponse struct {
	Embeddings  []VoiceEmbedding `json:"embeddings"`
	Fingerprint string           `json:"fingerprint"`
}

// VoiceModel returns readiness without loading or downloading the checkpoint.
func (c *Client) VoiceModel(ctx context.Context) (VoiceModel, error) {
	var out VoiceModel
	err := c.request(ctx, http.MethodGet, "/v1/voice-model", "", nil, &out)
	if err == nil && (out.Name != "resemblyzer" || out.Kind != "voice_embedding") {
		err = fmt.Errorf("diarize sidecar returned the wrong voice model")
	}
	return out, err
}

// VoiceEmbeddings extracts conservative centroids from the supplied current-video turns.
func (c *Client) VoiceEmbeddings(ctx context.Context, audioPath, device string, turns []Turn) (VoiceEmbeddingsResponse, error) {
	return c.voiceEmbeddings(ctx, audioPath, device, turns, false)
}

// VoiceReferenceEmbeddings extracts a centroid for an expressly selected enrollment sample.
func (c *Client) VoiceReferenceEmbeddings(ctx context.Context, audioPath, device string, turns []Turn) (VoiceEmbeddingsResponse, error) {
	return c.voiceEmbeddings(ctx, audioPath, device, turns, true)
}

func (c *Client) voiceEmbeddings(ctx context.Context, audioPath, device string, turns []Turn, reference bool) (VoiceEmbeddingsResponse, error) {
	if err := ValidateTurns(turns); err != nil {
		return VoiceEmbeddingsResponse{}, err
	}
	if device != "cuda" {
		device = "cpu"
	}
	raw, err := json.Marshal(struct {
		AudioPath string `json:"audio_path"`
		Device    string `json:"device"`
		Turns     []Turn `json:"turns"`
		Reference bool   `json:"reference,omitempty"`
	}{audioPath, device, turns, reference})
	if err != nil {
		return VoiceEmbeddingsResponse{}, err
	}
	var out VoiceEmbeddingsResponse
	if err = c.request(ctx, http.MethodPost, "/v1/voice-embeddings", "application/json", bytes.NewReader(raw), &out); err != nil {
		return VoiceEmbeddingsResponse{}, err
	}
	if out.Fingerprint == "" {
		return VoiceEmbeddingsResponse{}, fmt.Errorf("voice sidecar returned an empty fingerprint")
	}
	// Older sidecars can ignore the pooled marker. Keep their overlap masks
	// in the request, but never publish a centroid for a mixed speaker id.
	pooled := make(map[string]bool)
	for _, turn := range turns {
		if turn.Pooled {
			pooled[turn.Speaker] = true
		}
	}
	usable := out.Embeddings[:0]
	for _, embedding := range out.Embeddings {
		if pooled[embedding.Speaker] {
			continue
		}
		if _, ok := speakerIndex(embedding.Speaker); !ok || len(embedding.Vector) != 256 || embedding.SampleCount < 3 || !finite(embedding.SpeechSeconds) || embedding.SpeechSeconds < 12 {
			return VoiceEmbeddingsResponse{}, fmt.Errorf("voice sidecar returned invalid embedding metadata")
		}
		if len(embedding.Checks) != 0 && (len(embedding.Checks) != 2 || embedding.SampleCount < 6 || embedding.SpeechSeconds < 24) {
			return VoiceEmbeddingsResponse{}, fmt.Errorf("voice sidecar returned invalid split checks")
		}
		for _, vector := range append([][]float64{embedding.Vector}, embedding.Checks...) {
			var norm float64
			if len(vector) != 256 {
				return VoiceEmbeddingsResponse{}, fmt.Errorf("voice sidecar returned invalid vector length")
			}
			for _, value := range vector {
				if !finite(value) {
					return VoiceEmbeddingsResponse{}, fmt.Errorf("voice sidecar returned a non-finite vector")
				}
				norm += value * value
			}
			if math.Abs(math.Sqrt(norm)-1) > 0.02 {
				return VoiceEmbeddingsResponse{}, fmt.Errorf("voice sidecar returned a non-normalized vector")
			}
		}
		usable = append(usable, embedding)
	}
	out.Embeddings = usable
	return out, nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// waitingModel converts sidecar model-unavailable responses into the worker sentinel.
func waitingModel(err error) error {
	if err != nil && strings.Contains(err.Error(), "waiting_model") {
		return fmt.Errorf("waiting_model: %w", err)
	}
	return err
}
