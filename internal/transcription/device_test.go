package transcription

import "testing"

func TestEffectiveDevice(t *testing.T) {
	tests := []struct {
		name, prompt, whisper, ingest, want string
	}{
		{name: "legacy ingest inherits cuda", prompt: CPUPromptVersion, whisper: "CUDA", want: "cuda"},
		{name: "explicit ingest cpu", prompt: CPUPromptVersion, whisper: "cuda", ingest: "cpu", want: "cpu"},
		{name: "live jobs use whisper device", prompt: "asr-v1", whisper: "CUDA", ingest: "cpu", want: "cuda"},
		{name: "ingest setting overrides inherited device", prompt: CPUPromptVersion, whisper: "cpu", ingest: "cuda", want: "cuda"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EffectiveDevice(tt.prompt, tt.whisper, tt.ingest); got != tt.want {
				t.Fatalf("EffectiveDevice(%q, %q, %q) = %q, want %q", tt.prompt, tt.whisper, tt.ingest, got, tt.want)
			}
		})
	}
}
