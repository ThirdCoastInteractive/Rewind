package editorial

import (
	"encoding/json"
	"fmt"
	"github.com/dustin/go-humanize"
	"math"
	"os"
	"slices"
	"strings"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/modeldownloads"
	"thirdcoast.systems/rewind/internal/modelruntime"
)

type modelEntry struct {
	ID              string                     `json:"id"`
	Name            string                     `json:"name"`
	Runtime         string                     `json:"runtime"`
	Description     string                     `json:"description"`
	License         string                     `json:"license"`
	Source          string                     `json:"source"`
	Variant         string                     `json:"variant"`
	Roles           []string                   `json:"roles"`
	Installed       bool                       `json:"installed"`
	Loaded          bool                       `json:"loaded"`
	Tested          bool                       `json:"tested"`
	RequiresLicense bool                       `json:"requires_license"`
	Revision        string                     `json:"revision"`
	Download        int64                      `json:"download_bytes"`
	Disk            int64                      `json:"disk_bytes"`
	RAM             int64                      `json:"ram_bytes"`
	VRAM            int64                      `json:"vram_bytes"`
	Fit             string                     `json:"compatibility"`
	Reason          string                     `json:"reason"`
	Repo            string                     `json:"repo,omitempty"`
	Projector       string                     `json:"projector,omitempty"`
	Engram          bool                       `json:"engram,omitempty"`
	Pin             string                     `json:"pin,omitempty"`
	Quality         int                        `json:"quality_rank"`
	Speed           float64                    `json:"tokens_per_second,omitempty"`
	Actions         []modelruntime.ModelAction `json:"actions,omitempty"`
	SlowStorage     bool                       `json:"slow_storage,omitempty"`
	NeedsRepair     bool                       `json:"needs_repair"`
	Device          string                     `json:"device,omitempty"`
	failed          bool
}
type inventory struct {
	Hardware modelruntime.Hardware       `json:"hardware"`
	Active   map[string]int              `json:"active"`
	Rows     []modelruntime.InventoryRow `json:"rows"`
	Health   map[string]string           `json:"health"`
	Vision   struct {
		Models []struct{ Name, Fingerprint string }
	} `json:"vision"`
	Audio struct {
		Models []struct{ Name, Fingerprint string }
	} `json:"audio_events"`
	Whisper  []struct{ Name, Revision, Device string } `json:"whisper"`
	External *modelruntime.External                    `json:"external_model"`
	Native   struct {
		Available, Accelerated bool
		Version                string
		Flags                  []string
	} `json:"llama_cpp"`
}

const qwenRepo = "unsloth/Qwen4-35B-A3B-GGUF"
const qwenPin = "3260a77d6f04ad2a5b227b1915b6a1d148140fad"
const gib = 1 << 30

