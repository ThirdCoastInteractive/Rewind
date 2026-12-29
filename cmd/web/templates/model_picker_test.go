package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestSubjectModelShowsInstallDespiteMissingWeightDiagnostic(t *testing.T) {
	raw := []byte(`{"vision":{"models":[{"name":"mediapipe_selfie_segmentation","ready":false,"error":"manifest missing","license":"Apache-2.0","capability":"Person cutouts for thumbnails"}]}}`)
	var out bytes.Buffer
	if err := ModelInventory(raw, nil, "").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Person cutouts for thumbnails", "Apache-2.0", "manifest missing", "model=mediapipe_selfie_segmentation", "action=install", "accept_license=true"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in vision model card", want)
		}
	}
	if strings.Contains(out.String(), "MIT license") || strings.Contains(out.String(), "Remove weights") {
		t.Error("uninstalled subject model card displayed incorrect license or actions")
	}
}

func TestModelPickerHardwareAndActions(t *testing.T) {
	raw := []byte(`{"hardware":{"cpus":8,"ram":17179869184,"available":8589934592,"gpus":[{"name":"GPU One","free":6442450944,"total":8589934592}]},"ollama":{"models":[{"name":"small:latest","size":2147483648}]},"details":{"small:latest":{"capabilities":["completion","tools"]}},"whisper":[{"name":"tiny","installed":false}],"assignments":{"agent.model":"small:latest"}}`)
	var out bytes.Buffer
	if err := ModelInventory(raw, nil, "").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"GPU One", "Use for assistant", "Use for context", "currently free GPU memory", "tiny", "Assistant"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestRemoteHardwareDoesNotPromiseLocalFit(t *testing.T) {
	raw := []byte(`{"hardware":{"remote_ollama":true,"available":999999999999},"ollama":{"models":[{"name":"small","size":100}]}}`)
	if got := modelMemoryHint(raw, inventoryRow{Name: "small", Runtime: "Ollama"}); !strings.Contains(got, "Remote Ollama") {
		t.Fatal(got)
	}
}

func TestAudioEventModelCanBeInstalledFromLibrary(t *testing.T) {
	var out bytes.Buffer
	if err := ModelInventory([]byte(`{"audio_events":{"models":[{"name":"yamnet","ready":false,"error":"weights missing"}]}}`), nil, "").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Audio events", "yamnet", "runtime=audio_events", "action=install"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("audio-event model control missing %q", want)
		}
	}
}

func TestInventoryUsesRuntimeActions(t *testing.T) {
	var out bytes.Buffer
	raw := []byte(`{"whisper":[{"name":"small","installed":true}],"assignments":{"whisper.model":"small"},"audio_events":{"models":[{"name":"yamnet","ready":true}]},"vision":{"models":[{"name":"service_only","ready":true}]}}`)
	if err := ModelInventory(raw, nil, "").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"runtime=audio_events&amp;model=yamnet&amp;action=load", "runtime=audio_events&amp;model=yamnet&amp;action=unload", "Model is assigned to whisper.model.", "Managed by the vision service."} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, unsupported := range []string{"model=small&amp;action=load", "model=small&amp;action=remove", "model=yamnet&amp;action=remove", "model=service_only&amp;action=test"} {
		if strings.Contains(html, unsupported) {
			t.Errorf("unexpected action %q", unsupported)
		}
	}
}
