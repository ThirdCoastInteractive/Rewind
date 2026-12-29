package modelruntime

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/dustin/go-humanize"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type ModelAction struct {
	Name            string `json:"name"`
	Label           string `json:"label"`
	BlockedReason   string `json:"blocked_reason,omitempty"`
	RequiresLicense bool   `json:"requires_license,omitempty"`
}
type ModelAssignment struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Runtime    string `json:"-"`
	Capability string `json:"-"`
}

var assignments = []ModelAssignment{
	{"diarize.model", "Use for speakers", "diarize", ""},
	{"agent.model", "Use for assistant", "ollama", "tools"},
	{"ml.context_model", "Use for context", "ollama", "completion"},
	{"whisper.model", "Use for transcription", "whisper", ""},
}

func IsModelAssignment(key string) bool {
	return slices.ContainsFunc(assignments, func(a ModelAssignment) bool { return a.Key == key })
}

func supportedActions(runtime, model string) ([]ModelAction, error) {
	install := ModelAction{Name: "install", Label: "Install"}
	test := ModelAction{Name: "test", Label: "Test"}
	remove := ModelAction{Name: "remove", Label: "Remove weights"}
	load := ModelAction{Name: "load", Label: "Load"}
	unload := ModelAction{Name: "unload", Label: "Unload"}
	switch runtime {
	case "diarize":
		if plugin.LiveIngest() != nil || model != diarize.ModelNemotron3 {
			return nil, fmt.Errorf("unsupported speaker model")
		}
		install.RequiresLicense = true
		return []ModelAction{install, test}, nil
	case "llama_cpp":
		if !IsGGUF(model) {
			return nil, fmt.Errorf("unsupported GGUF model")
		}
		return []ModelAction{test, load, unload}, nil
	case "whisper":
		if !slices.Contains(WhisperModels, model) {
			return nil, fmt.Errorf("unsupported Whisper preset")
		}
		return []ModelAction{install, test, remove}, nil
	case "vision":
		if !ManagedVisionModel(model) {
			return nil, fmt.Errorf("Managed by the vision service.")
		}
		install.Label, install.RequiresLicense = "Install vision weights", true
	case "audio_events":
		if model != "yamnet" {
			return nil, fmt.Errorf("unsupported audio-event model")
		}
		return []ModelAction{install, test, load, unload}, nil
	case "ollama":
		if IsGGUF(model) {
			return nil, fmt.Errorf("GGUF models require llama.cpp")
		}
	default:
		return nil, fmt.Errorf("unknown runtime")
	}
	return []ModelAction{install, test, remove, load, unload}, nil
}

type InventoryRow struct {
	Name         string            `json:"name"`
	Runtime      string            `json:"runtime"`
	RuntimeID    string            `json:"runtime_id"`
	State        string            `json:"state"`
	Size         string            `json:"size,omitempty"`
	Revision     string            `json:"revision,omitempty"`
	Capabilities string            `json:"capabilities,omitempty"`
	License      string            `json:"license,omitempty"`
	Missing      bool              `json:"missing"`
	Actions      []ModelAction     `json:"actions"`
	Assignments  []ModelAssignment `json:"assignments"`
	Note         string            `json:"note,omitempty"`
}

