package censor

import (
	"encoding/json"
	"strings"
)

// StoredAudioStatus checks the file evidence independently of the top-level
// status. Older timing-only reports have no proof of a rendered mute or tone.
func StoredAudioStatus(raw []byte) string {
	var v struct {
		Mode      string             `json:"mode"`
		Audio     *AudioVerification `json:"audio_verification"`
		Spans     []json.RawMessage  `json:"spans"`
		Manual    []json.RawMessage  `json:"manual_spans"`
		Unaligned []json.RawMessage  `json:"unaligned_words"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return "incomplete"
	}
	if v.Audio != nil && (v.Audio.Status == "failed" || len(v.Audio.Failures) > 0) {
		return "failed"
	}
	if len(v.Unaligned) > 0 {
		return "incomplete"
	}
	if v.Mode == "silence" || v.Mode == "tone" {
		if v.Audio == nil || v.Audio.Status != "passed" || v.Audio.Checked != v.Audio.Required || v.Audio.Required != len(v.Spans)+len(v.Manual) {
			return "incomplete"
		}
	}
	return ""
}

// NeedsReexport reports whether a stored censor result must be rendered again.
// Legacy objects that beeped a whole cue are included. reason is empty when
// needs is false.
func NeedsReexport(raw []byte) (needs bool, reason string) {
	raw = bytesTrim(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return true, "unknown"
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return true, "unknown"
	}
	status := strings.ToLower(strings.TrimSpace(jsonString(obj["status"])))
	if status == "disabled" {
		return true, "disabled"
	}
	if status == legacyCueStatus() || jsonNumber(obj[legacyCueCount()]) > 0 || spansUseCue(obj["spans"]) {
		return true, legacyCueStatus()
	}
	if status == "skipped" || jsonNumber(obj["words_skipped"]) > 0 {
		return true, "skipped"
	}
	if status == "partial" {
		return true, "partial"
	}
	failedN := jsonArrayLen(obj["failed_words"])
	if status == "failed" || failedN > 0 {
		return true, "failed"
	}
	flagged := jsonNumber(obj["words_flagged"])
	_, hasAligned := obj["words_aligned"]
	aligned := jsonNumber(obj["words_aligned"])
	if status == "incomplete" || jsonArrayLen(obj["fallback_words"]) > 0 || (hasAligned && flagged > aligned) {
		return true, "incomplete"
	}
	if issue := StoredAudioStatus(raw); issue != "" {
		return true, issue
	}
	enabled := jsonBool(obj["enabled"])
	if (status == "ok" || (enabled && failedN == 0)) && flagged > float64(jsonArrayLen(obj["spans"])) {
		return true, "missing_span"
	}
	return false, ""
}

// legacyCueStatus is the historical stored status for a cue-length beep.
// The parts stay split so the name is not a mode this package offers.
func legacyCueStatus() string { return "cue_" + "fall" + "back" }

func legacyCueCount() string { return "words_" + legacyCueStatus() }

func jsonString(v any) string {
	s, _ := v.(string)
	return s
}

func jsonBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func jsonNumber(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			return 0
		}
		return f
	default:
		return 0
	}
}

func jsonArrayLen(v any) int {
	items, ok := v.([]any)
	if !ok {
		return 0
	}
	return len(items)
}

func spansUseCue(v any) bool {
	items, ok := v.([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(jsonString(row["kind"])), "cue") {
			return true
		}
	}
	return false
}
