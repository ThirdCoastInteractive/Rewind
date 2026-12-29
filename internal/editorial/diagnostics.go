package editorial

import (
	"os"
	"runtime"
	"strconv"
	"strings"

	"thirdcoast.systems/rewind/internal/db"

	"thirdcoast.systems/rewind/internal/storage"
)

func memory() int64 {
	var n int64
	raw, _ := os.ReadFile("/proc/meminfo")
	if fields := strings.Fields(string(raw)); len(fields) > 1 && fields[0] == "MemTotal:" {
		n, _ = strconv.ParseInt(fields[1], 10, 64)
		n *= 1024
	}
	for _, path := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		b, _ := os.ReadFile(path)
		if lim, e := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); e == nil && lim > 0 && (n == 0 || lim < n) {
			n = lim
		}
	}
	return n
}

// Estimates for unquantized presets from the whisper.cpp model catalogue
// https://github.com/ggml-org/whisper.cpp/blob/master/models/README.md
// and memory table https://github.com/ggml-org/whisper.cpp#memory-usage .
// Allow the full large-model memory budget for Turbo as a conservative estimate.
var whisperEstimates = map[string]struct{ disk, ram int64 }{
	"tiny":           {75 << 20, 273_000_000},
	"base":           {142 << 20, 388_000_000},
	"small":          {466 << 20, 852_000_000},
	"medium":         {1536 << 20, 2_100_000_000},
	"large-v3":       {2970 << 20, 3_900_000_000},
	"large-v3-turbo": {1536 << 20, 3_900_000_000},
}

// Only a completed inference operation against the currently installed weights
// counts. A healthy runtime, loaded model or completed installation is insufficient.
func modelEvidence(row M, runtimeID, name, revision string, ops []*db.ModelOperation) {
	row["tested"], row["test_status"] = false, "unchecked"
	for _, op := range ops { // newest operation first
		if op.Runtime != runtimeID || strings.TrimSuffix(op.Model, ":latest") != strings.TrimSuffix(name, ":latest") {
			continue
		}
		progress := object(op.Progress)
		if _, ok := row["operation"]; !ok {
			row["operation"], row["status"] = op.Action, op.Status
			row["completed_bytes"], row["total_bytes"] = progress["completed"], progress["total"]
		}
		switch op.Action {
		case "install", "remove":
			return
		case "test":
			if op.Status != "completed" {
				row["test_status"] = op.Status
			} else if row["installed"] == true && revision != "" && progress["tested_revision"] == revision {
				row["tested"], row["test_status"], row["tested_at"] = true, "passed", op.UpdatedAt
				if device, ok := progress["tested_device"].(string); ok && device != "" {
					row["device"] = device
				}
			}
			return
		}
	}
}

func (r *request) diagnostics() (M, error) {
	if r.op == "test_agent_connection" {
		return M{"authenticated": true, "client": r.Identity, "editing": r.Write, "profile_write": r.Profiles, "version": Version, "external": !r.Human && !strings.HasPrefix(r.Identity, "local:")}, nil
	}
	mem := memory()
	out := M{"version": Version, "cpu_count": runtime.GOMAXPROCS(0), "arch": runtime.GOARCH, "os": runtime.GOOS, "memory_bytes": mem, "setup_preset": os.Getenv("REWIND_SETUP_PRESET"), "storage_target_gb": os.Getenv("REWIND_STORAGE_TARGET_GB"), "manual_editing": true,
		"presets": []M{{"name": "Lightweight", "description": "Cut and review recordings without downloading a model."}, {"name": "Recommended", "description": "Install Whisper for speech search and captions. CPU is supported."}, {"name": "Advanced", "description": "Add speaker, vision and local agent models. Test each model before use."}}}
	out["setup_agent"], _ = strconv.ParseBool(os.Getenv("REWIND_SETUP_AGENT"))
	if budget, e := storage.InspectMediaBudget(r); e == nil {
		out["media_budget"] = budget
	} else {
		out["media_budget_error"] = "Unable to measure the media limit. Check your recordings drive and folder access."
	}
	if mem > 0 && mem < 6<<30 {
		out["suggested_model"] = "base"
	} else {
		out["suggested_model"] = "large-v3-turbo"
	}
	if v, e := storage.InspectVolume(""); e == nil {
		out["free_bytes"] = v.FreeBytes
		out["total_bytes"] = v.TotalBytes
	} else {
		out["disk_status"] = "unavailable"
	}
	if r.q != nil {
		dashboard := *r
		dashboard.op = "get_model_workspace"
		if m, e := dashboard.models(); e == nil {
			out["hardware"] = m["hardware"]
			for _, rec := range m["recommendations"].([]M) {
				if rec["role"] == "transcription" {
					out["suggested_model"] = rec["model"]
				}
			}
			out["model_workspace"] = "/models"
			out["assignments"] = m["assignments"]
			out["recommendations"] = m["recommendations"]
			out["processing_warnings"] = m["warnings"]
			out["model_status"] = "inspected"
			hw, _ := m["hardware"].(M)
			if str(hw["fingerprint"]) == "" {
				out["model_status"] = "unchecked"
			}
			out["acceleration"] = "No accelerator visible to processing. Use CPU."
			if gpu, _ := hw["gpus"].([]any); len(gpu) > 0 {
				out["acceleration"] = "An accelerator is visible. Test the selected backend before using it."
			}
			cards, _ := m["catalog"].([]modelEntry)
			rows := []M{}
			for _, entry := range cards {
				v := object(data(entry))
				v["name"] = entry.ID
				v["test_status"] = "unchecked"
				if entry.Tested {
					v["test_status"] = "passed"
				}
				v["memory_bytes"] = entry.RAM + entry.VRAM
				if w, ok := whisperEstimates[entry.ID]; ok && entry.Runtime == "whisper" {
					v["memory_bytes"] = w.ram
					v["download_bytes"] = w.disk
				}
				v["estimate"] = true
				rows = append(rows, v)
			}
			out["available_models"] = rows
		} else {
			out["model_status"] = "unchecked"
			out["available_models"] = []M{}
		}
	} else {
		out["model_status"] = "unchecked"
		out["available_models"] = []M{}
		out["acceleration"] = "Processing hardware unchecked. CPU is supported."
		out["model_help"] = "Ask an administrator to check the processing service and model settings."
	}
	if r.Video != "" {
		v, e := r.media("get_video_readiness", M{"video_id": r.Video})
		if e != nil {
			return nil, e
		}
		out["video"] = v
	}
	return out, nil
}
