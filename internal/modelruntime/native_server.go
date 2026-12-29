package modelruntime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"thirdcoast.systems/rewind/internal/modeldownloads"
)

// A single private llama-server lives in rewind-ml. Serializing native model
// swaps prevents overlapping allocations even when concurrent jobs queue.
var nativeSlot = make(chan struct{}, 1)
var nativeResident atomic.Pointer[nativeProcess]
var nativeHTTP = &http.Client{
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type nativeProcess struct {
	id, digest, url, key string
	args                 []string
	cmd                  *exec.Cmd
	done                 chan struct{}
	timer                *time.Timer   // protected by nativeSlot
	loadDuration         time.Duration // cold start time for the first request only
}
type nativeRuntime struct {
	path, version string
	flags         []string
	accelerated   bool
}

func nativeEnv(exe string) []string {
	// The ML worker prepends Ollama libraries. Resolve the matching GGML first.
	libs := filepath.Dir(exe)
	if paths := os.Getenv("LD_LIBRARY_PATH"); paths != "" {
		libs += string(os.PathListSeparator) + paths
	}
	env := []string{"LD_LIBRARY_PATH=" + libs}
	for _, k := range []string{"PATH", "HOME", "SYSTEMROOT", "TEMP", "TMP", "CUDA_VISIBLE_DEVICES", "NVIDIA_VISIBLE_DEVICES", "HIP_VISIBLE_DEVICES", "ROCR_VISIBLE_DEVICES", "OMP_NUM_THREADS"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

var nativeBinary = sync.OnceValue(func() nativeRuntime {
	exe := os.Getenv("REWIND_LLAMA_SERVER")
	if exe == "" {
		exe = "llama-server"
	}
	path, err := exec.LookPath(exe)
	if err != nil {
		return nativeRuntime{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--help")
	cmd.Env = nativeEnv(path)
	help, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(help), "LLAMA_API_KEY") {
		return nativeRuntime{}
	}
	cmd = exec.CommandContext(ctx, path, "--version")
	cmd.Env = nativeEnv(path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nativeRuntime{}
	}
	v := nativeRuntime{path: path, flags: []string{}}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "version:") {
			v.version = strings.TrimSpace(strings.TrimPrefix(l, "version:"))
			break
		}
	}
	for _, flag := range []string{"--load-mode", "--lazy-mode", "--override-tensor", "--mmproj", "--n-cpu-moe", "--flash-attn", "--cache-type-k", "--cache-type-v", "--gpu-layers", "--fit-target", "draft-mtp"} {
		if strings.Contains(string(help), flag) {
			v.flags = append(v.flags, flag)
		}
	}
	cmd = exec.CommandContext(ctx, path, "--list-devices")
	cmd.Env = nativeEnv(path)
	if out, err := cmd.CombinedOutput(); err == nil {
		_, list, _ := strings.Cut(string(out), "Available devices:")
		for _, line := range strings.Split(list, "\n") {
			device, _, ok := strings.Cut(strings.TrimSpace(line), ":")
			if ok && device != "" && !strings.HasPrefix(device, "CPU") {
				v.accelerated = true
				break
			}
		}
	}
	return v
})

func nativeArgs(bin nativeRuntime, m modeldownloads.Installation, options map[string]any) ([]string, error) {
	if bin.path == "" {
		return nil, errors.New("llama.cpp unavailable, update the Rewind ML image and check diagnostics")
	}
	option := func(k, defaultValue string) string {
		if v, ok := options[k]; ok {
			return fmt.Sprint(v)
		}
		return defaultValue
	}
	integer := func(k string, lo, hi, def int) (int, error) {
		n, err := strconv.Atoi(option(k, strconv.Itoa(def)))
		if err != nil || n < lo || n > hi {
			return 0, fmt.Errorf("%s must be between %d and %d", k, lo, hi)
		}
		return n, nil
	}
	numCtx, err := integer("num_ctx", 512, 262144, 16384)
	if err != nil {
		return nil, err
	}
	gpu, err := integer("num_gpu", -1, 1024, -1)
	if err != nil {
		return nil, err
	}
	moe, err := integer("cpu_moe", 0, 1024, 0)
	if err != nil {
		return nil, err
	}
	flash := option("flash_attn", "auto")
	cache := option("cache_type", "f16")
	if flash == "" {
		flash = "auto"
	}
	if cache == "" || cache == "auto" {
		cache = "f16"
	}
	if !slices.Contains([]string{"auto", "on", "off"}, flash) {
		return nil, errors.New("invalid flash attention setting")
	}
	if !slices.Contains([]string{"f16", "q8_0", "q4_0"}, cache) {
		return nil, errors.New("invalid KV cache type")
	}
	if cache != "f16" && flash == "off" {
		return nil, errors.New("quantized KV cache requires flash attention")
	}
	gpuLayers := strconv.Itoa(gpu)
	if gpu == -1 {
		gpuLayers = "auto"
	}
	// The first numbered shard is passed unchanged so gguf_init_from_file can
	// discover adjacent split files in the verified installation directory.
	args := []string{"--model", m.ModelPath, "--alias", m.ID, "--jinja", "--no-webui", "--parallel", "1", "--ctx-size", strconv.Itoa(numCtx), "--gpu-layers", gpuLayers, "--flash-attn", flash, "--cache-type-k", cache, "--cache-type-v", cache}
	if gpu == -1 && slices.Contains(bin.flags, "--fit-target") {
		reserve, err := integer("reserve_mb", 0, 65536, 4096)
		if err != nil {
			return nil, err
		}
		args = append(args, "--fit", "on", "--fit-target", strconv.Itoa(reserve))
	}
	if m.Engram {
		for _, flag := range []string{"--load-mode", "--lazy-mode", "--override-tensor"} {
			if !slices.Contains(bin.flags, flag) {
				return nil, errors.New("update llama.cpp for Qwen4 memory-mapped Engram support")
			}
		}
		args = append(args, "--load-mode", "mmap", "--lazy-mode", "on", "--override-tensor", "per_layer_token_embd=CPU")
	} else if options["use_mmap"] == false && slices.Contains(bin.flags, "--load-mode") {
		args = append(args, "--load-mode", "none")
	}
	if m.ProjectorPath != "" {
		if !slices.Contains(bin.flags, "--mmproj") {
			return nil, errors.New("this llama.cpp build lacks vision projection")
		}
		args = append(args, "--mmproj", m.ProjectorPath)
	}
	if moe > 0 {
		if !slices.Contains(bin.flags, "--n-cpu-moe") {
			return nil, errors.New("this llama.cpp build lacks CPU expert offloading")
		}
		args = append(args, "--n-cpu-moe", strconv.Itoa(moe))
	}
	if options["mtp"] == true {
		if !slices.Contains(bin.flags, "draft-mtp") {
			return nil, errors.New("this llama.cpp build lacks multi-token prediction")
		}
		args = append(args, "--spec-type", "draft-mtp")
	}
	return args, nil
}

func (p *nativeProcess) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// stopNative runs only under nativeSlot, and waits for the OS to reclaim all
// mappings before the caller can swap, remove or roll back any files.
func stopNative(p *nativeProcess) {
	if p.timer != nil {
		p.timer.Stop()
	}
	nativeResident.CompareAndSwap(p, nil)
	if !p.exited() {
		_ = p.cmd.Process.Kill()
	}
	<-p.done
}

func launchNative(ctx context.Context, bin nativeRuntime, m modeldownloads.Installation, args []string) (*nativeProcess, error) {
	start := time.Now()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	_ = listener.Close()
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	p := &nativeProcess{id: m.ID, digest: m.Digest, args: args, url: "http://127.0.0.1:" + port, key: hex.EncodeToString(secret), done: make(chan struct{})}
	p.cmd = exec.Command(bin.path, append(slices.Clone(args), "--host", "127.0.0.1", "--port", port)...)
	p.cmd.Env = append(nativeEnv(bin.path), "LLAMA_API_KEY="+p.key)
	// Never pass credentials, prompts or server request logs to application logs.
	if err := p.cmd.Start(); err != nil {
		return nil, err
	}
	go func() { _ = p.cmd.Wait(); close(p.done) }()
	wait, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-wait.Done():
			stopNative(p)
			return nil, fmt.Errorf("llama.cpp startup: %w", wait.Err())
		case <-p.done:
			return nil, errors.New("llama.cpp stopped while loading weights, check available RAM, GPU offload, projector and runtime version")
		case <-ticker.C:
			probe, end := context.WithTimeout(wait, time.Second)
			req, _ := http.NewRequestWithContext(probe, "GET", p.url+"/health", nil)
			resp, err := nativeHTTP.Do(req)
			if err == nil {
				resp.Body.Close()
			}
			end()
			if err == nil && resp.StatusCode == 200 && !p.exited() {
				p.loadDuration = time.Since(start)
				return p, nil
			}
		}
	}
}

