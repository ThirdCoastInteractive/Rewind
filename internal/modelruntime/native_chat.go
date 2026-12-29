package modelruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"thirdcoast.systems/rewind/internal/modeldownloads"
)

// OpenAIRequest translates the common chat format. Stable IDs allow resuming
// a saved conversation even though the Ollama transcript contains only names.
func OpenAIRequest(in ChatRequest) (map[string]any, error) {
	messages := make([]map[string]any, 0, len(in.Messages))
	pending := map[string][]string{}
	n := 0
	for _, m := range in.Messages {
		item := map[string]any{"role": m.Role, "content": m.Content}
		if len(m.Images) > 0 {
			parts := []any{map[string]any{"type": "text", "text": m.Content}}
			for _, img := range m.Images {
				if strings.HasPrefix(img, "data:") {
					_, img, _ = strings.Cut(img, ",")
				}
				b, err := base64.StdEncoding.DecodeString(img)
				mime := http.DetectContentType(b)
				if err != nil || (mime != "image/jpeg" && mime != "image/png" && mime != "image/webp") {
					return nil, errors.New("expected a base64 JPEG, PNG or WebP image")
				}
				parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:" + mime + ";base64," + img}})
			}
			item["content"] = parts
		}
		if len(m.ToolCalls) > 0 {
			calls := []any{}
			for _, tc := range m.ToolCalls {
				n++
				id := fmt.Sprintf("call_%06d", n)
				name := tc.Function.Name
				b, err := json.Marshal(tc.Function.Arguments)
				if err != nil {
					return nil, err
				}
				if tc.Function.Arguments == nil {
					b = []byte("{}")
				}
				pending[name] = append(pending[name], id)
				calls = append(calls, map[string]any{"type": "function", "id": id, "function": map[string]string{"name": name, "arguments": string(b)}})
			}
			item["tool_calls"] = calls
		}
		if m.Role == "tool" {
			ids := pending[m.ToolName]
			if len(ids) == 0 {
				return nil, errors.New("tool response without a matching tool invocation")
			}
			item["tool_call_id"] = ids[0]
			item["name"] = m.ToolName
			pending[m.ToolName] = ids[1:]
		}
		messages = append(messages, item)
	}
	body := map[string]any{"model": in.Model, "messages": messages, "stream": true}
	if len(in.Tools) > 0 {
		body["tools"] = in.Tools
	}
	for _, k := range []string{"temperature", "top_p", "stop", "seed", "frequency_penalty", "presence_penalty"} {
		if v, ok := in.Options[k]; ok {
			body[k] = v
		}
	}
	if v, ok := in.Options["num_predict"]; ok {
		body["max_tokens"] = v
	}
	if in.Format != nil {
		format := map[string]any{"type": "json_object"}
		if schema, ok := in.Format.(map[string]any); ok {
			format["schema"] = schema
		}
		body["response_format"] = format
	}
	return body, nil
}

type streamedCall struct {
	name string
	args strings.Builder
}

