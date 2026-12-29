package editorial

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"slices"
	"strings"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/modeldownloads"
	"thirdcoast.systems/rewind/internal/modelruntime"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"time"
)

func fetchML(ctx context.Context, path string, a, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	b, e := modelruntime.Request(ctx, path, a)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, out)
}
func (r *request) savePreferences(p modelruntime.Preferences, patch runtimecfg.Snapshot) (M, error) {
	revision, e := r.q.SaveModelPreferences(r, &db.SaveModelPreferencesParams{Revision: r.Revision, UpdatedBy: r.User, Settings: data(p)})
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, Conflict
	}
	if e != nil {
		return nil, e
	}
	for k, v := range patch {
		if e = runtimecfg.Validate(k, v); e != nil {
			return nil, e
		}
		if _, e = r.q.SaveRuntimeSetting(r, &db.SaveRuntimeSettingParams{Key: k, Value: data(v), UpdatedBy: r.User}); e != nil {
			return nil, e
		}
	}
	return M{"revision": revision, "preferences": p, "role": r.Role, "model": r.Model}, nil
}
func (r *request) models() (M, error) {
	s, e := r.q.ModelWorkspaceState(r)
	if e != nil {
		return nil, e
	}
	p := modelruntime.DecodePreferences(s.Settings)
	if r.Role != "" && modelruntime.RoleSettings[r.Role] == "" {
		return nil, errors.New("unknown processing task")
	}
	if r.Preferences != nil {
		if r.op != "update_processing_preferences" && r.op != "get_model_recommendations" && r.op != "estimate_model_resources" {
			return nil, errors.New("unexpected preferences")
		}
		if e = p.Apply(data(r.Preferences)); e != nil {
			return nil, e
		}
	}
	if r.op == "assign_processing_model" && (r.Model == "off" && (r.Role == "audio" || r.Role == "speakers") || r.Model == "" && slices.Contains([]string{"writing", "review", "discovery", "thumbnail", "judgment"}, r.Role)) {
		return r.savePreferences(p, runtimecfg.Snapshot{modelruntime.RoleSettings[r.Role]: r.Model})
	}
	if r.op == "update_processing_preferences" {
		if len(r.Preferences) == 0 {
			return nil, errors.New("provide preferences")
		}
		return r.savePreferences(p, runtimecfg.Snapshot{"agent.context_tokens": p.Context, "gpu.reserve_mb": p.ReserveMB})
	}
	wait := modelruntime.WaitingReason(time.Now(), s, p)
	if r.op == "get_processing_schedule" {
		return M{"preferences": p, "revision": s.Revision, "waiting_reason": wait}, nil
	}
	if r.op == "cancel_model_benchmark" {
		k, err := r.q.CancelModelBenchmark(r, id(r.DownloadID))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, Conflict
		}
		return M{"id": k, "status": "cancelled"}, err
	}
	if r.op == "pause_model_download" || r.op == "resume_model_download" || r.op == "cancel_model_download" {
		if !strings.HasPrefix(r.Model, "gguf:") {
			switch r.op {
			case "pause_model_download":
				return r.controlOperation("paused", "queued", "running")
			case "resume_model_download":
				return r.controlOperation("queued", "paused", "failed", "interrupted")
			default:
				return r.controlOperation("cancelled", "running", "queued", "paused", "interrupted")
			}
		}
	}
	if r.op == "plan_model_download" || strings.HasPrefix(r.Model, "gguf:") && slices.Contains([]string{"install_model", "pause_model_download", "resume_model_download", "cancel_model_download", "repair_model_download", "prioritize_model_download", "import_model", "rollback_model", "remove_model"}, r.op) {
		return r.gguf(p)
	}
	var in inventory
	var store modeldownloads.Response
	warnings := []string{}
	if e = fetchML(r, "/v1/models", nil, &in); e != nil {
		if r.op != "get_model_workspace" && r.op != "browse_model_catalog" && r.op != "get_model_downloads" {
			return nil, errors.New("cannot reach the processing worker. Check rewind-ml and retry")
		}
		warnings = append(warnings, "The processing worker is offline. Start rewind-ml and scan again.")
	} else if e = fetchML(r, "/v1/downloads", modeldownloads.Request{Action: "list"}, &store); e != nil {
		warnings = append(warnings, "GGUF storage unavailable. Check the model volume and rewind-ml version.")
	}
	h := in.Hardware
	if r.op == "scan_processing_hardware" {
		if e = fetchML(r, "/v1/hardware", M{}, &h); e != nil {
			return nil, e
		}
	}
	if h.Backends == nil {
		h.Backends = map[string]string{}
	}
	if in.Native.Version != "" {
		h.Backends["llama.cpp"] = in.Native.Version
	}
	if h.Arch != "" {
		h.Fingerprint = modelruntime.HardwareFingerprint(h)
	}
	hw := object(data(h))
	hw["active"] = M{"recording": s.Recording, "encoding": s.Encoding != nil && *s.Encoding, "processing": s.Processing, "editing": s.Editing}
	if r.op == "scan_processing_hardware" {
		if h.Fingerprint == "" {
			return nil, errors.New("hardware scan unavailable")
		}
		return M{"hardware": hw}, r.q.SaveHardwareScan(r, &db.SaveHardwareScanParams{Hardware: data(hw), Fingerprint: h.Fingerprint, RequestedBy: r.User})
	}
	if r.op == "get_model_resource_usage" {
		return M{"hardware": hw, "active": in.Active, "waiting_reason": wait}, nil
	}
	in.Hardware = h
	if !in.Native.Accelerated && in.Native.Available {
		warnings = append(warnings, "llama.cpp is using CPU processing. GPU acceleration is unavailable to this worker.")
	}
	if h.RemoteOllama {
		warnings = append(warnings, "Ollama runs on another host. Its free memory and disk space are unknown.")
	}
	if len(h.GPUs) == 0 {
		warnings = append(warnings, "No GPU is visible to the worker. CPU inference may take longer.")
	}
	scans, e := r.q.HardwareHistory(r)
	if e != nil {
		return nil, e
	}
	history := []M{}
	for _, b := range scans {
		history = append(history, object(b))
	}
	if len(history) > 0 && history[0]["fingerprint"] == h.Fingerprint {
		hw["read_bps"] = history[0]["read_bps"]
		if speed, ok := history[0]["read_bps"].(float64); ok && speed > 0 {
			in.Hardware.ReadBPS = int64(speed)
			if speed < 100<<20 {
				warnings = append(warnings, "The model storage sample was slow. Large models may take several minutes to start. Use a local SSD for memory-mapped weights.")
			}
		}
	} else if len(history) > 0 {
		warnings = append(warnings, "Hardware or runtime changed. Rescan and retest your selected models.")
	}
	results, e := r.q.ModelBenchmarkHistory(r)
	if e != nil {
		return nil, e
	}
	tests := []M{}
	for _, b := range results {
		t := object(b)
		if !r.Models {
			delete(t, "error")
		}
		tests = append(tests, t)
	}
	if r.op == "compare_models" {
		ids := []string{}
		if r.Model != "" {
			ids = append(ids, r.Model)
		}
		var extra []string
		_ = json.Unmarshal(data(r.Options["models"]), &extra)
		ids = append(ids, extra...)
		subset := []M{}
		for _, test := range tests {
			if len(ids) == 0 || slices.Contains(ids, str(test["model"])) {
				subset = append(subset, test)
			}
		}
		return M{"benchmarks": subset, "fingerprint": h.Fingerprint, "configuration": configuration(p)}, nil
	}
	ops, e := r.q.ListModelOperations(r)
	if e != nil {
		return nil, e
	}

	downloads := []M{}
	for _, v := range store.Downloads {
		item := object(data(v))
		item["runtime"] = "llama_cpp"
		item["completed"] = v.CompletedBytes
		item["total"] = v.TotalBytes
		if !r.Models {
			delete(item, "error")
			delete(item, "file")
		}
		downloads = append(downloads, item)
	}
	for _, v := range ops {
		progress := object(v.Progress)
		item := M{"model": v.Model, "runtime": v.Runtime, "id": v.ID, "status": v.Status, "action": v.Action, "total": progress["total"], "completed": progress["completed"], "updated_at": v.UpdatedAt}
		if r.Models {
			item["error"] = progress["error"]
		}
		downloads = append(downloads, item)
	}
	if r.op == "get_model_downloads" {
		return M{"downloads": downloads, "history": store.History, "warnings": warnings}, nil
	}
	list, err := buildCatalog(in, store, p, tests, ops)
	if err != nil {
		warnings = append(warnings, err.Error())
	}
	assignments := map[string]string{}
	settings := runtimecfg.Defaults()
	saved, e := r.q.ListRuntimeSettings(r)
	if e != nil {
		return nil, e
	}
	for _, setting := range saved {
		var val any
		if json.Unmarshal(setting.Value, &val) == nil {
			settings[setting.Key] = val
		}
	}
	for role, key := range modelruntime.RoleSettings {
		assignments[role] = str(settings[key])
	}
	for _, role := range []string{"writing", "review", "discovery", "thumbnail"} {
		if assignments[role] == "" && !strings.HasPrefix(assignments["assistant"], "external:") {
			assignments[role] = assignments["assistant"]
		}
	}
	if assignments["judgment"] == "" {
		assignments["judgment"] = assignments["context"]
	}
	if r.op == "consult_processing_model" {
		return r.consult(list, assignments, p)
	}
	recs := recommend(list, p, r.Role)
	switch r.op {
	case "get_model_workspace":
		return M{"admin": r.Models, "catalog_version": 1, "catalog": list, "hardware": hw, "preferences": p, "revision": s.Revision, "recommendations": recs, "assignments": assignments, "downloads": downloads, "benchmarks": tests, "active": in.Active, "warnings": warnings, "waiting_reason": wait, "scans": history, "history": store.History}, nil
	case "browse_model_catalog":
		if r.Role != "" {
			list = slices.DeleteFunc(list, func(m modelEntry) bool { return !slices.Contains(m.Roles, r.Role) })
		}
		return M{"catalog": list[min(r.Offset, len(list)):min(len(list), r.Offset+r.Limit)], "total": len(list), "warnings": warnings}, nil
	case "get_model_recommendations":
		return M{"recommendations": recs, "preferences": p, "warnings": warnings, "assignments": assignments}, nil
	}
	m := findModel(list, r.Model)
	if m == nil && r.op == "install_model" && strings.Contains(r.Model, ":") && !strings.HasPrefix(r.Model, "external:") {
		m = &modelEntry{ID: r.Model, Runtime: "ollama"}
	}
	if m == nil {
		return nil, Missing
	}
	switch r.op {
	case "get_model_details", "estimate_model_resources":
		var checks []M
		for _, t := range tests {
			if t["model"] == m.ID {
				checks = append(checks, t)
			}
		}
		return M{"model": m, "benchmarks": checks, "preferences": p}, nil
	case "assign_processing_model":
		if !m.Installed || !m.Tested || !slices.Contains(m.Roles, r.Role) || m.Fit == "unsupported" {
			return nil, errors.New("install a compatible model and pass a test with these settings before assigning it")
		}
		if m.Runtime == "external" && r.Options["allow_external"] != true {
			return nil, errors.New("external processing requires explicit consent")
		}
		patch := runtimecfg.Snapshot{modelruntime.RoleSettings[r.Role]: m.ID}
		if r.Role == "judgment" {
			patch["clip_judgment.provider"] = "ollama"
		}
		return r.savePreferences(p, patch)
	case "test_model", "benchmark_model":
		if !m.Installed {
			return nil, errors.New("install the model first")
		}
		if m.Runtime == "ollama" || m.Runtime == "llama_cpp" || m.Runtime == "external" {
			return r.queueBenchmark(m, h, p)
		}
		if r.op == "benchmark_model" {
			return nil, errors.New("use test_model for this runtime")
		}
	}
	action, _, _ := strings.Cut(r.op, "_")
	if action == "install" && r.Options["accept_license"] != true {
		return nil, errors.New("review and accept the model license")
	}
	if action == "remove" && slices.ContainsFunc(p.Tasks, func(role string) bool { return assignments[role] == m.ID }) {
		return nil, errors.New("change assigned defaults before removing weights")
	}
	if action == "install" && m.Fit == "unsupported" {
		return nil, errors.New(m.Reason)
	}
	op, e := modelruntime.Queue(r, r.q, r.User, m.Runtime, m.ID, action, M{"accept_license": r.Options["accept_license"] == true})
	if e != nil {
		return nil, e
	}
	return M{"id": op.ID, "status": op.Status, "model": op.Model}, nil
}
func (r *request) controlOperation(next string, prev ...string) (M, error) {
	k, e := r.q.ControlModelOperation(r, &db.ControlModelOperationParams{ID: id(r.DownloadID), Next: next, Previous: prev})
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, Conflict
	}
	return M{"id": k, "status": next}, e
}
func (r *request) gguf(p modelruntime.Preferences) (M, error) {
	action, _, _ := strings.Cut(r.op, "_")
	var a modeldownloads.Request
	if err := json.Unmarshal(data(r.Options), &a); err != nil {
		return nil, err
	}
	a.Action = action
	a.ID = r.DownloadID
	a.Model = r.Model
	a.OperationKey = fmt.Sprintf("%x", sha256.Sum256([]byte(r.Identity+"\x00"+r.Key)))
	a.Import = str(r.Options["source"])
	if v, ok := r.Options["bandwidth_mbps"]; ok {
		if err := json.Unmarshal(data(v), &p.Bandwidth); err != nil || p.Bandwidth < 0 || p.Bandwidth > 10000 {
			return nil, errors.New("invalid bandwidth limit")
		}
	}
	a.Bandwidth = int64(p.Bandwidth) * 125000
	catalog, _ := baseCatalog()
	if findModel(catalog, r.Model) != nil && (action == "import" || a.Import != "") {
		return nil, errors.New("choose a unique model identifier for local imports")
	}
	if m := findModel(catalog, r.Model); m != nil && m.Runtime == "llama_cpp" && (action == "install" || action == "plan") {
		a.Repo = m.Repo
		a.Quant = m.Variant
		a.Engram = m.Engram
		a.Projector = m.Projector
		if a.Revision == "" {
			a.Revision = m.Pin
		}
	}
	if !modelruntime.IsGGUF(r.Model) {
		return nil, errors.New("choose a gguf: model identifier")
	}
	var out modeldownloads.Response
	if err := fetchML(r, "/v1/downloads", a, &out); err != nil {
		return nil, err
	}
	return M{"plan": out.Plan, "download": out.Download, "model": r.Model, "action": action}, nil
}