func withNative(ctx context.Context, m modeldownloads.Installation, options map[string]any, keepAlive int, run func(*nativeProcess) error) error {
	bin := nativeBinary()
	args, err := nativeArgs(bin, m, options)
	if err != nil {
		return err
	}
	select {
	case nativeSlot <- struct{}{}:
		defer func() { <-nativeSlot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p := nativeResident.Load()
	if p != nil && (p.exited() || p.digest != m.Digest || !slices.Equal(args, p.args)) {
		stopNative(p)
		p = nil
	}
	if p == nil {
		p, err = launchNative(ctx, bin, m, args)
		if err != nil {
			return err
		}
		nativeResident.Store(p)
	}
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	err = run(p)
	p.loadDuration = 0
	if err != nil || keepAlive == 0 || p.exited() {
		stopNative(p)
		return err
	}
	if keepAlive > 0 {
		var timer *time.Timer
		timer = time.AfterFunc(time.Duration(min(keepAlive, 86400))*time.Second, func() {
			nativeSlot <- struct{}{}
			defer func() { <-nativeSlot }()
			if nativeResident.Load() == p && p.timer == timer {
				stopNative(p)
			}
		})
		p.timer = timer
	}
	return nil
}

// UnloadIdleNative is opportunistic. Active inference and any model reserved
// for another worker always take precedence.
func UnloadIdleNative() {
	select {
	case nativeSlot <- struct{}{}:
		defer func() { <-nativeSlot }()
	default:
		return
	}
	if p := nativeResident.Load(); p != nil && Active()[p.id] == 0 {
		stopNative(p)
	}
}
func unloadNative(ctx context.Context, model string) error {
	if p := nativeResident.Load(); p == nil || p.id != model {
		return nil
	}
	select {
	case nativeSlot <- struct{}{}:
		defer func() { <-nativeSlot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if p := nativeResident.Load(); p != nil && p.id == model {
		stopNative(p)
	}
	return nil
}
