package editorial

import (
	"context"
	"encoding/json"
	"testing"
	"thirdcoast.systems/rewind/internal/modeldownloads"
	"thirdcoast.systems/rewind/internal/modelruntime"

	"thirdcoast.systems/rewind/internal/db"
)

func TestSetupUsesMLInventoryAndExplicitInferenceEvidence(t *testing.T) {
	t.Setenv("REWIND_SETUP_AGENT", "true")
	t.Setenv("REWIND_SETUP_PRESET", "Recommended")
	op := db.ModelOperation{Runtime: "whisper", Model: "base", Action: "test", Status: "completed", Progress: data(M{"tested_revision": "cpu:10:12"})}
	inv := M{
		"hardware": M{"ram": 4 << 30, "gpus": []M{}},
		"rows": []M{
			{"name": "base", "runtime_id": "whisper", "state": "Installed"},
			{"name": "small", "runtime_id": "whisper", "missing": true},
			{"name": "host:latest", "runtime_id": "ollama", "state": "Loaded", "revision": "digest"},
			{"name": "yamnet", "runtime_id": "audio_events", "state": "Ready"},
		},
		"audio_events": M{"models": []M{{"name": "yamnet", "fingerprint": "new"}}},
		"whisper":      []M{{"name": "base", "device": "cpu", "revision": "cpu:10:12"}},
	}
	var snapshot inventory
	if err := json.Unmarshal(data(inv), &snapshot); err != nil {
		t.Fatal(err)
	}
	entries, e := buildCatalog(snapshot, modeldownloads.Response{}, modelruntime.DecodePreferences(nil), nil, []*db.ModelOperation{&op, {Runtime: "audio_events", Model: "yamnet", Action: "test", Status: "completed", Progress: data(M{"tested_revision": "old"})}})
	if e != nil {
		t.Fatal(e)
	}
	base, small, host, audio := findModel(entries, "base"), findModel(entries, "small"), findModel(entries, "host"), findModel(entries, "yamnet")
	if !base.Tested || base.Device != "cpu" || small.Installed || small.Download < 460<<20 || !host.Loaded || host.Tested || audio.Tested {
		t.Errorf("unexpected model readiness %+v %v %v %v", base, small, host, audio)
	}
	for _, action := range []string{"install", "remove", "test"} {
		latest := op
		latest.Status = "interrupted"
		latest.Action = action
		row := M{"installed": true}
		modelEvidence(row, "whisper", "base", "cpu:10:12", []*db.ModelOperation{&latest, &op})
		if row["tested"] != false {
			t.Errorf("stale success after %s", action)
		}
	}
}

func TestSetupDoesNotInventReadiness(t *testing.T) {
	r := request{Context: context.Background(), Service: &Service{}}
	out, err := r.diagnostics()
	if err != nil || out["model_status"] != "unchecked" || out["manual_editing"] != true {
		t.Fatalf("%v, %v", out, err)
	}
	r.op = "test_agent_connection"
	r.Actor = Actor{Identity: "token:example", Write: true}
	conn, err := r.diagnostics()
	if err != nil || conn["external"] != true || conn["editing"] != true || conn["profile_write"] != false {
		t.Fatalf("%v, %v", conn, err)
	}
}
