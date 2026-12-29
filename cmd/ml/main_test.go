package main

import (
	"context"
	"reflect"
	"testing"
)

func TestMLWorkerKindGroups(t *testing.T) {
	wantKinds := []string{
		"transcribe",
		"align_words",
		"context_windows",
		"refine_boundaries",
		"diarize",
		"clip_judgment",
		"comment_classify",
		"speech_tone",
		"audio_events",
		"voice_match",
		"face_index",
		"image_gen",
	}
	var want [][]string
	for _, kind := range wantKinds {
		want = append(want, []string{kind})
	}
	for _, device := range []string{"cuda", "rocm", "cpu", "", "CUDA"} {
		got := mlWorkerKindGroups(device)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("device %q groups=%v want %v", device, got, want)
		}
	}
}

func TestEveryMLWorkerGroupHasOneKind(t *testing.T) {
	seen := map[string]string{}
	for _, device := range []string{"cpu", "cuda", "rocm"} {
		for _, group := range mlWorkerKindGroups(device) {
			if len(group) != 1 {
				t.Fatalf("%s group %v want exactly one kind", device, group)
			}
			if prev, ok := seen[group[0]]; ok && prev != device {
				continue
			}
			seen[group[0]] = device
		}
	}
	if len(seen) != 12 {
		t.Fatalf("kinds=%v want 12", seen)
	}
}

func TestFilterSkippedKindGroups(t *testing.T) {
	groups := [][]string{
		{"visual_index"},
		{"transcribe"},
		{"context_windows"},
		{"refine_boundaries"},
		{"comment_classify"},
		{"speech_tone"},
	}
	cases := []struct {
		name   string
		groups [][]string
		skip   string
		want   [][]string
	}{
		{
			name:   "unset",
			groups: groups,
			skip:   "",
			want:   groups,
		},
		{
			name:   "whitespace only",
			groups: groups,
			skip:   "  ,  , ",
			want:   groups,
		},
		{
			name:   "drops transcribe and context windows",
			groups: groups,
			skip:   "transcribe,context_windows",
			want: [][]string{
				{"visual_index"},
				{"refine_boundaries"},
				{"comment_classify"},
				{"speech_tone"},
			},
		},
		{
			name:   "trims spaces and ignores empty entries",
			groups: groups,
			skip:   " transcribe , , context_windows ",
			want: [][]string{
				{"visual_index"},
				{"refine_boundaries"},
				{"comment_classify"},
				{"speech_tone"},
			},
		},
		{
			name:   "partial group keeps the kind that remains",
			groups: [][]string{{"comment_classify", "speech_tone"}, {"visual_index"}},
			skip:   "speech_tone",
			want:   [][]string{{"comment_classify"}, {"visual_index"}},
		},
		{
			name:   "unknown kind leaves groups",
			groups: groups,
			skip:   "not_a_kind",
			want:   groups,
		},
		{
			name:   "every kind dropped",
			groups: groups,
			skip:   "visual_index,transcribe,context_windows,refine_boundaries,comment_classify,speech_tone",
			want:   nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := cloneKindGroups(tc.groups)
			got := filterSkippedKindGroups(tc.groups, tc.skip)
			if !reflect.DeepEqual(tc.groups, before) {
				t.Fatalf("input mutated: %v", tc.groups)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func cloneKindGroups(groups [][]string) [][]string {
	if groups == nil {
		return nil
	}
	out := make([][]string, len(groups))
	for i, group := range groups {
		out[i] = append([]string(nil), group...)
	}
	return out
}

func TestMLJobSkipsOllamaForTextcls(t *testing.T) {
	if !mlJobSkipsOllama("comment_classify") || !mlJobSkipsOllama("speech_tone") || !mlJobSkipsOllama("diarize") || !mlJobSkipsOllama("align_words") {
		t.Fatal("textcls, diarize, and align_words must not take the Ollama lock")
	}
	if mlJobSkipsOllama("transcribe") {
		t.Fatal("transcribe uses the model lock")
	}
}

func TestLocalHTTPHost(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"http://127.0.0.1:3003", true},
		{"http://localhost:11434", true},
		{"https://127.0.0.1", true},
		{"127.0.0.1:11434", true},
		{"http://0.0.0.0:3003", true},
		{"http://vision:3003", false},
		{"http://host.docker.internal:3003", false},
		{"https://example.com", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := localHTTPHost(tc.host); got != tc.want {
			t.Fatalf("localHTTPHost(%q)=%v want %v", tc.host, got, tc.want)
		}
	}
}

func TestMaybeStartVisionSkipsRemote(t *testing.T) {
	t.Setenv("VISION_URL", "http://vision:3003")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	maybeStartVision(ctx)
}

func TestMaybeStartVisionSkipsMissingAppDir(t *testing.T) {
	t.Setenv("VISION_URL", "http://127.0.0.1:3003")
	t.Setenv("VISION_APP_DIR", t.TempDir()+"-missing")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	maybeStartVision(ctx)
}