func languageRoles(tools, vision bool) []string {
	roles := []string{"context", "discovery", "writing", "judgment", "review"}
	if tools {
		roles = append(roles, "assistant")
	}
	if vision {
		roles = append(roles, "thumbnail")
	}
	return roles
}
func baseCatalog() ([]modelEntry, error) {
	var entries []modelEntry
	for _, q := range []struct {
		variant string
		size    int64
		quality int
	}{{"UD-IQ4_XS", 20516282464, 94}, {"UD-Q3_K_XL", 19360743520, 87}, {"UD-Q4_K_M", 23664328800, 96}, {"UD-Q4_K_XL", 24719106144, 97}} {
		id := "gguf:qwen4-" + strings.ToLower(strings.ReplaceAll(q.variant, "_", "-"))
		entries = append(entries, modelEntry{ID: id, Name: "Qwen4 35B A3B", Runtime: "llama_cpp", Variant: q.variant, Description: "Extended editing and visual review. Includes the memory-mapped Engram shard and vision projector. Use fast local storage.", License: "Apache-2.0", Source: "https://huggingface.co/" + qwenRepo, Repo: qwenRepo, Projector: "mmproj-BF16.gguf", Engram: true, Pin: qwenPin, Download: q.size + 11520258240 + 902822144, Roles: languageRoles(true, true), Quality: q.quality})
	}
	for _, q := range []struct {
		id      string
		size    int64
		quality int
	}{{"qwen3.5:9b", 6600000000, 68}, {"qwen3.5:4b", 3400000000, 46}, {"qwen3.5:2b", 1900000000, 27}} {
		entries = append(entries, modelEntry{ID: q.id, Name: q.id, Runtime: "ollama", Download: q.size, Quality: q.quality, License: "Apache-2.0", Source: "https://ollama.com/library/" + q.id, Description: "Local assistant via Ollama. Test tool support after installation.", Roles: languageRoles(true, true)})
	}
	for i, id := range modelruntime.WhisperModels {
		size := map[string]int64{"tiny": 77691713, "base": 147951465, "small": 487601967, "medium": 1533763059, "large-v3": 3095033483, "large-v3-turbo": 1624555275}[id]
		entries = append(entries, modelEntry{ID: id, Name: "Whisper " + id, Runtime: "whisper", Download: size, Quality: 20 + 14*i, Source: "https://huggingface.co/ggerganov/whisper.cpp", License: "MIT", Roles: []string{"transcription"}, Description: "Speech transcription and caption timing."})
	}
	if path := os.Getenv("REWIND_MODEL_CATALOG_FILE"); path != "" {
		var local struct {
			Version int
			Models  []modelEntry
		}
		b, e := os.ReadFile(path)
		if e != nil || len(b) > 1<<20 || json.Unmarshal(b, &local) != nil || local.Version != 1 || len(local.Models) > 200 {
			return entries, fmt.Errorf("Cannot read the version 1 local catalog. Using built-in models.")
		}
		for _, m := range local.Models {
			if !modelruntime.IsGGUF(m.ID) || m.Repo == "" || m.Variant == "" || m.Download < 1 || m.Download > 1<<50 || slices.ContainsFunc(entries, func(x modelEntry) bool { return x.ID == m.ID }) {
				return entries, fmt.Errorf("Invalid or duplicate local GGUF entry. Check the catalog.")
			}
			entries = append(entries, modelEntry{ID: m.ID, Name: m.Name, Description: m.Description, Repo: m.Repo, Runtime: "llama_cpp", Source: "https://huggingface.co/" + m.Repo, License: m.License, Variant: m.Variant, Projector: m.Projector, Pin: m.Pin, Engram: m.Engram, Download: m.Download, Roles: languageRoles(true, m.Projector != ""), Quality: min(100, max(0, m.Quality))})
		}
	}
	return entries, nil
}

