package creative

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAudioTakeReferences(t *testing.T) {
	p := Project{Items: map[string]Item{
		"src":    {ID: "src", Kind: "media", Data: map[string]any{"video_id": "00000000-0000-4000-8000-000000000002"}},
		"take":   {ID: "take", Kind: "music_take", Refs: []string{"src"}},
		"master": {ID: "master", Kind: "music_take", Data: map[string]any{"source": "take"}},
	}}
	if k, err := musicSource(p, "master"); k != "src" || err != nil {
		t.Fatalf("source %q, %v", k, err)
	}
	m := audioMixSpec{Clips: []audioClip{{Source: "master", Duration: 1000000}}}
	d, err := m.document(p)
	if err != nil || d.Tracks[0].Clips[0].VideoID != p.Items["src"].Data["video_id"] {
		t.Fatalf("resolved document %+v %v", d, err)
	}
	p.Items["take"] = Item{Kind: "music_take", Refs: []string{"master"}}
	if _, err = musicSource(p, "master"); err == nil {
		t.Error("loop permitted")
	}
	if notes := audioDifferences("One two three", "One two one two three"); len(notes) != 1 || !strings.Contains(notes[0], "Repeat") {
		t.Errorf("repeat %#v", notes)
	}
}

func audioFixture(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	dir := t.TempDir()
	raw := make([]byte, 4*48000*4)
	binary.LittleEndian.PutUint16(raw[12345*4:], 16000)
	if err := os.WriteFile(filepath.Join(dir, "pulse.raw"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "pulse.wav")
	if err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-f", "s16le", "-ac", "2", "-ar", "48000", "-i", filepath.Join(dir, "pulse.raw"), path).Run(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAudioImpulsePrecision(t *testing.T) {
	path := audioFixture(t)
	m := audioMixSpec{Format: "wav", Clips: []audioClip{{Source: "src", In: 250021, Start: 14583, Duration: 500000}}}
	wave, err := m.render(context.Background(), func(string) (string, error) { return path, nil }, false)
	if err != nil {
		t.Fatal(err)
	}
	const expected = 12345 - 12001 + 700
	if got := (len(wave) - 44) / 4; got != 24700 {
		t.Fatalf("got %d samples", got)
	}
	for i := 0; i < 24700; i++ {
		v := binary.LittleEndian.Uint16(wave[44+i*4:])
		if (i == expected) != (v > 0) {
			t.Fatalf("expected impulse at %d, sample %d had value %d", expected, i, v)
		}
	}
}

func TestAudioAlignmentExcerpt(t *testing.T) {
	path := audioFixture(t)
	downloads := t.TempDir()
	t.Setenv("DOWNLOADS_DIR", downloads)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Path  string  `json:"audio_path"`
			Start float64 `json:"start"`
			End   float64 `json:"end"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.Start != 2.5 || req.End != 3.5 || filepath.Dir(filepath.Dir(req.Path)) != downloads {
			t.Errorf("unexpected request %+v", req)
		}
		if _, err := os.Stat(req.Path); err != nil {
			t.Error(err)
		}
		fmt.Fprint(w, "{\"state\":\"valid\",\"words\":[{\"text\":\"hello\",\"start\":2.52,\"end\":3.2,\"score\":0.39}]}")
	}))
	defer server.Close()
	t.Setenv("ALIGNMENT_URL", server.URL)
	aligned, err := alignRecording(context.Background(), path, "hello", "en", audioWindow{Start: 3000000, Duration: 1000000})
	if err != nil {
		t.Fatal(err)
	}
	if len(aligned.Words) != 1 || aligned.Words[0].StartUS != 3020000 || aligned.Words[0].EndUS != 3700000 || aligned.Words[0].Score == nil || *aligned.Words[0].Score != .39 {
		t.Errorf("%+v", aligned)
	}
	if files, err := os.ReadDir(downloads); err != nil || len(files) != 0 {
		t.Fatalf("excerpt left on disk: %v, %v", files, err)
	}
}
