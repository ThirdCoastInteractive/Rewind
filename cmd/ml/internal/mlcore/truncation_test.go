package mlcore

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChunkWithNoMappedCueIDsRecoversBySplitting(t *testing.T) {
	ch := cueChunk([]Cue{{ID: 1013, Start: 1, End: 2, Text: "one"}, {ID: 1014, Start: 2, End: 3, Text: "two"},
		{ID: 1015, Start: 3, End: 4, Text: "three"}, {ID: 1016, Start: 4, End: 5, Text: "four"}})
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		content := `{"windows":[{"title":"ok","cue_start":1,"cue_end":2}]}`
		if calls == 1 {
			content = `{"windows":[{"title":"outside","cue_start":800,"cue_end":850}]}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": content}, "done_reason": "stop"})
	}))
	defer srv.Close()
	o := &Ollama{BaseURL: srv.URL, HTTP: srv.Client()}
	got, err := o.GenerateChunkWindows(context.Background(), "model", ch, func(c Chunk) string { return c.Text })
	if err != nil || calls != 3 || len(got) != 2 || got[0].CueStart != 1013 || got[1].CueEnd != 1016 {
		t.Fatalf("calls=%d windows=%v err=%v", calls, got, err)
	}
}

func TestChunkTruncationSplit(t *testing.T) {
	cues := []Cue{
		{ID: 5016, Start: 0, End: 1, Text: "first"},
		{ID: 5017, Start: 1, End: 2, Text: "second"},
		{ID: 5018, Start: 4, End: 5, Text: "third"},
		{ID: 5019, Start: 5, End: 6, Text: "last"},
	}
	ch := ChunkTimeline(cues, []AudioEvidence{{ID: 384, Start: 2, End: 3}},
		[]PictureEvidence{{ID: 721, At: 5}}, DefaultTargetTokens, 0)[0]
	for _, tc := range []struct {
		name       string
		chunk      Chunk
		failSecond bool
		wantCalls  int
	}{
		{"both parts map relative IDs", ch, false, 4},
		{"second part fails atomically", ch, true, 5},
		{"single cue cannot split", cueChunk(cues[:1]), false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				content, reason := `{"windows":[{"title":"ok","cue_start":1,"cue_end":2}]}`, "stop"
				if calls <= 2 || tc.failSecond && calls > 3 {
					content, reason = `{"windows":[`, "length"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": content}, "done_reason": reason})
			}))
			defer srv.Close()
			client := &Ollama{BaseURL: srv.URL, HTTP: srv.Client()}
			var prompts []string
			windows, err := client.GenerateChunkWindows(context.Background(), "model", tc.chunk, func(part Chunk) string {
				user := part.Text + "\n" + part.EventText + "\n" + part.VisualText
				prompts = append(prompts, user)
				return user
			})
			if calls != tc.wantCalls {
				t.Fatalf("got %d calls, want %d", calls, tc.wantCalls)
			}
			if tc.failSecond || len(tc.chunk.Cues) == 1 {
				if !errors.Is(err, errOutputTruncated) || len(windows) != 0 {
					t.Fatalf("partial checkpoint: windows=%+v err=%v", windows, err)
				}
				return
			}
			if err != nil || len(windows) != 2 || windows[0].CueStart != 5016 || windows[0].CueEnd != 5017 || windows[1].CueStart != 5018 || windows[1].CueEnd != 5019 {
				t.Fatalf("windows=%+v err=%v", windows, err)
			}
			if len(prompts) != 3 || !strings.Contains(prompts[1], "[e0384 ") || !strings.Contains(prompts[2], "[v0721 ") {
				t.Fatalf("unexpected split evidence: %+v", prompts)
			}
			for _, id := range []string{"[c5016 ", "[c5017 ", "[c5018 ", "[c5019 ", "[e0384 ", "[v0721 "} {
				if strings.Count(prompts[1]+prompts[2], id) != 1 {
					t.Errorf("missing or duplicate %s", id)
				}
			}
		})
	}
}

func TestGenerateWindowsTruncationRegeneratesOriginalEvidence(t *testing.T) {
	valid := `{"windows":[{"title":"Complete","summary":"ok","topics":[],"entities":[],"cue_start":882,"cue_end":1215}]}`
	for _, test := range []struct {
		name, content, reason string
		count                 int
	}{
		{name: "provider length stop", content: `{"windows":[{"title":"unfinished`, reason: "length", count: predictTokens},
		{name: "length stop even with valid prefix", content: valid, reason: "length", count: predictTokens},
		{name: "token count without stop metadata", content: `{"windows":[{"title":"unfinished`, count: predictTokens},
		{name: "unexpected EOF without provider metadata", content: `{"windows":[{"title":"unfinished`},
	} {
		t.Run(test.name, func(t *testing.T) {
			if len(compactWindowsSystemPrompt()) >= len(SystemPrompt()) {
				t.Fatal("compact retry could trim original evidence")
			}
			prefix := "Chunk 7/36 (cues c0882-c1215):\n[c0882 01:00-01:01] first cue\n"
			tail := "\n[c1215 14:59-15:00] last original cue"
			user := prefix + strings.Repeat("x", userBudget(SystemPrompt())-len(prefix)-len(tail)) + tail
			var requests []chatRequest
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request chatRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				requests = append(requests, request)
				content, reason, count := valid, "stop", 100
				if len(requests) == 1 {
					content, reason, count = test.content, test.reason, test.count
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"role": "assistant", "content": content}, "done_reason": reason, "eval_count": count})
			}))
			defer server.Close()
			model := "configured-context-model:custom"
			client := &Ollama{BaseURL: server.URL, HTTP: server.Client(), Model: model}
			windows, err := client.GenerateWindows(context.Background(), model, user)
			if err != nil || len(windows) != 1 || windows[0].Title != "Complete" {
				t.Fatalf("windows=%+v err=%v", windows, err)
			}
			if len(requests) != 2 {
				t.Fatalf("got %d calls; want exactly one regeneration", len(requests))
			}
			for index, request := range requests {
				if request.Model != model || request.Options["num_predict"] != float64(predictTokens) || request.Options["num_ctx"] != float64(contextBudget) {
					t.Fatalf("request %d changed provider/model limits: %+v", index, request)
				}
				if request.Messages[1].Content != user {
					t.Fatalf("request %d lost original cue evidence", index)
				}
			}
			if requests[1].Messages[0].Content != compactWindowsSystemPrompt() {
				t.Fatal("truncated output was expanded through ordinary JSON repair")
			}
		})
	}
}

