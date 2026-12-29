package runtimecfg

import (
	"context"
	"encoding/json"
	"math"
	"testing"
)

func TestLibraryByteLimit(t *testing.T) {
	for _, raw := range []string{`1073741824`, `"1073741824"`, `1073741824.000`} {
		if got := LibraryByteLimit([]byte(raw)); got != 1<<30 {
			t.Errorf("%s decoded as %d", raw, got)
		}
	}
	for _, raw := range []string{"0", "-1", "null", `"broken"`, "9223372036854775808"} {
		if got := LibraryByteLimit([]byte(raw)); got != 0 {
			t.Errorf("invalid cap %s enabled uploads", raw)
		}
	}
	for _, n := range []any{0, 1 << 30, int64(math.MaxInt64), json.Number("9.007199254740993e15")} {
		if err := Validate(LibraryMaxBytes, n); err != nil {
			t.Error(err)
		}
	}
	for _, n := range []any{-1, 1.5, "1048576", json.Number("9223372036854775808"), json.Number("9007199254740993.1")} {
		if err := Validate(LibraryMaxBytes, n); err == nil {
			t.Errorf("accepted invalid library cap %v", n)
		}
	}
}

func TestRegistryDefaultsAndValidation(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Registry {
		if seen[d.Key] {
			t.Fatalf("duplicate %s", d.Key)
		}
		seen[d.Key] = true
		if err := Validate(d.Key, d.Default); err != nil {
			t.Fatal(err)
		}
	}
	if Defaults()["ml.paused"] != false {
		t.Fatal("ml.paused should default to false")
	}
	if Defaults()["ml.max_attempts"] != 50 {
		t.Fatalf("ml.max_attempts default=%v want 50", Defaults()["ml.max_attempts"])
	}
	if Defaults()["vision.face_grouping"] != true {
		t.Fatalf("vision.face_grouping default=%v want true", Defaults()["vision.face_grouping"])
	}
	if Defaults()["vision.face_auto_scan"] != true {
		t.Fatalf("vision.face_auto_scan default=%v want true", Defaults()["vision.face_auto_scan"])
	}
	if err := Validate("ml.paused", true); err != nil {
		t.Fatalf("ml.paused should accept true: %v", err)
	}
	if err := Validate("clipready.min_transcript_coverage", 0.95); err != nil {
		t.Fatalf("fractional coverage threshold should be valid: %v", err)
	}
	if Defaults()["stitch.preview_max_seconds"] != 15 {
		t.Fatalf("Stitch preview cap default=%v want 15", Defaults()["stitch.preview_max_seconds"])
	}
	for _, key := range []string{"storage.downloads_min_free_bytes", "storage.spool_min_free_bytes", "storage.exports_min_free_bytes"} {
		if Defaults()[key] != 1073741824 {
			t.Fatalf("%s default=%v want 1 GiB", key, Defaults()[key])
		}
	}
	for _, key := range []string{"storage.downloads_min_free_percent", "storage.spool_min_free_percent", "storage.exports_min_free_percent"} {
		if Defaults()[key] != 0 {
			t.Fatalf("%s default=%v want 0", key, Defaults()[key])
		}
		if err := Validate(key, 101); err == nil {
			t.Fatalf("%s accepted 101 percent", key)
		}
	}
	if err := Validate("stitch.preview_max_seconds", 60); err != nil {
		t.Fatalf("60-second Stitch preview cap should be valid: %v", err)
	}
	if err := Validate("stitch.preview_max_seconds", 61); err == nil {
		t.Fatal("accepted a Stitch preview cap above 60 seconds")
	}
	for _, tc := range []struct {
		key   string
		value any
	}{
		{"unknown", true}, {"agent.max_calls", 0}, {"agent.max_calls", 1.5}, {"agent.max_calls", "64"},
		{"agent.temperature", math.NaN()}, {"agent.temperature", math.Inf(1)},
		{"vision.backfill", "true"}, {"whisper.model", "../../secret"},
		{"agent.model", ""}, {"downloads.user_agent", "a\nb"},
	} {
		if Validate(tc.key, tc.value) == nil {
			t.Errorf("accepted %s=%v", tc.key, tc.value)
		}
	}
}

func TestWhisperModelDefaultTurbo(t *testing.T) {
	if got := Defaults()["whisper.model"]; got != "large-v3-turbo" {
		t.Fatalf("Defaults()[whisper.model]=%v want large-v3-turbo", got)
	}
	if err := Validate("whisper.model", "large-v3-turbo"); err != nil {
		t.Fatalf("Validate large-v3-turbo: %v", err)
	}
	want := map[string]bool{"tiny": true, "base": true, "small": true, "medium": true, "large-v3": true, "large-v3-turbo": true}
	for _, d := range Registry {
		if d.Key != "whisper.model" {
			continue
		}
		for _, c := range d.Choices {
			delete(want, c)
		}
		if len(want) != 0 {
			t.Fatalf("whisper.model choices missing %v (got %v)", want, d.Choices)
		}
		return
	}
	t.Fatal("whisper.model not in Registry")
}

