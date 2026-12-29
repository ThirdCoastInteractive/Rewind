package diarize

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestVoiceEmbeddingsUsesDistinctEndpointAndValidatesResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/voice-embeddings" || r.Method != http.MethodPost {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var request struct {
			AudioPath string `json:"audio_path"`
			Device    string `json:"device"`
			Turns     []Turn `json:"turns"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request.AudioPath != "/tmp/synthetic.wav" || request.Device != "cpu" || len(request.Turns) != 1 {
			t.Fatalf("unexpected request payload: %+v", request)
		}
		vector := make([]float64, 256)
		vector[0] = 1
		_ = json.NewEncoder(w).Encode(VoiceEmbeddingsResponse{Fingerprint: "resemblyzer-test", Embeddings: []VoiceEmbedding{{Speaker: "speaker_0", Vector: vector, SampleCount: 3, SpeechSeconds: 12}}})
	}))
	defer server.Close()

	c := &Client{URL: server.URL}
	got, err := c.VoiceEmbeddings(context.Background(), "/tmp/synthetic.wav", "cpu", []Turn{{Start: 0, End: 14, Speaker: "speaker_0"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Fingerprint != "resemblyzer-test" || len(got.Embeddings) != 1 {
		t.Fatalf("unexpected response: %+v", got)
	}
}

func TestVoiceEmbeddingsRejectsInvalidCentroid(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(VoiceEmbeddingsResponse{Fingerprint: "test", Embeddings: []VoiceEmbedding{{Speaker: "speaker_0", Vector: []float64{1}, SampleCount: 3, SpeechSeconds: 12}}})
	}))
	defer server.Close()
	c := &Client{URL: server.URL}
	if _, err := c.VoiceEmbeddings(context.Background(), "/tmp/synthetic.wav", "cpu", []Turn{{Start: 0, End: 14, Speaker: "speaker_0"}}); err == nil {
		t.Fatal("expected invalid vector error")
	}
}

func TestVoiceEmbeddingsPreservesTwentiethSpeakerLabel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Turns []Turn `json:"turns"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			http.Error(w, "bad payload", 400)
			return
		}
		if len(payload.Turns) != 20 || payload.Turns[19].Speaker != "speaker_19" {
			t.Errorf("speaker labels changed: %+v", payload.Turns)
		}
		vector := make([]float64, 256)
		vector[0] = 1
		_ = json.NewEncoder(w).Encode(VoiceEmbeddingsResponse{Fingerprint: "test", Embeddings: []VoiceEmbedding{{Speaker: "speaker_19", Vector: vector, SampleCount: 3, SpeechSeconds: 12}}})
	}))
	defer server.Close()
	turns := make([]Turn, 20)
	for i := range turns {
		turns[i] = Turn{Start: float64(i * 20), End: float64(i*20 + 19), Speaker: fmt.Sprintf("speaker_%d", i)}
	}
	got, err := (&Client{URL: server.URL}).VoiceEmbeddings(context.Background(), "/tmp/synthetic.wav", "cpu", turns)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Embeddings) != 1 || got.Embeddings[0].Speaker != "speaker_19" {
		t.Fatalf("response label changed: %+v", got)
	}
}

func TestVoiceEmbeddingsDiscardsPooledResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Turns []Turn `json:"turns"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Turns) != 2 || !payload.Turns[1].Pooled {
			t.Error("missing pooled exclusion interval")
		}
		v := make([]float64, 256)
		v[0] = 1
		rows := []VoiceEmbedding{
			{Speaker: "speaker_0", Vector: v, SampleCount: 4, SpeechSeconds: 16},
			{Speaker: "speaker_1", Vector: v, SampleCount: 4, SpeechSeconds: 16},
		}
		_ = json.NewEncoder(w).Encode(VoiceEmbeddingsResponse{Fingerprint: "test", Embeddings: rows})
	}))
	defer server.Close()
	client := &Client{URL: server.URL}
	turns := []Turn{{Speaker: "speaker_0", Start: 0, End: 20}, {Speaker: "speaker_1", Start: 18, End: 40, Pooled: true}}
	for _, ref := range []bool{false, true} {
		got, err := client.voiceEmbeddings(context.Background(), "/tmp/sample.wav", "cpu", turns, ref)
		if err != nil || len(got.Embeddings) != 1 || got.Embeddings[0].Speaker != "speaker_0" {
			t.Fatalf("pooled evidence leaked, ref=%v err=%v", ref, err)
		}
	}
}
