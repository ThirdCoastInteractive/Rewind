package captions

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
)

// ErrSilenceOnly means the caption file has cues, and every cue is a
// non-speech placeholder such as "[no audio]". That is not a transcript.
var ErrSilenceOnly = errors.New("caption file has no speech")

// IsSilencePlaceholder reports whether text is only a non-speech marker.
// [Music] and other real caption tokens are not silence.
func IsSilencePlaceholder(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	if t == "" {
		return false
	}
	t = strings.Trim(t, "[](){} ")
	t = strings.Join(strings.Fields(t), " ")
	switch t {
	case "no audio", "blank_audio", "blank audio", "silence":
		return true
	default:
		return false
	}
}

// SilenceOnly is true when every cue is a silence placeholder.
// An empty cue list is not silence-only; callers treat that as a missing file.
func SilenceOnly(cues []Cue) bool {
	if len(cues) == 0 {
		return false
	}
	for _, c := range cues {
		if !IsSilencePlaceholder(c.Text) {
			return false
		}
	}
	return true
}

// DropSilence removes placeholder cues and keeps everything else.
func DropSilence(cues []Cue) []Cue {
	out := make([]Cue, 0, len(cues))
	for _, c := range cues {
		if IsSilencePlaceholder(c.Text) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// TranscriptHasSpeech is false for an empty transcript and for one whose cues
// are only silence placeholders. cuesJSON may be nil when only text is known.
func TranscriptHasSpeech(text string, cuesJSON []byte) bool {
	if len(cuesJSON) > 0 && string(cuesJSON) != "null" {
		var cues []Cue
		if err := json.Unmarshal(cuesJSON, &cues); err == nil && len(cues) > 0 {
			return !SilenceOnly(cues)
		}
	}
	return strings.TrimSpace(text) != "" && !IsSilencePlaceholder(text)
}

// FileIsSilenceOnly reads a VTT and reports whether every cue is a placeholder.
// A missing, empty, or unreadable file is not treated as silence-only.
func FileIsSilenceOnly(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(raw)) == "" {
		return false
	}
	doc, err := ParseString(string(raw))
	if err != nil {
		return false
	}
	return SilenceOnly(doc.Cues)
}
