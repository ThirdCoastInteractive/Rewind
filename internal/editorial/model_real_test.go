//go:build realmodel

package editorial

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/modelruntime"
)

// TestRealModelBenchmark uses only synthetic content. It never calls the web
// app or database. The operator explicitly selects an installed local model.
func TestRealModelBenchmark(t *testing.T) {
	name := os.Getenv("REWIND_TEST_OLLAMA_MODEL")
	if name == "" {
		t.Skip("set REWIND_TEST_OLLAMA_MODEL to an installed Ollama tag")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	layers := -1
	if s := os.Getenv("REWIND_TEST_GPU_LAYERS"); s != "" {
		layers, err = strconv.Atoi(s)
		if err != nil || layers < 0 || layers > 256 {
			t.Fatal("invalid test GPU layer limit")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	ollama := func(ctx context.Context, path string, b []byte, out io.Writer) error {
		args := []string{"compose", "exec", "-T", "rewind-ml", "curl", "--max-time", "180", "--no-buffer", "-fsS", "-H", "Content-Type: application/json"}
		if b != nil {
			args = append(args, "-d", "@-")
		}
		args = append(args, "http://127.0.0.1:11434"+path)
		cmd := exec.CommandContext(ctx, "docker", args...)
		cmd.Dir = root
		cmd.Stdin = bytes.NewReader(b)
		cmd.Stdout = out
		return cmd.Run()
	}
	type models struct {
		Models []struct{ Name, Digest string }
	}
	query := func(path string) models {
		var b bytes.Buffer
		if err := ollama(ctx, path, nil, &b); err != nil {
			t.Fatal(err)
		}
		var v models
		if err := json.Unmarshal(b.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	var info modelruntime.ModelInfo
	for _, m := range query("/api/tags").Models {
		if m.Name == name {
			info.Digest = m.Digest
		}
	}
	if info.Digest == "" {
		t.Fatal("test model must already be installed")
	}
	if len(query("/api/ps").Models) != 0 {
		t.Skip("Ollama has resident models, leaving them undisturbed")
	}
	b, _ := json.Marshal(M{"model": name})
	var show bytes.Buffer
	if err := ollama(ctx, "/api/show", b, &show); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(show.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/model":
			_ = json.NewEncoder(w).Encode(info)
		case "/v1/chat":
			var req modelruntime.ChatRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != name || req.ExpectedDigest != info.Digest {
				http.Error(w, "unexpected benchmark model", 400)
				return
			}
			req.ExpectedDigest = ""
			req.KeepAlive = 15
			if runtime.GOOS == "windows" || os.Getenv("REWIND_MODEL_MMAP") == "false" {
				req.Options["use_mmap"] = false
			}
			if layers >= 0 {
				req.Options["num_gpu"] = layers
				req.Options["num_thread"] = 4
				req.Options["num_batch"] = 128
			}
			payload, _ := json.Marshal(req)
			w.Header().Set("Content-Type", "application/x-ndjson")
			var reply bytes.Buffer
			if err := ollama(r.Context(), "/api/chat", payload, io.MultiWriter(benchmarkWriter{w}, &reply)); err != nil {
				t.Logf("ollama request: %v", err)
			}
			var text strings.Builder
			scan := bufio.NewScanner(&reply)
			for scan.Scan() {
				var c modelruntime.Chunk
				if json.Unmarshal(scan.Bytes(), &c) == nil {
					text.WriteString(c.Message.Content)
				}
			}
			t.Logf("Synthetic response: %.512s", text.String())
		default:
			http.NotFound(w, r)
		}
	}))
	defer proxy.Close()
	t.Setenv("ML_CONTROL_URL", proxy.URL)
	cfg := benchmarkConfig{Preferences: modelruntime.Preferences{Context: 8192}, Tools: true}
	bench := &db.ModelBenchmark{Model: name, Digest: info.Digest, Level: "editorial"}
	metrics := M{}
	err = measureModel(ctx, bench, cfg, "The photographer waited beside the bridge until the fog lifted.", metrics)
	t.Logf("Synthetic benchmark %s: %v", name, metrics)
	if err != nil {
		t.Fatal(err)
	}
}

type benchmarkWriter struct{ http.ResponseWriter }

func (w benchmarkWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
	return n, err
}
