package modelruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestSpeakerWorkflow(t *testing.T) {
	t.Setenv("DIARIZE_MODEL_DIR", t.TempDir())
	t.Setenv("DIARIZE_URL", "")
	t.Setenv("DIARIZE_TOKEN", "synthetic")
	old := StartSpeakerRuntime
	defer func() { StartSpeakerRuntime = old }()
	ctx := t.Context()
	starts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic" {
			http.Error(w, "missing bearer", 401)
			return
		}
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"models":[{"name":"nemotron-3","ready":true,"fingerprint":"verified"}]}`)
			return
		}
		var req struct{ Model, Action, Device string }
		if r.URL.Path != "/v1/models/manage" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "nemotron-3" || req.Device == "" {
			http.Error(w, "request mismatch", 400)
			return
		}
		if req.Action == "test" {
			fmt.Fprint(w, `{"inference":true,"fingerprint":"verified","device":"cpu"}`)
			return
		}
		fmt.Fprint(w, "{}")
	}))
	defer srv.Close()
	StartSpeakerRuntime = func(context.Context) error { starts++; t.Setenv("DIARIZE_URL", srv.URL); return nil }
	inventory := func() InventoryRow {
		raw, _ := json.Marshal(map[string]any{"diarize": speakerInventory(ctx, map[string]string{})})
		rows := InventoryRows(raw)
		if len(rows) != 1 {
			t.Fatalf("speaker inventory: %+v", rows)
		}
		return rows[0]
	}
	row := inventory()
	if !row.Missing || len(row.Assignments) != 0 || len(row.Actions) != 1 || !row.Actions[0].RequiresLicense || starts != 0 {
		t.Fatalf("unexpected startup: %+v", row)
	}
	var event map[string]any
	progress := func(v any) { event = v.(map[string]any) }
	op := &db.ModelOperation{Model: row.Name, Runtime: row.RuntimeID, Action: "install"}
	if err := speakerOperation(ctx, op, progress); err == nil || starts != 0 {
		t.Fatal("installed without permission")
	}
	op.Options = []byte(`{"accept_license":true}`)
	if err := speakerOperation(ctx, op, progress); err != nil || event["revision"] != "verified" {
		t.Fatalf("unverified speaker install %v %v", err, event)
	}
	if row = inventory(); row.Missing || len(row.Assignments) != 1 || row.Actions[0].Name != "test" || row.Revision != "verified" {
		t.Fatalf("missing controls: %+v", row)
	}
	op.Action = "test"
	if err := speakerOperation(ctx, op, progress); err != nil || event["tested_revision"] != "verified" {
		t.Fatalf("missing test evidence %v %v", err, event)
	}
}

func TestSleepingSpeakerRuntime(t *testing.T) {
	t.Setenv("DIARIZE_URL", "")
	dir := t.TempDir()
	t.Setenv("DIARIZE_MODEL_DIR", dir)
	root := filepath.Join(dir, "nemotron-3")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	fp := strings.Repeat("a", 64)
	files := map[string]map[string]int{}
	for _, name := range []string{"config.json", "processor_config.json", "model.safetensors"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		files[name] = map[string]int{"size": 1}
	}
	raw, _ := json.Marshal(map[string]any{"name": "nemotron-3", "fingerprint": fp, "files": files})
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	health := map[string]string{}
	if row := speakerInventory(t.Context(), health); row.Missing || row.Revision != fp || health["diarize"] != "offline" {
		t.Fatalf("bad sleeping inventory: %+v", row)
	}
	if err := os.WriteFile(filepath.Join(root, "model.safetensors"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !speakerInventory(t.Context(), health).Missing {
		t.Fatal("truncated weights marked installed")
	}
}