// OpenAIStream buffers tool arguments until the completion is confirmed.
// Truncated streams never execute even syntactically complete calls.
func OpenAIStream(r io.Reader, emit func(Chunk) error) error {
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 4096), 4<<20)
	calls := map[int]*streamedCall{}
	size := 0
	var count int
	var duration int64
	for scan.Scan() {
		data, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			result := Message{Role: "assistant"}
			for i := 0; i < len(calls); i++ {
				call := calls[i]
				if call == nil || call.name == "" {
					return errors.New("incomplete tool invocation")
				}
				var tc ToolCall
				tc.Function.Name = call.name
				args := call.args.String()
				if args == "" {
					args = "{}"
				}
				if json.Unmarshal([]byte(args), &tc.Function.Arguments) != nil || tc.Function.Arguments == nil {
					return errors.New("invalid tool arguments")
				}
				result.ToolCalls = append(result.ToolCalls, tc)
			}
			return emit(Chunk{Message: result, Done: true, EvalCount: count, EvalDuration: duration})
		}
		var event struct {
			Error   any `json:"error"`
			Timings struct {
				Count int     `json:"predicted_n"`
				MS    float64 `json:"predicted_ms"`
			} `json:"timings"`
			Usage struct {
				Count int `json:"completion_tokens"`
			} `json:"usage"`
			Choices []struct {
				Finish string `json:"finish_reason"`
				Delta  struct {
					Content string `json:"content"`
					Calls   []struct {
						Index    int                              `json:"index"`
						Function struct{ Name, Arguments string } `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &event) != nil || event.Error != nil {
			return errors.New("inference service returned a stream error")
		}
		if event.Usage.Count > 0 {
			count = event.Usage.Count
		}
		if event.Timings.Count > 0 {
			count = event.Timings.Count
			duration = int64(event.Timings.MS * 1e6)
		}
		if len(event.Choices) == 0 {
			continue
		}
		choice := event.Choices[0]
		switch choice.Finish {
		case "", "stop", "tool_calls":
		case "length":
			return errors.New("generation truncated, increase the model context or response budget")
		default:
			return errors.New("inference stopped before the reply was complete")
		}
		if choice.Delta.Content != "" {
			if err := emit(Chunk{Message: Message{Role: "assistant", Content: choice.Delta.Content}}); err != nil {
				return err
			}
		}
		for _, c := range choice.Delta.Calls {
			size += len(c.Function.Arguments) + len(c.Function.Name)
			if c.Index < 0 || c.Index >= 128 || size > 2<<20 {
				return errors.New("invalid or oversized tool invocation")
			}
			call := calls[c.Index]
			if call == nil {
				call = &streamedCall{}
				calls[c.Index] = call
			}
			call.name += c.Function.Name
			call.args.WriteString(c.Function.Arguments)
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	return errors.New("incomplete inference stream")
}

func nativeRequest(ctx context.Context, p *nativeProcess, in ChatRequest, emit func(Chunk) error) error {
	body, err := OpenAIRequest(in)
	if err != nil {
		return err
	}
	body["chat_template_kwargs"] = map[string]any{"enable_thinking": in.Think}
	for _, k := range []string{"top_k", "repeat_penalty", "min_p"} {
		if v, ok := in.Options[k]; ok {
			body[k] = v
		}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", p.url+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := nativeHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("llama.cpp inference HTTP %d, check model context size, tool template and image support", resp.StatusCode)
	}
	return OpenAIStream(resp.Body, func(c Chunk) error {
		if c.Done {
			c.LoadDuration = p.loadDuration.Nanoseconds()
		}
		return emit(c)
	})
}

// NativeChat runs inside the ML process after admission. The same lease
// protects the installation throughout lookup, loading and generation.
func NativeChat(ctx context.Context, in ChatRequest, emit func(Chunk) error) error {
	m, err := modeldownloads.Lookup(in.Model)
	if err != nil {
		return err
	}
	if in.ExpectedDigest != "" && in.ExpectedDigest != m.Digest {
		return errors.New("assigned model digest changed, start a new run")
	}
	if m.ProjectorPath == "" {
		for _, msg := range in.Messages {
			if len(msg.Images) > 0 {
				return errors.New("install the vision projector before submitting frames")
			}
		}
	}
	return withNative(ctx, m, nativeOptions(ctx, nativeDB.Load(), in.Options), in.KeepAlive, func(p *nativeProcess) error { return nativeRequest(ctx, p, in, emit) })
}

func streamNative(w http.ResponseWriter, ctx context.Context, in ChatRequest) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	encoder := json.NewEncoder(w)
	err := NativeChat(ctx, in, func(c Chunk) error {
		if err := encoder.Encode(c); err != nil {
			return err
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return nil
	})
	if err != nil {
		_ = encoder.Encode(Chunk{Error: err.Error()})
	}
}