func TestSnapshotHashStable(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b Snapshot
		same bool
	}{
		{
			name: "identical snapshots",
			a:    Snapshot{"agent.max_calls": 64, "vision.backfill": true},
			b:    Snapshot{"agent.max_calls": 64, "vision.backfill": true},
			same: true,
		},
		{
			name: "key insertion order",
			a:    Snapshot{"vision.backfill": true, "agent.max_calls": 64},
			b:    Snapshot{"agent.max_calls": 64, "vision.backfill": true},
			same: true,
		},
		{
			name: "defaults copies",
			a:    Defaults(),
			b:    Defaults(),
			same: true,
		},
		{
			name: "int and float64 encode the same",
			a:    Snapshot{"agent.max_calls": 64},
			b:    Snapshot{"agent.max_calls": float64(64)},
			same: true,
		},
		{
			name: "different values",
			a:    Snapshot{"agent.max_calls": 64},
			b:    Snapshot{"agent.max_calls": 12},
			same: false,
		},
		{
			name: "missing key",
			a:    Snapshot{"agent.max_calls": 64, "vision.backfill": true},
			b:    Snapshot{"agent.max_calls": 64},
			same: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ha, hb := snapshotHash(tc.a), snapshotHash(tc.b)
			if tc.same && ha != hb {
				t.Fatalf("hashes differ: %q vs %q", ha, hb)
			}
			if !tc.same && ha == hb {
				t.Fatalf("hashes unexpectedly equal: %q", ha)
			}
			if tc.same && ha == "" {
				t.Fatal("empty hash")
			}
		})
	}
}

func TestSnapshotDoesNotChangeWithCaller(t *testing.T) {
	s := Defaults()
	s["agent.max_calls"] = 12
	ctx := WithSnapshot(context.Background(), s)
	s["agent.max_calls"] = 99
	if Int(ctx, "agent.max_calls") != 12 {
		t.Fatal("snapshot changed")
	}
	if Env(ctx, "CONTEXT_MODEL") != "huihui_ai/qwen3.5-abliterated:4b" {
		t.Fatal("snapshot environment mapping lost")
	}
	if EnvSource(ctx, "CONTEXT_MODEL") != "runtime settings" || EnvSource(ctx, "MISSING_ENV") != "environment bootstrap" {
		t.Fatal("snapshot source was not reported")
	}
}

func TestWhisperRuntimeSettingDefaults(t *testing.T) {
	d := Defaults()
	if d["whisper.ingest_device"] != "" || d["whisper.threads"] != 0 || d["whisper.server_args"] != "" {
		t.Fatalf("unexpected whisper runtime defaults: %#v", d)
	}
	if Env(WithSnapshot(context.Background(), d), "WHISPER_DEVICE") != "cpu" {
		t.Fatal("effective runtime setting should resolve the registered device")
	}
}

func TestBoolReadsSnapshot(t *testing.T) {
	ctx := WithSnapshot(context.Background(), Snapshot{"ml.paused": true})
	if !Bool(ctx, "ml.paused") {
		t.Fatal("Bool did not read the paused snapshot value")
	}
	if Bool(context.Background(), "ml.paused") {
		t.Fatal("default ml.paused should be false")
	}
}

func TestMLPauseUsesLiveControlInsteadOfFrozenJob(t *testing.T) {
	previous := current.Load()
	t.Cleanup(func() {
		if previous != nil {
			current.Store(previous)
		} else {
			current.Store(Snapshot{})
		}
	})
	current.Store(Snapshot{"ml.paused": false, "diarize.model": "off"})
	oldJob := WithSnapshot(context.Background(), Snapshot{"ml.paused": false, "diarize.model": "nemotron-3"})
	current.Store(Snapshot{"ml.paused": true, "diarize.model": "off"})
	if !Bool(oldJob, "ml.paused") {
		t.Fatal("job captured before pause can still enqueue automatic follow-ons")
	}
	if String(oldJob, "diarize.model") != "nemotron-3" {
		t.Fatal("live pause changed the job's frozen model configuration")
	}
	pausedJob := WithSnapshot(context.Background(), Snapshot{"ml.paused": true})
	current.Store(Snapshot{"ml.paused": false})
	if Bool(pausedJob, "ml.paused") {
		t.Fatal("old paused snapshot overrode the current resume control")
	}
	// Standalone selected helpers read a snapshot without starting a process consumer.
	current.Store(Snapshot{})
	if !Bool(pausedJob, "ml.paused") {
		t.Fatal("standalone snapshot lost its pause setting")
	}
}