func InventoryRows(raw []byte) []InventoryRow {
	var in struct {
		Diarize     *InventoryRow  `json:"diarize"`
		GGUF        []InventoryRow `json:"gguf"`
		Rows        []InventoryRow
		Assignments map[string]any

		Ollama struct {
			Models []struct {
				Name   string
				Size   uint64
				Digest string
			}
		}
		Running struct{ Models []struct{ Name string } }
		Active  map[string]int
		Details map[string]struct{ Capabilities []string }
		Whisper []struct {
			Name      string
			Installed bool
			Size      uint64
		}
		Vision struct {
			Models []vision.Model
		}
		AudioEvents struct {
			Models []struct {
				Name        string
				Ready       bool
				Revision    string
				Fingerprint string
				Error       string
			}
		} `json:"audio_events"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	if in.Rows != nil {
		if in.Assignments != nil {
			annotateModelActions(in.Rows, in.Assignments, in.Active)
		}
		return in.Rows
	}
	loaded := map[string]bool{}
	for _, m := range in.Running.Models {
		loaded[m.Name] = true
	}
	rows := append([]InventoryRow{}, in.GGUF...)
	if in.Diarize != nil {
		rows = append(rows, *in.Diarize)
	}
	for _, m := range in.Ollama.Models {
		state := "Installed"
		if loaded[m.Name] {
			state = "Loaded"
		}
		if count := in.Active[m.Name]; count > 0 {
			state = fmt.Sprintf("In use by %d request(s)", count)
		}
		rows = append(rows, InventoryRow{Name: m.Name, Runtime: "Ollama", RuntimeID: "ollama", State: state, Size: humanize.Bytes(m.Size), Revision: m.Digest, Capabilities: strings.Join(in.Details[m.Name].Capabilities, ", ")})
	}
	for _, m := range in.Whisper {
		state := "Not installed"
		if m.Installed {
			state = "Installed · loads per job"
		}
		rows = append(rows, InventoryRow{Name: m.Name, Runtime: "Whisper", RuntimeID: "whisper", State: state, Size: humanize.Bytes(m.Size), Capabilities: "Transcription", Missing: !m.Installed})
	}
	for _, m := range in.Vision.Models {
		state := "Not installed"
		if m.Ready {
			state = "Ready"
		}
		if m.Error != "" {
			state += " · " + m.Error
		}
		rows = append(rows, InventoryRow{Name: m.Name, Runtime: "Vision", RuntimeID: "vision", State: state, Revision: m.Revision, Capabilities: m.Capability, License: m.License, Missing: !m.Ready})
	}
	for _, m := range in.AudioEvents.Models {
		state := "Not installed"
		if m.Ready {
			state = "Ready"
		} else if m.Error != "" {
			state += " · " + m.Error
		}
		revision := m.Revision
		if m.Fingerprint != "" {
			revision += " · " + m.Fingerprint
		}
		rows = append(rows, InventoryRow{Name: m.Name, Runtime: "Audio events", RuntimeID: "audio_events", State: state, Revision: revision, Capabilities: "Laughter and applause", Missing: !m.Ready})
	}
	for i := range rows {
		row := &rows[i]
		actions, err := supportedActions(row.RuntimeID, row.Name)
		if err != nil {
			row.Note = err.Error()
			continue
		}
		for _, action := range actions {
			if (action.Name == "install") != row.Missing {
				continue
			}
			if action.RequiresLicense && row.License == "" {
				row.Note = "License details are unavailable."
				continue
			}
			row.Actions = append(row.Actions, action)
		}
		if row.Missing {
			continue
		}
		for _, assignment := range assignments {
			if (assignment.Runtime == row.RuntimeID || assignment.Runtime == "ollama" && row.RuntimeID == "llama_cpp") && (assignment.Capability == "" || slices.Contains(in.Details[row.Name].Capabilities, assignment.Capability)) {
				row.Assignments = append(row.Assignments, assignment)
			}
		}
	}
	annotateModelActions(rows, in.Assignments, in.Active)
	return rows
}

// Model operations check assignments and leases again when the worker runs.
func annotateModelActions(rows []InventoryRow, settings runtimecfg.Snapshot, active map[string]int) {
	for i := range rows {
		row := &rows[i]
		for j := range row.Actions {
			action := &row.Actions[j]
			action.BlockedReason = ""
			if active[leaseKey(row.Name)] > 0 && !(row.RuntimeID == "ollama" && (action.Name == "load" || action.Name == "test")) {
				action.BlockedReason = "Model is in active use."
			} else if action.Name == "remove" {
				action.BlockedReason = modelRemovalBlocker(settings, row.Name)
			}
		}
	}
}

func modelRemovalBlocker(settings runtimecfg.Snapshot, model string) string {
	key := leaseKey(model)
	for k, v := range settings {
		if strings.HasSuffix(k, "model") && leaseKey(fmt.Sprint(v)) == key {
			return "Model is assigned to " + k + "."
		}
		if k == "ml.challengers" {
			for _, name := range strings.Split(fmt.Sprint(v), ",") {
				if leaseKey(strings.TrimSpace(name)) == key {
					return "Model is assigned as a context fallback."
				}
			}
		}
	}
	return ""
}
