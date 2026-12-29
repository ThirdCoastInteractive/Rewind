package stitch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"

	"thirdcoast.systems/rewind/pkg/censor"
)

// PatchSettings applies a partial settings object onto current.
// Keys absent from raw keep the current value. Keys that are present replace
// that value, including false, 0, and empty string. picture and censor use the
// same rule for their own fields. A null picture or censor clears it.
// Non-empty crop and look JSON are rejected the same way as the canonical renderer.
func PatchSettings(current Settings, raw json.RawMessage) (Settings, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return Settings{}, fmt.Errorf("settings object is required")
	}
	if trimmed[0] != '{' {
		return Settings{}, fmt.Errorf("settings must be an object")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &keys); err != nil {
		return Settings{}, fmt.Errorf("settings must be an object")
	}
	out := cloneSettings(current)
	for key, value := range keys {
		switch key {
		case "quality":
			if err := assignString(&out.Quality, value, "quality"); err != nil {
				return Settings{}, err
			}
		case "format":
			if err := assignString(&out.Format, value, "format"); err != nil {
				return Settings{}, err
			}
		case "background":
			if err := assignString(&out.Background, value, "background"); err != nil {
				return Settings{}, err
			}
		case "audio_gain":
			if err := assignFloat(&out.AudioGain, value, "audio_gain"); err != nil {
				return Settings{}, err
			}
		case "filter":
			out.Filter = cloneRaw(value)
		case "crop":
			out.Crop = cloneRaw(value)
		case "look":
			out.Look = cloneRaw(value)
		case "picture":
			picture, err := patchPicture(out.Picture, value)
			if err != nil {
				return Settings{}, err
			}
			out.Picture = picture
		case "caption_mode":
			if err := assignString(&out.CaptionMode, value, "caption_mode"); err != nil {
				return Settings{}, err
			}
		case "caption_font":
			if err := assignString(&out.CaptionFont, value, "caption_font"); err != nil {
				return Settings{}, err
			}
		case "censor":
			options, err := patchCensor(out.Censor, value)
			if err != nil {
				return Settings{}, err
			}
			out.Censor = options
		case "master":
			master, err := patchMaster(out.Master, value)
			if err != nil {
				return Settings{}, err
			}
			out.Master = master
		default:
			return Settings{}, fmt.Errorf("unknown settings field %q", key)
		}
	}
	if err := validateCanonicalRenderSettings(out); err != nil {
		return Settings{}, err
	}
	return out, nil
}

func cloneSettings(s Settings) Settings {
	out := s
	out.Filter = cloneRaw(s.Filter)
	out.Crop = cloneRaw(s.Crop)
	out.Look = cloneRaw(s.Look)
	out.Picture = clonePicture(s.Picture)
	out.Censor = cloneCensor(s.Censor)
	out.Master = cloneMaster(s.Master)
	return out
}

func cloneMaster(m *MasterBus) *MasterBus {
	if m == nil {
		return nil
	}
	out := *m
	return &out
}