func findModel(list []modelEntry, name string) *modelEntry {
	for i := range list {
		if list[i].ID == name || strings.TrimSuffix(list[i].ID, ":latest") == strings.TrimSuffix(name, ":latest") {
			return &list[i]
		}
	}
	return nil
}
func buildCatalog(in inventory, store modeldownloads.Response, p modelruntime.Preferences, tests []M, operations []*db.ModelOperation) ([]modelEntry, error) {
	list, err := baseCatalog()
	for _, row := range in.Rows {
		m := findModel(list, row.Name)
		if m == nil {
			list = append(list, modelEntry{ID: row.Name, Name: row.Name, Runtime: row.RuntimeID, Description: row.Capabilities, License: row.License, Quality: 55, Roles: []string{}})
			m = &list[len(list)-1]
		}
		m.Actions = row.Actions
		m.Installed = !row.Missing
		m.Loaded = strings.HasPrefix(row.State, "Loaded") || strings.HasPrefix(row.State, "In use")
		m.Revision = row.Revision
		if size, e := humanize.ParseBytes(row.Size); e == nil && size > 0 {
			m.Download = int64(size)
		}
		switch row.RuntimeID {
		case "ollama", "llama_cpp":
			if m.Installed {
				m.Roles = []string{}
				if strings.Contains(row.Capabilities, "completion") {
					m.Roles = languageRoles(strings.Contains(row.Capabilities, "tools"), strings.Contains(row.Capabilities, "vision"))
				}
			}
		case "whisper":
			for _, v := range in.Whisper {
				if v.Name == m.ID {
					m.Device = v.Device
					m.Revision = v.Revision
				}
			}
		case "vision":
			for _, v := range in.Vision.Models {
				if v.Name == m.ID {
					m.Revision = v.Fingerprint
				}
			}
			if m.ID == "ViT-B-32__openai" {
				m.Roles = []string{"vision"}
			}
		case "audio_events":
			for _, v := range in.Audio.Models {
				if v.Name == m.ID {
					m.Revision = v.Fingerprint
				}
			}
			m.Roles = []string{"audio"}
		case "diarize":
			m.Roles = []string{"speakers"}
		}
	}
	for _, v := range store.Installed {
		if m := findModel(list, v.ID); m != nil {
			m.NeedsRepair = v.NeedsRepair
			if v.NeedsRepair {
				m.Installed = false
			}
			m.Download = v.Size
			m.Revision = v.Digest
			m.Engram = v.Engram
			if v.Repo != "" {
				m.Repo = v.Repo
				m.Source = "https://huggingface.co/" + v.Repo
				m.Variant = v.Quant
			}
		}
	}
	if ext := in.External; ext != nil {
		list = append(list, modelEntry{ID: ext.Name, Name: ext.Name, Runtime: "external", Roles: []string{"assistant"}, Installed: true, Revision: ext.Digest, Description: "External provider. Assistant messages and tool results leave this installation."})
	}
	for i := range list {
		m := &list[i]
		m.RequiresLicense = !m.Installed
		if m.Runtime != "ollama" && m.Runtime != "llama_cpp" && m.Runtime != "external" {
			evidence := M{"installed": m.Installed}
			modelEvidence(evidence, m.Runtime, m.ID, m.Revision, operations)
			m.Tested = evidence["tested"] == true
			if device := str(evidence["device"]); device != "" {
				m.Device = device
			}
		}
		seen := false
		for _, t := range tests {
			if t["model"] != m.ID || t["digest"] != m.Revision || t["fingerprint"] != in.Hardware.Fingerprint {
				continue
			}
			metrics, _ := t["metrics"].(map[string]any)
			if metrics["configuration"] != configuration(p) {
				continue
			}
			if t["status"] == "completed" && m.Speed == 0 {
				m.Speed, _ = metrics["tokens_per_second"].(float64)
			}
			if !seen && (t["status"] == "completed" || t["status"] == "failed") {
				seen = true
				m.Tested = (t["status"] == "completed" || metrics["compatible"] == true) && m.Installed
				m.failed = t["status"] == "failed"
			}
		}
		m.estimate(in, p)
	}
	return list, err
}

