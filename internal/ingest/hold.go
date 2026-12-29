package ingest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Hold kinds a video can pause. "all" holds every kind, including unknown ones.
const (
	HoldAssets     = "assets"
	HoldTranscribe = "transcribe"
	HoldDiarize    = "diarize"
	HoldAll        = "all"
)

type HoldKind struct{ Name, Label string }

// HoldKinds is in the canonical order used in saved holds and video controls.
var HoldKinds = []HoldKind{{HoldAssets, "Assets"}, {HoldTranscribe, "Transcribe"}, {HoldDiarize, "Diarize"}, {HoldAll, "All"}}

// holdClock stamps set_at. Tests replace it.
var holdClock = time.Now

type holdDoc struct {
	Kinds  []string `json:"kinds,omitempty"`
	Reason string   `json:"reason,omitempty"`
	SetBy  string   `json:"set_by,omitempty"`
	SetAt  string   `json:"set_at,omitempty"`
}

// Held reports whether raw pauses kind.
// True when kinds contain kind or all. Empty, null, and {} are false.
// An unknown kind is false unless all is set.
func Held(raw []byte, kind string) bool {
	doc, err := parseHold(raw)
	if err != nil {
		return false
	}
	kind = normalizeHoldToken(kind)
	hasAll := false
	hasKind := false
	for _, item := range doc.Kinds {
		item = normalizeHoldToken(item)
		if item == HoldAll {
			hasAll = true
		}
		if item == kind {
			hasKind = true
		}
	}
	if hasAll {
		return true
	}
	if !KnownHoldKind(kind) {
		return false
	}
	return hasKind
}

// BuildHold merges kinds into prev, or removes them when clear is set.
// clear with an empty list or all removes every kind and returns {}.
// A set with no recognized kinds is rejected.
func BuildHold(prev []byte, kinds []string, reason, setBy string, clear bool) ([]byte, error) {
	doc, err := parseHold(prev)
	if err != nil {
		return nil, fmt.Errorf("automation hold: %w", err)
	}
	requested, err := normalizeHoldKinds(kinds)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, item := range doc.Kinds {
		item = normalizeHoldToken(item)
		if KnownHoldKind(item) {
			set[item] = true
		}
	}
	if clear {
		if len(requested) == 0 || holdHas(requested, HoldAll) {
			return []byte("{}"), nil
		}
		for _, item := range requested {
			delete(set, item)
		}
	} else if len(requested) == 0 {
		return nil, fmt.Errorf("kinds required")
	} else {
		for _, item := range requested {
			set[item] = true
		}
	}
	ordered := orderedHoldKinds(set)
	if len(ordered) == 0 {
		return []byte("{}"), nil
	}
	next := holdDoc{Kinds: ordered}
	reason = strings.TrimSpace(reason)
	setBy = strings.TrimSpace(setBy)
	if reason == "" {
		reason = strings.TrimSpace(doc.Reason)
	}
	if setBy == "" {
		setBy = strings.TrimSpace(doc.SetBy)
	}
	if reason != "" {
		next.Reason = reason
	}
	if setBy != "" {
		next.SetBy = setBy
	}
	next.SetAt = holdClock().UTC().Format(time.RFC3339)
	return encodeHold(next)
}

func parseHold(raw []byte) (holdDoc, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return holdDoc{}, nil
	}
	var doc holdDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return holdDoc{}, err
	}
	return doc, nil
}

func encodeHold(doc holdDoc) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

func normalizeHoldKinds(kinds []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		kind = normalizeHoldToken(kind)
		if kind == "" {
			continue
		}
		if !KnownHoldKind(kind) {
			return nil, fmt.Errorf("unknown kind %q", kind)
		}
		if seen[kind] {
			continue
		}
		seen[kind] = true
		out = append(out, kind)
	}
	return out, nil
}

func normalizeHoldToken(kind string) string {
	return strings.ToLower(strings.TrimSpace(kind))
}

func KnownHoldKind(kind string) bool {
	for _, k := range HoldKinds {
		if k.Name == kind {
			return true
		}
	}
	return false
}

func orderedHoldKinds(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for _, kind := range HoldKinds {
		if set[kind.Name] {
			out = append(out, kind.Name)
		}
	}
	return out
}

func holdHas(kinds []string, want string) bool {
	for _, kind := range kinds {
		if kind == want {
			return true
		}
	}
	return false
}
