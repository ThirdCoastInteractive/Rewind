package censor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRenderedAudioVerification(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	spans := []Span{{Start: 1, End: 1.5}}
	for _, tc := range []struct{ name, filter, mode, want string }{
		{"encoded tone", ToneFilter(spans, 1000), "tone", "passed"},
		{"encoded silence", SilenceFilter(spans), "silence", "passed"},
		{"uncensored voice", "anull", "tone", "failed"},
		{"wrong offset", ToneFilter([]Span{{Start: 2, End: 2.5}}, 1000), "tone", "failed"},
		{"opposite stereo voice", "pan=stereo|c0=c0|c1=-1*c0", "silence", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "audio.m4a")
			cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=1700:sample_rate=48000:duration=3", "-af", tc.filter, "-c:a", "aac", "-b:a", "192k", "-y", path)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("fixture: %v %s", err, out)
			}
			got := VerifyRenderedAudio(context.Background(), path, spans, Options{Enabled: true, Mode: tc.mode, ToneHz: 1000})
			if got.Status != tc.want {
				t.Fatalf("got %+v, want %s", got, tc.want)
			}
			if got.Status == "passed" && got.Checked != len(spans) {
				t.Fatalf("incomplete coverage: %+v", got)
			}
		})
	}
	got := VerifyRenderedAudio(context.Background(), "missing", spans, Options{Enabled: true, Mode: "clip"})
	if got.Status != "unchecked" {
		t.Fatalf("unsupported replacement verified: %+v", got)
	}
}

func TestCensorWindowAcceptsDominantTone(t *testing.T) {
	// Ratios measured on the Quartering and H3 exports the old absolute
	// residual of 0.003 rejected. The tone amplitude was still dominant.
	for _, fit := range [][2]float64{{0.006073, 0.126691}, {0.005881, 0.117838}, {0.006036, 0.086676}} {
		if !censorWindowOK("tone", fit[0], fit[1]) {
			t.Fatalf("real bleep residual=%v amplitude=%v", fit[0], fit[1])
		}
	}
	if censorWindowOK("tone", 0.055829, 0.029775) {
		t.Fatal("accepted a window that still contains the voice")
	}
	if censorWindowOK("tone", 0.191536, 0.000266) {
		t.Fatal("accepted a missing tone")
	}
	if !censorWindowOK("silence", 0.002, 0) || censorWindowOK("silence", 0.004, 0) {
		t.Fatal("silence threshold moved")
	}
}

func TestCloseBleepsSurviveExportChain(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	// Two beeps with a third of a second of voice between them, then one
	// isolated beep. Durations match a failed Quartering export.
	spans := []Span{{Start: 1.000, End: 1.360}, {Start: 1.700, End: 1.921}, {Start: 2.500, End: 3.160}}
	voice := "aevalsrc='0.95*sin(2*PI*180*t)*gt(sin(2*PI*3*t),0)':s=48000:d=4"
	encode := func(t *testing.T, filter string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "audio.m4a")
		cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", voice, "-af", filter, "-c:a", "aac", "-b:a", "192k", "-y", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fixture: %v %s", err, out)
		}
		return path
	}
	tone := ToneFilter(ForAudio(spans), 1000) + ",loudnorm=I=-14:TP=-1:LRA=11"
	leaky := strings.Replace(tone, "val(ch)*(1-(", "val(ch)*(1-0.7*(", 1)
	if leaky == tone {
		t.Fatal("leak fixture did not keep any of the voice")
	}
	got := VerifyRenderedAudio(context.Background(), encode(t, tone), spans, Options{Enabled: true, Mode: "tone", ToneHz: 1000})
	if got.Status != "passed" || got.Checked != len(spans) {
		t.Fatalf("close bleeps %+v", got)
	}
	leak := VerifyRenderedAudio(context.Background(), encode(t, leaky), spans, Options{Enabled: true, Mode: "tone", ToneHz: 1000})
	if leak.Status != "failed" {
		t.Fatalf("leaked voice %+v", leak)
	}
	miss := ToneFilter(ForAudio(spans[:1]), 1000) + ",loudnorm=I=-14:TP=-1:LRA=11"
	bare := VerifyRenderedAudio(context.Background(), encode(t, miss), spans, Options{Enabled: true, Mode: "tone", ToneHz: 1000})
	if bare.Status != "failed" || bare.Checked != 1 {
		t.Fatalf("missing beep %+v", bare)
	}
}

func TestVerifyDoesNotRefuseADenseShow(t *testing.T) {
	spans := make([]Span, 10001)
	for i := range spans {
		spans[i] = Span{Start: float64(i), End: float64(i) + 0.5}
	}
	got := VerifyRenderedAudio(context.Background(), filepath.Join(t.TempDir(), "missing.wav"), spans, Options{Enabled: true, Mode: "tone"})
	if strings.Contains(got.Reason, "too many intervals") {
		t.Fatal(got.Reason)
	}
	if got.Status == "unchecked" && got.Reason == "" {
		t.Fatalf("dense show was left unchecked: %+v", got)
	}
}

func TestCensorAudioVerifyBudgetScalesWithFileSize(t *testing.T) {
	if got := censorAudioVerifyBudget(filepath.Join(t.TempDir(), "missing.mp4")); got != 15*time.Minute {
		t.Fatalf("missing file budget = %s", got)
	}
	dir := t.TempDir()
	short := filepath.Join(dir, "short.mp4")
	if err := os.WriteFile(short, make([]byte, 1_440_000), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := censorAudioVerifyBudget(short); got != 15*time.Minute {
		t.Fatalf("short file budget = %s", got)
	}
	long := filepath.Join(dir, "long.mp4")
	f, err := os.Create(long)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(90 * 1_440_000); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if got := censorAudioVerifyBudget(long); got != 90*15*time.Second {
		t.Fatalf("90 minute budget = %s", got)
	}
	huge := filepath.Join(dir, "huge.mp4")
	f, err = os.Create(huge)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(1000 * 1_440_000); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if got := censorAudioVerifyBudget(huge); got != 2*time.Hour {
		t.Fatalf("capped budget = %s", got)
	}
}
