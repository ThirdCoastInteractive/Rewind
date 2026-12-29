package editorial

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/modeldownloads"
	"thirdcoast.systems/rewind/internal/modelruntime"
	"time"
)

func workstation() inventory {
	var i inventory
	i.Hardware = modelruntime.Hardware{CPUs: 12, RAM: 32 * gib, Available: 20 * gib, GPUs: []modelruntime.Device{{Vendor: "NVIDIA", Name: "Titan", Total: 24 * gib, Free: 13 * gib}}}
	i.Hardware.Arch = "amd64"
	i.Hardware.DiskTotal = 240 * gib
	i.Hardware.DiskFree = 80 * gib
	i.Health = map[string]string{"ollama": "healthy"}
	i.Native.Accelerated = true
	i.Native.Available = true
	i.Native.Flags = []string{"--override-tensor", "--lazy-mode", "--load-mode", "--mmproj"}
	return i
}
func TestHardwareRecommendations(t *testing.T) {
	t.Setenv("REWIND_MODEL_CATALOG_FILE", "")
	i := workstation()
	p := modelruntime.DecodePreferences(nil)
	p.ReserveMB = 4096
	const target = "gguf:qwen4-ud-iq4-xs"
	build := func() []modelEntry {
		v, e := buildCatalog(i, modeldownloads.Response{}, p, nil, nil)
		require.NoError(t, e)
		return v
	}
	v := build()
	m := findModel(v, target)
	require.EqualValues(t, 32939362848, m.Download)
	require.Equal(t, "offload", m.Fit)
	require.EqualValues(t, 9*gib, m.VRAM)
	require.Equal(t, target, recommend(v, p, "assistant")[0]["model"])
	i.Hardware.ReadBPS = 20 << 20
	require.True(t, findModel(build(), target).SlowStorage)
	require.NotEqual(t, target, recommend(build(), p, "assistant")[0]["model"])
	i.Hardware.ReadBPS = 0
	p.Quality = "fast"
	require.NotEqual(t, target, recommend(build(), p, "assistant")[0]["model"])
	p.Quality = "manual"
	require.Empty(t, recommend(v, p, "assistant"))
	p.Quality = "quality"
	i.Hardware.DiskFree = 2 * gib
	require.Equal(t, "unsupported", findModel(build(), target).Fit)
	i = workstation()
	i.Native.Flags = nil
	require.Equal(t, "unsupported", findModel(build(), target).Fit)
	i = workstation()
	i.Native.Accelerated = false
	require.Zero(t, findModel(build(), target).VRAM)
	i.Hardware.RAM = 8 * gib
	require.Equal(t, "unsupported", findModel(build(), target).Fit)
	i = workstation()
	i.Hardware.Available = 1
	require.Equal(t, "busy", findModel(build(), target).Fit)
	i.Hardware.RAM = 0
	require.Equal(t, "unknown", findModel(build(), target).Fit)
}
func TestModelAuthority(t *testing.T) {
	a := Actor{User: id("01234567-89ab-cdef-0123-456789abcdef"), Identity: "token:test", Write: true, Profiles: true}
	for op, spec := range Catalog {
		if spec.Group != "models" || !spec.Write || op == "consult_processing_model" {
			continue
		}
		_, err := new(Service).Run(t.Context(), a, op, Input{Key: "k"})
		require.ErrorIs(t, err, Denied, op)
	}
}
func TestModelWorkspaceLeasesAndProof(t *testing.T) {
	svc, a, _ := editorialFixture(t)
	a.Models = true
	ctx := t.Context()
	q := svc.DB.Queries(ctx)
	i := workstation()
	name := "fixture:" + a.User.String()
	i.Rows = []modelruntime.InventoryRow{{Name: name, RuntimeID: "ollama", Revision: "r1", Capabilities: "completion, tools", Size: "2 GB"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/models":
			_ = enc.Encode(i)
		case "/v1/downloads":
			_ = enc.Encode(modeldownloads.Response{})
		case "/v1/model":
			_ = enc.Encode(modelruntime.ModelInfo{Digest: "r1", Capabilities: []string{"tools", "completion"}})
		case "/v1/hardware":
			_ = enc.Encode(i.Hardware)
		case "/v1/chat":
			var in modelruntime.ChatRequest
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.ExpectedDigest != "r1" {
				http.Error(w, "digest", 409)
				return
			}
			m := modelruntime.Message{Role: "assistant", Content: "READY"}
			if len(in.Tools) > 0 {
				var call modelruntime.ToolCall
				call.Function.Name = "inspect_range"
				call.Function.Arguments = M{"start": 12, "end": 96}
				m.ToolCalls = []modelruntime.ToolCall{call}
			} else if len(in.Messages) > 1 {
				m.Content = "cobalt"
			}
			if in.Format != nil {
				m.Content = `{"start":20,"end":140,"title":"A Question"}`
				if len(in.Messages) > 1 {
					m.Content = strings.Replace(m.Content, "20", "15", 1)
				}
			}
			_ = enc.Encode(modelruntime.Chunk{Message: m, Done: true, EvalCount: 12, EvalDuration: 1000000000})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("ML_CONTROL_URL", server.URL)
	call := func(op string, in Input) M {
		t.Helper()
		v, e := svc.Run(ctx, a, op, in)
		require.NoError(t, e, op)
		return v
	}
	view := call("get_model_workspace", Input{})
	rev := view["revision"].(int64)
	require.False(t, findModel(view["catalog"].([]modelEntry), name).Tested)
	assign := Input{Model: name, Role: "writing", Revision: rev, Key: "assign"}
	_, err := svc.Run(ctx, a, "assign_processing_model", assign)
	require.Error(t, err)
	b := Input{Model: name, Level: "editorial", Key: "measure"}
	x := call("benchmark_model", b)
	require.Equal(t, str(x["id"]), str(call("benchmark_model", b)["id"]))
	item, err := q.ClaimModelBenchmark(ctx)
	require.NoError(t, err)
	require.Equal(t, name, item.Model)
	n, err := q.HeartbeatModelBenchmark(ctx, &db.HeartbeatModelBenchmarkParams{ID: item.ID, Lease: a.User})
	require.NoError(t, err)
	require.Zero(t, n)
	runBenchmark(ctx, q, item)
	view = call("get_model_workspace", Input{})
	require.True(t, findModel(view["catalog"].([]modelEntry), name).Tested, view["benchmarks"])
	out := call("assign_processing_model", assign)
	require.Equal(t, rev+1, out["revision"])
	assign.Key = "stale"
	_, err = svc.Run(ctx, a, "assign_processing_model", assign)
	require.ErrorIs(t, err, Conflict)
	consult := call("consult_processing_model", Input{Key: "ask", Role: "writing", Options: M{"prompt": "suggest a title"}})
	require.Equal(t, name, consult["model"])
	call("assign_processing_model", Input{Model: "", Role: "writing", Key: "inherit", Revision: rev + 1})
	b.Key = "measure2"
	x = call("benchmark_model", b)
	call("cancel_model_benchmark", Input{Key: "cancel", DownloadID: str(x["id"])})
	group := call("compare_models", Input{Model: name})
	require.Equal(t, "cancelled", group["benchmarks"].([]M)[0]["status"])
	require.Equal(t, "completed", group["benchmarks"].([]M)[1]["status"])
}
func TestModelProofIsConfigurationBound(t *testing.T) {
	i := workstation()
	p := modelruntime.DecodePreferences(nil)
	i.Hardware.Fingerprint = "origin"
	i.Rows = []modelruntime.InventoryRow{{Name: "test", RuntimeID: "ollama", Revision: "r1", Capabilities: "completion, tools"}}
	tests := []M{{"model": "test", "digest": "r1", "status": "completed", "fingerprint": "origin", "metrics": M{"configuration": configuration(p)}}}
	verified := func() bool {
		list, _ := buildCatalog(i, modeldownloads.Response{}, p, tests, nil)
		return findModel(list, "test").Tested
	}
	require.True(t, verified())
	i.Hardware.Observed = time.Now()
	require.True(t, verified())
	p.Context++
	require.False(t, verified())
	p.Context--
	i.Hardware.Fingerprint = "changed"
	require.False(t, verified())
	i.Hardware.Fingerprint = "origin"
	i.Rows[0].Revision = "r2"
	require.False(t, verified())
}
