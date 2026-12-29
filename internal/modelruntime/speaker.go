package modelruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// StartSpeakerRuntime belongs to cmd/ml, which owns the Python lifecycle.
// Only explicit installation or verification can invoke this while disabled.
var StartSpeakerRuntime func(context.Context) error

func speakerInventory(ctx context.Context, health map[string]string) InventoryRow {
	row := InventoryRow{Name: diarize.ModelNemotron3, Runtime: "Speaker diarization", RuntimeID: "diarize", State: "Not installed", Missing: true, License: "OpenMDW-1.1", Capabilities: "Speaker separation"}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	models, err := diarize.FromEnv().Models(probe)
	if err == nil {
		health["diarize"] = "healthy"
		if rev, ok := diarize.Ready(models.Models, row.Name); ok && rev != "" {
			row.Revision = rev
			row.Missing = false
			row.State = "Installed"
		}
		return row
	}
	health["diarize"] = "offline"
	// A restart with speaker analysis disabled leaves the sidecar asleep. Read
	// only local metadata so the operator can verify an existing install.
	root := os.Getenv("DIARIZE_MODEL_DIR")
	if root == "" {
		return row
	}
	dir := filepath.Join(root, row.Name)
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return row
	}
	var manifest struct {
		Name, Fingerprint string
		Files             map[string]struct{ Size int64 }
	}
	if json.Unmarshal(raw, &manifest) != nil || manifest.Name != row.Name || len(manifest.Fingerprint) != 64 {
		return row
	}
	for _, file := range []string{"processor_config.json", "config.json", "model.safetensors"} {
		st, err := os.Stat(filepath.Join(dir, file))
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() != manifest.Files[file].Size {
			return row
		}
	}
	row.Revision = manifest.Fingerprint
	row.State = "Installed · test to verify"
	row.Missing = false
	return row
}

func speakerOperation(ctx context.Context, op *db.ModelOperation, progress func(any)) error {
	if plugin.LiveIngest() != nil || op.Model != diarize.ModelNemotron3 || (op.Action != "install" && op.Action != "test") {
		return errors.New("unsupported speaker model operation")
	}
	if op.Action == "install" {
		var opts map[string]any
		if json.Unmarshal(op.Options, &opts) != nil || opts["accept_license"] != true {
			return errors.New("accept the OpenMDW-1.1 license before installing the speaker model")
		}
	}
	if StartSpeakerRuntime != nil {
		progress(map[string]any{"status": "starting speaker runtime"})
		if err := StartSpeakerRuntime(ctx); err != nil {
			return err
		}
	}
	progress(map[string]any{"status": op.Action, "model": op.Model})
	if err := sidecarModelOperation(ctx, op, "DIARIZE_URL", "DIARIZE_TOKEN", progress); err != nil {
		return err
	}
	if op.Action == "install" {
		models, err := diarize.FromEnv().Models(ctx)
		if err != nil {
			return err
		}
		revision, ok := diarize.Ready(models.Models, op.Model)
		if !ok || revision == "" {
			return errors.New("speaker model installation did not verify")
		}
		progress(map[string]any{"status": "installed", "revision": revision})
	}
	return nil
}

func speakerDevice(ctx context.Context) string {
	if runtimecfg.String(ctx, "diarize.device") == "cuda" {
		return "cuda"
	}
	return "cpu"
}
