package diarize

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDiarizeJSONContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/diarize" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Fatal("missing bearer")
		}
		var in struct {
			AudioPath   string `json:"audio_path"`
			Model       string `json:"model"`
			Device      string `json:"device"`
			MaxSpeakers int    `json:"max_speakers"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Fatal(err)
		}
		if in.AudioPath != `C:\temp\a.wav` || in.Model != ModelNemotron3 || in.Device != "cuda" || in.MaxSpeakers != MaxSpeakers {
			t.Fatalf("unexpected request %#v", in)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"fingerprint": "abc",
			"model":       ModelNemotron3,
			"turns": []map[string]any{
				{"start": 0.0, "end": 1.5, "speaker": "speaker_0"},
				{"start": 1.0, "end": 2.0, "speaker": "speaker_1"},
			},
		})
	}))
	defer srv.Close()

	c := &Client{URL: srv.URL, Token: "secret", HTTP: srv.Client()}
	turns, fingerprint, err := c.Diarize(context.Background(), `C:\temp\a.wav`, "", "cuda", 0)
	if err != nil {
		t.Fatal(err)
	}
	if fingerprint != "abc" || len(turns) != 2 || turns[1].Speaker != "speaker_1" {
		t.Fatalf("unexpected response %#v %s", turns, fingerprint)
	}
}

func TestValidateTurnsSpeakerCap(t *testing.T) {
	eight := make([]Turn, 8)
	for i := range eight {
		eight[i] = Turn{Start: float64(i), End: float64(i) + 1, Speaker: fmt.Sprintf("speaker_%d", i)}
	}
	if err := ValidateTurns(eight); err != nil {
		t.Fatalf("existing eight-speaker result: %v", err)
	}
	if err := ValidateTurns([]Turn{{Start: 0, End: 1, Speaker: "speaker_8"}}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateTurns([]Turn{{Start: 0, End: 1, Speaker: "speaker_19"}}); err != nil {
		t.Fatal(err)
	}
	err := ValidateTurns([]Turn{{Start: 0, End: 1, Speaker: "speaker_20"}})
	if err == nil || !strings.Contains(err.Error(), "speaker_0..speaker_19") {
		t.Fatalf("speaker_20: %v", err)
	}
	if err := ValidateTurns([]Turn{{Start: 1, End: 1, Speaker: "speaker_0"}}); err == nil {
		t.Fatal("accepted zero-length turn")
	}
	if err := ValidateTurns([]Turn{{Start: 0, End: 1, Speaker: "speaker_0"}}); err != nil {
		t.Fatal(err)
	}
}

func TestDiarizeSendsClampedMaxSpeakers(t *testing.T) {
	var raw []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		raw = body
		_ = json.NewEncoder(w).Encode(map[string]any{
			"fingerprint": "abc",
			"turns":       []map[string]any{{"start": 0.0, "end": 1.0, "speaker": "speaker_0"}},
		})
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL, HTTP: srv.Client()}
	for _, tc := range []struct{ in, want int }{
		{0, 20}, {20, 20}, {21, 20}, {-3, 1}, {1, 1}, {8, 8}, {19, 19},
	} {
		if _, _, err := c.Diarize(context.Background(), `C:\temp\a.wav`, ModelNemotron3, "cpu", tc.in); err != nil {
			t.Fatal(err)
		}
		var in struct {
			MaxSpeakers int `json:"max_speakers"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			t.Fatal(err)
		}
		if in.MaxSpeakers != tc.want || !strings.Contains(string(raw), fmt.Sprintf(`"max_speakers":%d`, tc.want)) {
			t.Fatalf("in %d body %s", tc.in, raw)
		}
	}
}

func TestReady(t *testing.T) {
	if _, ok := Ready([]Model{{Name: ModelNemotron3, Ready: false}}, ""); ok {
		t.Fatal("expected not ready")
	}
	fp, ok := Ready([]Model{{Name: ModelNemotron3, Ready: true, Fingerprint: "fp"}}, "")
	if !ok || fp != "fp" {
		t.Fatalf("ready=%v fp=%s", ok, fp)
	}
}
