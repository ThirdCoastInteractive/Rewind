package modelruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/modeldownloads"
)

func TestNativeEnv(t *testing.T) {
	t.Setenv("REWIND_HF_TOKEN", "private-token")
	t.Setenv("LD_LIBRARY_PATH", "/runtime/lib/ollama")
	env := strings.Join(nativeEnv("local/llama-server"), "\n")
	if strings.Contains(env, "private-token") || !strings.HasPrefix(env, "LD_LIBRARY_PATH=local"+string(os.PathListSeparator)) {
		t.Fatal("native environment failed to isolate model process")
	}
}
func TestNativeFitTarget(t *testing.T) {
	b := nativeRuntime{path: "llama-server", flags: []string{"--fit-target"}}
	m := modeldownloads.Installation{ID: "gguf:fit", ModelPath: "tiny.gguf"}
	for _, gpu := range []int{-1, 0, 12} {
		opts := map[string]any{"reserve_mb": float64(3072), "num_gpu": gpu}
		args, err := nativeArgs(b, m, opts)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(args, " "), "--fit on --fit-target 3072") != (gpu == -1) {
			t.Fatal(args)
		}
	}
	if _, err := nativeArgs(b, m, map[string]any{"reserve_mb": -1}); err == nil {
		t.Fatal("accepted negative GPU reserve")
	}
}
func TestNativeServerArguments(t *testing.T) {
	m := modeldownloads.Installation{ID: "gguf:qwen4-ud-iq4-xs", ModelPath: "m-00001-of-00002.gguf", ProjectorPath: "vision.gguf", Engram: true}
	b := nativeRuntime{path: "llama-server", flags: []string{"--load-mode", "--lazy-mode", "--override-tensor", "--mmproj", "--n-cpu-moe", "draft-mtp"}}
	opts := map[string]any{"num_ctx": float64(8192), "num_gpu": 0, "cpu_moe": 3, "use_mmap": false, "mtp": true, "cache_type": "q8_0", "flash_attn": "on"}
	args, err := nativeArgs(b, m, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--model m-00001-of-00002.gguf", "--ctx-size 8192", "--gpu-layers 0", "--load-mode mmap", "--lazy-mode on", "--override-tensor per_layer_token_embd=CPU", "--mmproj vision.gguf", "--n-cpu-moe 3", "--cache-type-k q8_0", "--spec-type draft-mtp"} {
		if !strings.Contains(strings.Join(args, " "), want) {
			t.Errorf("missing %q in %q", want, args)
		}
	}
	for k, v := range map[string]any{"num_ctx": -1, "num_gpu": "--port", "cpu_moe": 9999, "cache_type": "int8;", "flash_attn": "off"} {
		original := opts[k]
		opts[k] = v
		if _, err := nativeArgs(b, m, opts); err == nil {
			t.Errorf("accepted invalid %s", k)
		}
		opts[k] = original
	}
	plain := m
	plain.Engram = false
	if args, err := nativeArgs(b, plain, opts); err != nil || !strings.Contains(strings.Join(args, " "), "--load-mode none") {
		t.Fatalf("omitted requested non-mapped load: %q (%v)", args, err)
	}
	b.flags = nil
	if _, err := nativeArgs(b, m, opts); err == nil {
		t.Fatal("accepted unsupported Engram runtime")
	}
}
func TestNativeToolHistory(t *testing.T) {
	tc := ToolCall{}
	tc.Function.Name = "find"
	tc.Function.Arguments = map[string]any{"episode": 12}
	history := []Message{{Role: "user", Content: "find them", Images: []string{"iVBORw0KGgo="}}, {Role: "assistant", ToolCalls: []ToolCall{tc, tc}}, {Role: "tool", ToolName: "find", Content: "A"}, {Role: "tool", ToolName: "find", Content: "B"}}
	req, err := OpenAIRequest(ChatRequest{Model: "gguf:test", Messages: history, Tools: []any{"tool"}, Options: map[string]any{"num_predict": 200, "base_url": "reject"}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(req)
	data := string(b)
	if req["max_tokens"] != 200 || req["base_url"] != nil || !strings.Contains(data, "data:image/png;base64,") || !strings.Contains(data, `"arguments":"{\"episode\":12}"`) {
		t.Fatal(data)
	}
	for _, s := range []string{"call_000001", "call_000002"} {
		if strings.Count(data, s) != 2 {
			t.Fatal(data)
		}
	}
	if _, err := OpenAIRequest(ChatRequest{Messages: history[2:]}); err == nil {
		t.Fatal("accepted unmatched tool result")
	}
}
func TestNativeStream(t *testing.T) {
	events := []string{
		`: keep alive`,
		`data: {"choices":[{"delta":{"reasoning_content":"private","content":"Hey"}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"find","arguments":"{\"a\":"}},{"index":1,"function":{"name":"list","arguments":"{}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"12}"}}]},"finish_reason":"tool_calls"}],"timings":{"predicted_n":12,"predicted_ms":50.1}}`,
		`data: [DONE]`}
	collect := func(parts []string) ([]Chunk, error) {
		var got []Chunk
		err := OpenAIStream(strings.NewReader(strings.Join(parts, "\n\n")), func(c Chunk) error { got = append(got, c); return nil })
		return got, err
	}
	got, err := collect(events)
	if err != nil || len(got) != 2 || got[0].Message.Content != "Hey" || !got[1].Done || got[1].EvalCount != 12 || got[1].EvalDuration != 50100000 {
		t.Fatalf("%+v %v", got, err)
	}
	calls := got[1].Message.ToolCalls
	if len(calls) != 2 || calls[0].Function.Name != "find" || !reflect.DeepEqual(calls[0].Function.Arguments, map[string]any{"a": float64(12)}) || calls[1].Function.Name != "list" {
		t.Fatal(calls)
	}
	for _, parts := range [][]string{events[:4], {events[2], events[4]}, {`data: {"error":{"message":"do not leak"}}`}, {`data: {"choices":[{"finish_reason":"length"}]}`, events[4]}} {
		got, err := collect(parts)
		if err == nil || strings.Contains(err.Error(), "do not leak") {
			t.Fatal("expected safe stream error")
		}
		for _, c := range got {
			if c.Done || len(c.Message.ToolCalls) > 0 {
				t.Fatal("truncated tool call escaped")
			}
		}
	}
}
func TestNativeExclusiveLease(t *testing.T) {
	id := "gguf:test-lease"
	release, err := Acquire(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = exclusiveNative(id); err == nil {
		t.Fatal("mutating active model")
	}
	release()
	unlock, err := exclusiveNative(id)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err = Acquire(context.Background(), id); err == nil {
		t.Fatal("reading changing weights")
	}
}
func TestNativeLlamaIntegration(t *testing.T) {
	path := os.Getenv("REWIND_TEST_GGUF")
	if path == "" {
		t.Skip("set REWIND_TEST_GGUF and REWIND_LLAMA_SERVER for native inference")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	root := t.TempDir()
	t.Setenv("GGUF_MODEL_DIR", root)
	t.Setenv("ML_CONTROL_TOKEN", "isolated-integration")
	t.Setenv("OLLAMA_HOST", "http://127.0.0.1:1")
	t.Setenv("VISION_URL", "")
	t.Setenv("AUDIO_EVENTS_URL", "")
	api := httptest.NewServer(controlHandler(ctx))
	defer api.Close()
	t.Setenv("ML_CONTROL_URL", api.URL)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "import", "tiny.gguf"), b, 0600); err != nil {
		t.Fatal(err)
	}
	id := "gguf:tiny"
	if _, err = Request(ctx, "/v1/downloads", modeldownloads.Request{Action: "import", Model: id, Import: "tiny.gguf", AcceptLicense: true, OperationKey: "import-fixture"}); err != nil {
		t.Fatal(err)
	}
	var m modeldownloads.Installation
	for {
		m, err = modeldownloads.Lookup(id)
		if err == nil {
			break
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			t.Fatal(err)
		}
	}
	raw, err := Request(ctx, "/v1/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range InventoryRows(raw) {
		if row.Name == id && row.RuntimeID == "llama_cpp" && row.Revision == m.Digest && len(row.Assignments) > 0 {
			found = true
		}
	}
	if !found {
		t.Fatal("missing verified GGUF assignment in inventory")
	}
	in := ChatRequest{Model: m.ID, Messages: []Message{{Role: "user", Content: "Once upon a time"}}, Options: map[string]any{"temperature": 0, "num_ctx": 512, "num_gpu": -1, "reserve_mb": 3072, "num_predict": 256, "stop": []string{".", "!", "?"}}}
	in.ExpectedDigest = "stale"
	if _, err = Chat(ctx, in, nil); err == nil {
		t.Fatal("accepted stale model digest")
	}
	in.ExpectedDigest = m.Digest
	in.KeepAlive = 60
	defer UnloadIdleNative()
	var stats Chunk
	msg, err := Chat(ctx, in, func(c Chunk) error { stats = c; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Content) == 0 || !stats.Done || stats.EvalCount == 0 || stats.LoadDuration <= 0 || stats.EvalDuration <= 0 {
		t.Fatalf("incomplete inference result %+v", stats)
	}
	p := nativeResident.Load()
	if p == nil {
		t.Fatal("expected resident model")
	}
	pid := p.cmd.Process.Pid
	t.Logf("imported model and generated %d tokens with %s", stats.EvalCount, nativeBinary().version)
	err = withNative(ctx, m, in.Options, 0, func(p *nativeProcess) error {
		if pid != p.cmd.Process.Pid || p.loadDuration != 0 {
			return errors.New("reloaded warm native model")
		}
		return nil
	})
	if err != nil || nativeResident.Load() != nil {
		t.Fatalf("failed to unload: %v", err)
	}
}
