package modelruntime

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"thirdcoast.systems/rewind/internal/storage"
	"time"
)

type HardwareProfile struct {
	Arch        string            `json:"arch"`
	Physical    int               `json:"physical_cores"`
	Features    []string          `json:"features"`
	Compute     []string          `json:"compute"`
	DiskFree    uint64            `json:"disk_free"`
	DiskTotal   uint64            `json:"disk_total"`
	ReadBPS     int64             `json:"read_bps"`
	Fingerprint string            `json:"fingerprint"`
	Backends    map[string]string `json:"backends"`
}

func modelDir() string {
	if d := os.Getenv("GGUF_MODEL_DIR"); d != "" {
		return d
	}
	return "/models/gguf"
}

func enrichHardware(ctx context.Context, h *Hardware) {
	h.Arch = runtime.GOARCH
	h.Features = []string{}
	h.Compute = []string{}
	h.Backends = map[string]string{}
	raw, _ := os.ReadFile("/proc/cpuinfo")
	cores := map[string]bool{}
	for i, block := range strings.Split(string(raw), "\n\n") {
		var socket, core string
		for _, line := range strings.Split(block, "\n") {
			k, v, _ := strings.Cut(line, ":")
			v = strings.TrimSpace(v)
			switch strings.TrimSpace(k) {
			case "physical id":
				socket = v
			case "core id":
				core = v
			case "flags", "Features":
				if i == 0 {
					for _, flag := range strings.Fields(v) {
						switch flag {
						case "avx", "avx2", "avx512f", "fma", "asimd", "sve", "bf16", "avx512_bf16", "amx_tile":
							h.Features = append(h.Features, flag)
						}
					}
				}
			}
		}
		if core != "" {
			cores[socket+":"+core] = true
		}
	}
	if raw, e := os.ReadFile("/sys/fs/cgroup/cpu.max"); e == nil {
		var quota, period int
		if _, e = fmt.Sscan(string(raw), &quota, &period); e == nil && quota > 0 && period > 0 {
			h.CPUs = min(h.CPUs, (quota+period-1)/period)
		}
	}
	h.Physical = min(h.CPUs, len(cores))
	if v, err := storage.InspectVolume(modelDir()); err == nil {
		h.DiskFree = v.FreeBytes
		h.DiskTotal = v.TotalBytes
	}
	if len(h.GPUs) > 0 {
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if out, e := exec.CommandContext(c, "nvidia-smi", "--query-gpu=compute_cap,driver_version", "--format=csv,noheader").Output(); e == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				cc, driver, _ := strings.Cut(line, ",")
				h.Compute = append(h.Compute, cc)
				h.Backends["NVIDIA driver"] = strings.TrimSpace(driver)
			}
		}
	}
	for _, name := range []string{"ollama", "whisper-cli", "llama-server"} {
		if _, err := exec.LookPath(name); err == nil {
			h.Backends[name] = "installed"
		}
	}
	h.Fingerprint = HardwareFingerprint(*h)
}
func HardwareFingerprint(h Hardware) string {
	hash := sha256.New()
	fmt.Fprint(hash, h.Arch, h.CPUs, h.Physical, h.Features, h.RAM, h.Compute, h.Backends, h.RemoteOllama)
	for _, g := range h.GPUs {
		fmt.Fprint(hash, g.Vendor, g.Name, g.Total)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))[:24]
}

// A bounded sequential sample of existing weights. OS caching affects this estimate.
func measureRead(ctx context.Context) int64 {
	for _, dir := range []string{filepath.Join(modelDir(), "blobs"), whisperRoot(), filepath.Join(os.Getenv("OLLAMA_MODELS"), "blobs")} {
		if !filepath.IsAbs(dir) {
			continue
		}
		entries, _ := os.ReadDir(dir)
		for _, item := range entries {
			if ctx.Err() != nil {
				return 0
			}
			if !item.Type().IsRegular() {
				continue
			}
			info, e := item.Info()
			if e != nil || info.Size() < 16<<20 {
				continue
			}
			f, e := os.Open(filepath.Join(dir, item.Name()))
			if e != nil {
				continue
			}
			start := time.Now()
			n, e := io.CopyN(io.Discard, f, 16<<20)
			elapsed := time.Since(start)
			f.Close()
			if e == nil && elapsed > 0 {
				return int64(float64(n) / elapsed.Seconds())
			}
		}
	}
	return 0
}