func (r *request) consult(list []modelEntry, assign map[string]string, p modelruntime.Preferences) (M, error) {
	if !slices.Contains([]string{"discovery", "writing", "judgment", "review", "thumbnail"}, r.Role) {
		return nil, errors.New("choose an editorial task")
	}
	prompt := strings.TrimSpace(str(r.Options["prompt"]))
	if prompt == "" || len(prompt) > 64000 {
		return nil, errors.New("provide a prompt of up to 64000 bytes")
	}
	var images []string
	if err := json.Unmarshal(data(r.Options["images"]), &images); err != nil {
		return nil, err
	}
	if r.Role == "thumbnail" && len(images) == 0 {
		return nil, errors.New("provide base64 images for thumbnail evaluation")
	}
	for i, k := range []string{r.Role, "assistant"} {
		m := findModel(list, assign[k])
		if m == nil || m.Runtime == "external" || !m.Tested || !slices.Contains(m.Roles, r.Role) || i > 0 && !p.AllowAlternate {
			continue
		}
		ctx, cancel := context.WithTimeout(r, 3*time.Minute)
		result, err := modelruntime.Chat(ctx, modelruntime.ChatRequest{Model: m.ID, ExpectedDigest: m.Revision, Stream: true, Messages: []modelruntime.Message{{Role: "user", Content: prompt, Images: images}}, Options: M{"num_ctx": p.Context, "num_predict": 2048}}, nil)
		cancel()
		if err != nil {
			return nil, err
		}
		return M{"model": m.ID, "response": result.Content, "used_alternate": i > 0}, nil
	}
	return nil, errors.New("choose and test a compatible local model for this task")
}