func (m *modelEntry) estimate(in inventory, p modelruntime.Preferences) {
	h := in.Hardware
	if m.NeedsRepair {
		m.Fit = "unsupported"
		m.Reason = "Repair missing or incomplete files."
		return
	}
	m.Fit = "unknown"
	m.Reason = "No reliable memory estimate. Test on this worker."
	if m.Runtime == "external" {
		m.Reason = "External service. Only assign if you agree to send assistant data."
		return
	}
	if m.Runtime == "ollama" && in.Health["ollama"] != "healthy" {
		m.Fit = "unsupported"
		m.Reason = "Ollama is unavailable."
		return
	}
	if m.Runtime == "llama_cpp" {
		if !in.Native.Available {
			m.Fit = "unsupported"
			m.Reason = "Install an ML image with llama.cpp."
			return
		}
		if m.Engram {
			for _, flag := range []string{"--load-mode", "--lazy-mode", "--override-tensor", "--mmproj"} {
				if !slices.Contains(in.Native.Flags, flag) {
					m.Fit = "unsupported"
					m.Reason = "Update llama.cpp for Qwen4 Engram and vision support."
					return
				}
			}
		}
	}
	m.Disk = m.Download
	if m.Download <= 0 {
		return
	}
	if !m.Installed && h.DiskTotal > 0 && uint64(m.Disk+gib) > h.DiskFree {
		m.Fit = "unsupported"
		m.Reason = "Insufficient disk space. Free space before installing."
		return
	}
	if m.Runtime == "ollama" && h.RemoteOllama {
		m.Reason = "The remote Ollama host has separate resources."
		return
	}
	// Conservative per-session working set. Engram is mapped on demand from SSD.
	working := m.Download + gib
	if m.Engram && m.Repo == qwenRepo {
		working -= 11520258240
	}
	if m.Runtime == "ollama" || m.Runtime == "llama_cpp" {
		kv := int64(p.Context) * 65536
		if m.Runtime == "llama_cpp" && p.CacheType != "f16" {
			kv /= 2
			if p.CacheType == "q4_0" {
				kv /= 2
			}
		}
		working += kv
	}
	var total, free int64
	if p.NumGPU != 0 && (m.Runtime != "llama_cpp" || in.Native.Accelerated) {
		for _, gpu := range h.GPUs {
			if gpu.Vendor == "NVIDIA" {
				total = max(total, int64(gpu.Total))
				free = max(free, int64(gpu.Free))
			}
		}
	}
	reserve := int64(p.ReserveMB) << 20
	budget := max(int64(0), free-reserve)
	if m.Loaded {
		budget = max(int64(0), total-reserve)
	}
	m.VRAM = min(working, budget)
	m.RAM = working - m.VRAM + gib
	if h.RAM == 0 {
		return
	}
	switch {
	case working+gib > int64(h.RAM)+max(int64(0), total-reserve):
		m.Fit = "unsupported"
		m.Reason = "Estimated memory exceeds the worker limit even with offload."
	case !m.Loaded && m.RAM > int64(h.Available):
		m.Fit = "busy"
		m.Reason = "Not enough free memory right now. Stop other tasks and scan again."
	case m.VRAM < working && total > 0:
		m.Fit = "offload"
		m.Reason = "Some weights need system memory. Expect slower responses."
	default:
		m.Fit = "fits"
		m.Reason = "Estimated to fit with the current memory reserve."
		if total == 0 {
			m.Reason = "Estimated to fit in system memory. CPU inference can be slow."
		}
	}
	if h.ReadBPS > 0 && m.Download >= 8*gib && m.Download/h.ReadBPS >= 120 {
		m.SlowStorage = true
		m.Reason += " The measured read speed suggests a slow first load. A local SSD can help."
	}
	if m.failed {
		m.Reason = "Latest test failed. Check Performance before assigning."
	}
}
func recommend(list []modelEntry, p modelruntime.Preferences, role string) []M {
	out := []M{}
	if p.Quality == "manual" {
		return out
	}
	roles := p.Tasks
	if role != "" {
		roles = []string{role}
	}
	for _, r := range roles {
		best := -math.MaxFloat64
		var pick *modelEntry
		for i, m := range list {
			if !slices.Contains(m.Roles, r) || m.Runtime == "external" || m.failed || m.Fit == "busy" || m.Fit == "unsupported" || m.Fit == "unknown" && !m.Tested {
				continue
			}
			size := float64(m.Download) / gib
			score := float64(m.Quality)
			switch p.Quality {
			case "balanced":
				score -= size * 0.55
				if m.SlowStorage {
					score -= 28
				}
				if m.Engram && m.Variant == "UD-IQ4_XS" {
					score += 7
				}
				if m.VRAM == 0 && size > 15 {
					score -= 32
				}
			case "fast", "responsive":
				score = score*.3 - size*3 + min(m.Speed, 80)
				if m.Fit == "offload" {
					score -= 45
				}
			case "minimal":
				score = -size
				if m.Installed {
					score += 10000
				}
			}
			if m.Fit == "offload" && p.Quality != "quality" {
				score -= 11
			}
			if m.Tested {
				score += 4
			}
			if score > best {
				best = score
				pick = &list[i]
			}
		}
		if pick != nil {
			why := pick.Reason
			if pick.Tested {
				why += " Passed local testing."
			} else {
				why += " Test before assigning."
			}
			if pick.Speed > 0 {
				why += fmt.Sprintf(" Measured %.1f tokens/s.", pick.Speed)
			}
			out = append(out, M{"role": r, "model": pick.ID, "reason": why})
		}
	}
	return out
}
