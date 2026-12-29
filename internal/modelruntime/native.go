package modelruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dustin/go-humanize"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/modeldownloads"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

var nativeID = regexp.MustCompile(`^gguf:[[:alnum:]][[:alnum:]_.-]{0,127}$`)

func IsGGUF(name string) bool { return plugin.LiveIngest() == nil && nativeID.MatchString(name) }

func nativeInfo(m modeldownloads.Installation) *ModelInfo {
	if m.NeedsRepair {
		return &ModelInfo{Digest: m.Digest, Capabilities: []string{}}
	}
	caps := []string{"completion", "tools"}
	if m.ProjectorPath != "" {
		caps = append(caps, "vision")
	}
	return &ModelInfo{Digest: m.Digest, Capabilities: caps}
}

func NativeModel(model string) (*ModelInfo, error) {
	m, err := modeldownloads.Lookup(model)
	if err != nil {
		return nil, err
	}
	if nativeBinary().path == "" {
		return nil, errors.New("llama.cpp unavailable, update the Rewind ML image")
	}
	return nativeInfo(m), nil
}

func nativeInventory(out map[string]any, details map[string]json.RawMessage, health map[string]string) {
	b := nativeBinary()
	loaded := ""
	contextSize := 0
	if p := nativeResident.Load(); p != nil && !p.exited() {
		loaded = p.id
		for i, arg := range p.args {
			if arg == "--ctx-size" && i+1 < len(p.args) {
				_, _ = fmt.Sscan(p.args[i+1], &contextSize)
			}
		}
	}
	health["llama_cpp"] = "unavailable"
	if b.path != "" {
		health["llama_cpp"] = "healthy"
	}
	out["llama_cpp"] = map[string]any{"available": b.path != "", "accelerated": b.accelerated, "version": b.version, "flags": b.flags, "health": health["llama_cpp"], "loaded": loaded, "context": contextSize}
	active := Active()
	rows := []InventoryRow{}
	for _, m := range modeldownloads.Installed() {
		info := nativeInfo(m)
		details[m.ID], _ = json.Marshal(info)
		state := "Installed"
		if loaded == m.ID {
			state = "Loaded"
		}
		if n := active[m.ID]; n > 0 {
			state = fmt.Sprintf("In use by %d", n)
		}
		if b.path == "" {
			state = "Runtime unavailable"
		}
		if m.NeedsRepair {
			state = "Needs repair"
		}
		rows = append(rows, InventoryRow{Missing: m.NeedsRepair, Name: m.ID, Runtime: "llama.cpp", RuntimeID: "llama_cpp", State: state, Size: humanize.Bytes(uint64(m.Size)), Revision: m.Digest, License: m.License, Capabilities: strings.Join(info.Capabilities, ", ")})
	}
	out["gguf"] = rows
}

var nativeDB atomic.Pointer[db.DatabaseConnection]

func registerNative(ctx context.Context, dbc *db.DatabaseConnection) {
	nativeDB.Store(dbc)
	modeldownloads.BeforeMutation = func(model string) (func(), error) {
		release, err := exclusiveNative(model)
		if err != nil {
			return nil, err
		}
		probe, end := context.WithTimeout(ctx, 15*time.Second)
		defer end()
		used, err := dbc.Queries(probe).AgentUsesModel(probe, model)
		if err == nil && used {
			err = errors.New("model is pinned by an active agent run")
		}
		if err == nil {
			err = unloadNative(probe, model)
		}
		if err != nil {
			release()
			return nil, err
		}
		return release, nil
	}
	modeldownloads.BeforeRemoval = func(model string) error {
		s, err := runtimecfg.Read(ctx, dbc)
		if err != nil {
			return err
		}
		if reason := modelRemovalBlocker(s, model); reason != "" {
			return errors.New(reason)
		}
		return nil
	}
	context.AfterFunc(ctx, func() {
		// HTTP shutdown may still be draining a request. Kill the child first
		// so a blocked stream cannot hold up process exit.
		if p := nativeResident.Load(); p != nil {
			_ = p.cmd.Process.Kill()
		}
		nativeSlot <- struct{}{}
		if p := nativeResident.Load(); p != nil {
			stopNative(p)
		}
		<-nativeSlot
		nativeDB.CompareAndSwap(dbc, nil)
	})
}

func exclusiveNative(model string) (func(), error) {
	leases.Lock()
	defer leases.Unlock()
	if leases.active[model] > 0 || leases.exclusive[model] {
		return nil, errors.New("model is in active use")
	}
	leases.exclusive[model] = true
	return func() { leases.Lock(); delete(leases.exclusive, model); leases.Unlock() }, nil
}

func nativeOptions(ctx context.Context, dbc *db.DatabaseConnection, overrides map[string]any) map[string]any {
	options := make(map[string]any)
	if dbc != nil {
		p := WorkspacePreferences(ctx, dbc)
		options["num_ctx"] = p.Context
		options["num_gpu"] = p.NumGPU
		options["reserve_mb"] = p.ReserveMB
		options["flash_attn"] = p.FlashAttn
		options["cache_type"] = p.CacheType
		options["cpu_moe"] = p.CPUMoE
	}
	maps.Copy(options, overrides)
	return options
}

func nativeOperation(ctx context.Context, dbc *db.DatabaseConnection, op *db.ModelOperation, progress func(any)) error {
	if op.Action == "unload" {
		return unloadNative(ctx, op.Model)
	}
	m, err := modeldownloads.Lookup(op.Model)
	if err != nil {
		return err
	}
	var opts map[string]any
	if len(op.Options) > 0 {
		if err := json.Unmarshal(op.Options, &opts); err != nil {
			return err
		}
	}
	opts = nativeOptions(ctx, dbc, opts)
	progress(map[string]any{"status": "loading", "model": op.Model})
	switch op.Action {
	case "load":
		return withNative(ctx, m, opts, -1, func(p *nativeProcess) error {
			progress(map[string]any{"status": "loaded", "revision": p.digest})
			return nil
		})
	case "test":
		opts["num_predict"] = 32
		opts["temperature"] = 0
		in := ChatRequest{Model: m.ID, ExpectedDigest: m.Digest, Messages: []Message{{Role: "user", Content: "Answer only with the word ready."}}, Options: opts, KeepAlive: 300}
		var text strings.Builder
		err := NativeChat(ctx, in, func(c Chunk) error { text.WriteString(c.Message.Content); return nil })
		if err != nil {
			return err
		}
		if strings.TrimSpace(text.String()) == "" {
			return errors.New("llama.cpp model test returned no text")
		}
		progress(map[string]any{"status": "verified", "tested_revision": m.Digest})
		return nil
	default:
		return errors.New("unsupported llama.cpp operation")
	}
}
