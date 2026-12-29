package modelruntime

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"thirdcoast.systems/rewind/pkg/plugin"
	"time"
)

// Only the operator can configure a provider. Neither the URL nor credentials
// are supplied by a client or serialized with model inventory or chat history.
type External struct {
	ModelInfo
	Name     string `json:"name"`
	endpoint string
}

func externalModel() *External {
	if plugin.LiveIngest() != nil {
		return nil
	}
	base := strings.TrimRight(os.Getenv("REWIND_OPENAI_BASE_URL"), "/")
	name := strings.TrimSpace(os.Getenv("REWIND_OPENAI_MODEL"))
	u, err := url.Parse(base)
	if name == "" || len(name) > 160 || err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return nil
	}
	return &External{ModelInfo: ModelInfo{Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(base+"\n"+name))), Capabilities: []string{"completion", "tools"}}, Name: "external:" + name, endpoint: base + "/chat/completions"}
}
func serveExternal(w http.ResponseWriter, r *http.Request, in ChatRequest) {
	ext := externalModel()
	if ext == nil || in.Model != ext.Name || in.ExpectedDigest != "" && in.ExpectedDigest != ext.Digest {
		http.Error(w, "external provider changed or unavailable", 409)
		return
	}
	release, e := Acquire(r.Context(), in.Model)
	if e != nil {
		http.Error(w, "provider busy", 429)
		return
	}
	defer release()
	in.Model = strings.TrimPrefix(in.Model, "external:")
	body, e := OpenAIRequest(in)
	if e != nil {
		http.Error(w, "invalid chat", 400)
		return
	}
	b, e := json.Marshal(body)
	if e != nil {
		http.Error(w, "invalid payload", 400)
		return
	}
	req, e := http.NewRequestWithContext(r.Context(), "POST", ext.endpoint, bytes.NewReader(b))
	if e != nil {
		http.Error(w, "invalid provider configuration", 503)
		return
	}
	if file := os.Getenv("REWIND_OPENAI_KEY_FILE"); file != "" {
		key, e := os.ReadFile(file)
		if e != nil || len(bytes.TrimSpace(key)) == 0 {
			http.Error(w, "check the provider key file", 503)
			return
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(key)))
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		http.Error(w, "provider unreachable", 503)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		http.Error(w, fmt.Sprintf("provider rejected inference (HTTP %d)", resp.StatusCode), 502)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	e = OpenAIStream(resp.Body, func(c Chunk) error {
		err := enc.Encode(c)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return err
	})
	if e != nil {
		_ = enc.Encode(Chunk{Error: "provider chat interrupted or incompatible"})
	}
}
