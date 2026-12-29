package main

import (
	"strings"
	"testing"
)

func TestGgmlBinName(t *testing.T) {
	cases := map[string]string{
		"":                "ggml-large-v3-turbo.bin",
		"large-v3-turbo":  "ggml-large-v3-turbo.bin",
		"small":           "ggml-small.bin",
		"large-v3":        "ggml-large-v3.bin",
		"ggml-medium.bin": "ggml-medium.bin",
	}
	for in, want := range cases {
		got, err := ggmlBinName(in)
		if err != nil {
			t.Fatalf("ggmlBinName(%q): %v", in, err)
		}
		if got != want {
			t.Errorf("ggmlBinName(%q)=%q want %q", in, got, want)
		}
	}
	if _, err := ggmlBinName("../evil"); err == nil {
		t.Fatal("expected invalid model name")
	}
}

func TestWhisperCLIArgs(t *testing.T) {
	cfg := whisperConfig{Language: "ja", Translate: true}
	args := whisperCLIArgs("/models/ggml-small.bin", "/tmp/a.wav", "/tmp/a", cfg)
	joined := strings.Join(args, " ")
	for _, want := range []string{"-m /models/ggml-small.bin", "-f /tmp/a.wav", "-ovtt", "-of /tmp/a", "-l ja", "-tr"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args %q missing %q", joined, want)
		}
	}
}

func TestWhisperCLIJSONAndAccelerationArgs(t *testing.T) {
	cfg := whisperConfig{JSONOutput: true, FlashAttention: true, Threads: 6, ThreadsSupported: true}
	args := whisperCLIArgs("m.bin", "a.wav", "out", cfg)
	joined := strings.Join(args, " ")
	for _, want := range []string{"-ojf", "-fa", "-t 6"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args %q missing %q", joined, want)
		}
	}
	if strings.Contains(joined, "-ng") {
		t.Fatalf("GPU path disabled: %q", joined)
	}
}

func TestWhisperDTWPresetAndCLIArgs(t *testing.T) {
	if got := whisperDTWPreset(""); got != "large.v3.turbo" {
		t.Fatalf("default DTW preset = %q", got)
	}
	if got := whisperDTWPreset("ggml-large-v3.bin"); got != "large.v3" {
		t.Fatalf("model DTW preset = %q", got)
	}
	if got := whisperDTWPreset("custom-model"); got != "" {
		t.Fatalf("unknown model DTW preset = %q", got)
	}
	args := whisperCLIArgs("m.bin", "a.wav", "out", whisperConfig{JSONOutput: true, DTWModel: "large.v3.turbo"})
	joined := strings.Join(args, " ")
	for _, want := range []string{"-ojf", "-dtw large.v3.turbo"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args %q missing %q", joined, want)
		}
	}
	withFlash := whisperCLIArgs("m.bin", "a.wav", "out", whisperConfig{DTWModel: "large.v3.turbo", FlashAttention: true})
	if strings.Contains(strings.Join(withFlash, " "), "-fa") {
		t.Fatalf("flash attention conflicts with DTW but was enabled: %v", withFlash)
	}
}

func TestWhisperDTWRejectsExplicitFlashAttention(t *testing.T) {
	for _, cfg := range []whisperConfig{
		{DTWModel: "large.v3.turbo", Extra: []string{"-fa"}},
		{DTWModel: "large.v3.turbo", Extra: []string{"--flash-attn"}},
		{DTWModel: "large.v3.turbo", ServerArgs: "-fa"},
	} {
		if err := validateWhisperDTWFlags(cfg); err == nil || !strings.Contains(err.Error(), "conflicts with DTW") {
			t.Fatalf("cfg %#v error = %v", cfg, err)
		}
	}
}

func TestRequireWhisperFullJSONFailsWithVideoIDWhenUnsupported(t *testing.T) {
	if err := requireWhisperFullJSON("-ojf --output-json-full", "video-123"); err != nil {
		t.Fatalf("supported full JSON rejected: %v", err)
	}
	err := requireWhisperFullJSON("-oj --output-json", "video-123")
	if err == nil || !strings.Contains(err.Error(), "video video-123") || !strings.Contains(err.Error(), "-ojf") {
		t.Fatalf("unsupported full JSON error = %v", err)
	}
}

func TestWhisperServerArgsRespectCapabilities(t *testing.T) {
	cfg := whisperConfig{Threads: 3, ServerArgs: "-fa -unsupported"}
	args := strings.Join(whisperServerArgs("model.bin", 8171, cfg, "-t, --threads -fa --flash-attn -dtw MODEL"), " ")
	for _, want := range []string{"-t 3", "-fa"} {
		if !strings.Contains(args, want) {
			t.Errorf("server args %q missing %q", args, want)
		}
	}
	if strings.Contains(args, "unsupported") {
		t.Fatalf("unadvertised flag passed through: %q", args)
	}
	without := strings.Join(whisperServerArgs("model.bin", 8171, cfg, "-t, --threads"), " ")
	if strings.Contains(without, "-fa") {
		t.Fatalf("unsupported features enabled: %q", without)
	}
}

func TestWhisperServerArgsEnablesDTWWhenSupported(t *testing.T) {
	cfg := whisperConfig{DTWModel: "large.v3.turbo"}
	got := strings.Join(whisperServerArgs("model.bin", 8171, cfg, "-dtw MODEL"), " ")
	if !strings.Contains(got, "-dtw large.v3.turbo") {
		t.Fatalf("DTW missing from server args: %q", got)
	}
	without := strings.Join(whisperServerArgs("model.bin", 8171, cfg, "-t N"), " ")
	if strings.Contains(without, "-dtw") {
		t.Fatalf("unsupported DTW passed to server: %q", without)
	}
}

func TestWhisperCLIArgsPrompt(t *testing.T) {
	with := whisperCLIArgs("m.bin", "a.wav", "out", whisperConfig{Prompt: "closing words"})
	if got := strings.Join(with, " "); !strings.Contains(got, "--prompt closing words") {
		t.Fatalf("prompt args: %q", got)
	}
	without := whisperCLIArgs("m.bin", "a.wav", "out", whisperConfig{})
	for _, a := range without {
		if a == "--prompt" {
			t.Fatalf("empty prompt should omit the flag: %v", without)
		}
	}
}

func TestWhisperCLIArgsAutoLangNoL(t *testing.T) {
	cfg := whisperConfig{Language: "auto"}
	args := whisperCLIArgs("m.bin", "a.wav", "out", cfg)
	for i, a := range args {
		if a == "-l" {
			t.Fatalf("auto language should not pass -l, got %v around %d", args, i)
		}
	}
}