func patchMaster(current *MasterBus, raw json.RawMessage) (*MasterBus, error) {
	if isJSONNull(raw) {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("master must be an object")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &keys); err != nil {
		return nil, fmt.Errorf("master must be an object")
	}
	out := MasterBus{LoudnessI: -14, TruePeakDB: -1, LoudnessLRA: 11}
	if current != nil {
		out = *cloneMaster(current)
		if out.LoudnessI == 0 {
			out.LoudnessI = -14
		}
		if out.LoudnessLRA == 0 {
			out.LoudnessLRA = 11
		}
	}
	for key, value := range keys {
		switch key {
		case "loudness_i":
			var n float64
			if err := assignFloat(&n, value, "loudness_i"); err != nil {
				return nil, err
			}
			if n == 0 {
				n = -14
			}
			out.LoudnessI = n
		case "true_peak_db":
			if err := assignFloat(&out.TruePeakDB, value, "true_peak_db"); err != nil {
				return nil, err
			}
		case "loudness_lra":
			var n float64
			if err := assignFloat(&n, value, "loudness_lra"); err != nil {
				return nil, err
			}
			if n == 0 {
				n = 11
			}
			out.LoudnessLRA = n
		default:
			return nil, fmt.Errorf("unknown master field %q", key)
		}
	}
	if err := validateMaster(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func clonePicture(p *PictureLook) *PictureLook {
	if p == nil {
		return nil
	}
	out := *p
	out.Contrast = cloneFloat(p.Contrast)
	out.Saturation = cloneFloat(p.Saturation)
	out.Gamma = cloneFloat(p.Gamma)
	return &out
}

func cloneFloat(v *float64) *float64 {
	if v == nil {
		return nil
	}
	n := *v
	return &n
}

func cloneCensor(c *censor.Options) *censor.Options {
	if c == nil {
		return nil
	}
	out := *c
	return &out
}

func assignString(dst *string, raw json.RawMessage, field string) error {
	if isJSONNull(raw) {
		return fmt.Errorf("%s cannot be null; use an empty string to clear it", field)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return fmt.Errorf("%s must be a string", field)
	}
	*dst = s
	return nil
}

func assignFloat(dst *float64, raw json.RawMessage, field string) error {
	if isJSONNull(raw) {
		return fmt.Errorf("%s cannot be null; use 0 to clear it", field)
	}
	var n float64
	if err := json.Unmarshal(raw, &n); err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return fmt.Errorf("%s must be a finite number", field)
	}
	*dst = n
	return nil
}

func assignBool(dst *bool, raw json.RawMessage, field string) error {
	if isJSONNull(raw) {
		return fmt.Errorf("%s cannot be null", field)
	}
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return fmt.Errorf("%s must be a boolean", field)
	}
	*dst = v
	return nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func patchPicture(current *PictureLook, raw json.RawMessage) (*PictureLook, error) {
	if isJSONNull(raw) {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("picture must be an object")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &keys); err != nil {
		return nil, fmt.Errorf("picture must be an object")
	}
	if current == nil && len(keys) == 0 {
		return nil, nil
	}
	out := PictureLook{}
	if current != nil {
		out = *clonePicture(current)
	}
	for key, value := range keys {
		switch key {
		case "preset":
			if err := assignString(&out.Preset, value, "picture.preset"); err != nil {
				return nil, err
			}
			if out.Preset == "none" {
				out.Preset = ""
			}
		case "brightness":
			if err := assignFloat(&out.Brightness, value, "picture.brightness"); err != nil {
				return nil, err
			}
		case "contrast":
			n, err := patchOptionalFloat(value, "picture.contrast")
			if err != nil {
				return nil, err
			}
			out.Contrast = n
		case "saturation":
			n, err := patchOptionalFloat(value, "picture.saturation")
			if err != nil {
				return nil, err
			}
			out.Saturation = n
		case "gamma":
			n, err := patchOptionalFloat(value, "picture.gamma")
			if err != nil {
				return nil, err
			}
			out.Gamma = n
		case "hue":
			if err := assignFloat(&out.Hue, value, "picture.hue"); err != nil {
				return nil, err
			}
		case "sharpen":
			if err := assignFloat(&out.Sharpen, value, "picture.sharpen"); err != nil {
				return nil, err
			}
		case "blur":
			if err := assignFloat(&out.Blur, value, "picture.blur"); err != nil {
				return nil, err
			}
		case "vignette":
			if err := assignFloat(&out.Vignette, value, "picture.vignette"); err != nil {
				return nil, err
			}
		case "vibrance":
			if err := assignFloat(&out.Vibrance, value, "picture.vibrance"); err != nil {
				return nil, err
			}
		case "extra":
			if err := assignString(&out.Extra, value, "picture.extra"); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unknown picture field %q", key)
		}
	}
	return &out, nil
}

func patchOptionalFloat(raw json.RawMessage, field string) (*float64, error) {
	if isJSONNull(raw) {
		return nil, nil
	}
	var n float64
	if err := assignFloat(&n, raw, field); err != nil {
		return nil, err
	}
	return &n, nil
}

func patchCensor(current *censor.Options, raw json.RawMessage) (*censor.Options, error) {
	if isJSONNull(raw) {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("censor must be an object")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &keys); err != nil {
		return nil, fmt.Errorf("censor must be an object")
	}
	if current == nil && len(keys) == 0 {
		return nil, nil
	}
	out := censor.Options{}
	if current != nil {
		out = *cloneCensor(current)
	}
	for key, value := range keys {
		switch key {
		case "enabled":
			if err := assignBool(&out.Enabled, value, "censor.enabled"); err != nil {
				return nil, err
			}
		case "mode":
			if err := assignString(&out.Mode, value, "censor.mode"); err != nil {
				return nil, err
			}
		case "mask":
			if err := assignString(&out.Mask, value, "censor.mask"); err != nil {
				return nil, err
			}
		case "moderate":
			if err := assignBool(&out.Moderate, value, "censor.moderate"); err != nil {
				return nil, err
			}
		case "mild":
			if err := assignBool(&out.Mild, value, "censor.mild"); err != nil {
				return nil, err
			}
		case "extra":
			if err := assignString(&out.Extra, value, "censor.extra"); err != nil {
				return nil, err
			}
		case "allow":
			if err := assignString(&out.Allow, value, "censor.allow"); err != nil {
				return nil, err
			}
		case "pad_ms":
			if err := assignFloat(&out.PadMS, value, "censor.pad_ms"); err != nil {
				return nil, err
			}
		case "tone_hz":
			if err := assignFloat(&out.ToneHz, value, "censor.tone_hz"); err != nil {
				return nil, err
			}
		case "clip":
			if err := assignString(&out.Clip, value, "censor.clip"); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unknown censor field %q", key)
		}
	}
	return &out, nil
}