func TestGenerateWindowsRepeatedTruncationStopsAfterOneRetry(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": `{"windows":[{"title":"cut`}, "done_reason": "length", "eval_count": predictTokens})
	}))
	defer server.Close()
	client := &Ollama{BaseURL: server.URL, HTTP: server.Client(), Model: "configured-context-model"}
	windows, err := client.GenerateWindows(context.Background(), client.Model, "[c0882 01:00-01:01] evidence")
	if len(windows) != 0 || !errors.Is(err, errOutputTruncated) || calls != 2 {
		t.Fatalf("windows=%+v err=%v calls=%d", windows, err, calls)
	}
	if errors.Is(err, ErrInfrastructure) {
		t.Fatal("output length must not poison the model as an infrastructure failure")
	}
	if _, unusable := client.Unusable(client.Model); unusable {
		t.Fatal("output length marked configured model unusable")
	}
}

func TestCompactRetryStillRejectsInvalidJSON(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": `{"windows":[{"title":"cut`}})
	}))
	defer server.Close()
	client := &Ollama{BaseURL: server.URL, HTTP: server.Client()}
	windows, err := client.GenerateWindows(context.Background(), "configured-model", "original cue evidence")
	if err == nil || len(windows) != 0 || calls != 2 {
		t.Fatalf("invalid retry accepted or retried indefinitely: windows=%+v err=%v calls=%d", windows, err, calls)
	}
}
