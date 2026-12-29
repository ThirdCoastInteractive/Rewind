package stitch

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// PictureLook is a picture treatment burned into an export.
// On Settings it covers every segment that does not set its own look.
// On a segment it replaces the project treatment. Nil on a segment inherits.
// The preview player approximates the menu and sliders. Extra is a raw FFmpeg chain.
type PictureLook struct {
	Preset     string   `json:"preset,omitempty"`
	Brightness float64  `json:"brightness,omitempty"`
	Contrast   *float64 `json:"contrast,omitempty"`
	Saturation *float64 `json:"saturation,omitempty"`
	Gamma      *float64 `json:"gamma,omitempty"`
	Hue        float64  `json:"hue,omitempty"`
	Sharpen    float64  `json:"sharpen,omitempty"`
	Blur       float64  `json:"blur,omitempty"`
	Vignette   float64  `json:"vignette,omitempty"`
	Vibrance   float64  `json:"vibrance,omitempty"`
	Extra      string   `json:"extra,omitempty"`
}

// PictureLookFromForm reads the project Look controls.
func PictureLookFromForm(form url.Values) (PictureLook, error) {
	look := PictureLook{Preset: strings.TrimSpace(form.Get("look_preset")), Extra: strings.TrimSpace(form.Get("look_extra"))}
	var err error
	if look.Brightness, err = lookFloat(form, "look_brightness"); err != nil {
		return PictureLook{}, err
	}
	if look.Contrast, err = lookOptionalFloat(form, "look_contrast", 1); err != nil {
		return PictureLook{}, err
	}
	if look.Saturation, err = lookOptionalFloat(form, "look_saturation", 1); err != nil {
		return PictureLook{}, err
	}
	if look.Gamma, err = lookOptionalFloat(form, "look_gamma", 1); err != nil {
		return PictureLook{}, err
	}
	if look.Hue, err = lookFloat(form, "look_hue"); err != nil {
		return PictureLook{}, err
	}
	if look.Sharpen, err = lookFloat(form, "look_sharpen"); err != nil {
		return PictureLook{}, err
	}
	if look.Blur, err = lookFloat(form, "look_blur"); err != nil {
		return PictureLook{}, err
	}
	if look.Vignette, err = lookFloat(form, "look_vignette"); err != nil {
		return PictureLook{}, err
	}
	if look.Vibrance, err = lookFloat(form, "look_vibrance"); err != nil {
		return PictureLook{}, err
	}
	if look.Preset == "none" {
		look.Preset = ""
	}
	if err := look.Validate(); err != nil {
		return PictureLook{}, err
	}
	return look, nil
}

// PictureLookPresets returns the look menu names, including none.
func PictureLookPresets() []string {
	return []string{"none", "grayscale", "sepia", "noir", "punch", "warm", "cool", "negative", "soft", "vivid"}
}

// IsZero reports that the look leaves the picture unchanged.
func (l PictureLook) IsZero() bool {
	return l.Preset == "" && l.Extra == "" && l.Brightness == 0 && l.Hue == 0 && l.Sharpen == 0 && l.Blur == 0 && l.Vignette == 0 && l.Vibrance == 0 && l.Contrast == nil && l.Saturation == nil && l.Gamma == nil
}

// Validate checks menu names, slider bounds, and the extra filter chain.
func (l PictureLook) Validate() error {
	switch l.Preset {
	case "", "grayscale", "sepia", "noir", "punch", "warm", "cool", "negative", "soft", "vivid":
	default:
		return fmt.Errorf("look must be none, grayscale, sepia, noir, punch, warm, cool, negative, soft, or vivid")
	}
	if err := lookRange("brightness", l.Brightness, -1, 1); err != nil {
		return err
	}
	if l.Contrast != nil {
		if err := lookRange("contrast", *l.Contrast, 0, 2); err != nil {
			return err
		}
	}
	if l.Saturation != nil {
		if err := lookRange("saturation", *l.Saturation, 0, 3); err != nil {
			return err
		}
	}
	if l.Gamma != nil {
		if err := lookRange("gamma", *l.Gamma, 0.1, 4); err != nil {
			return err
		}
	}
	if err := lookRange("hue", l.Hue, -180, 180); err != nil {
		return err
	}
	if err := lookRange("sharpen", l.Sharpen, 0, 2); err != nil {
		return err
	}
	if err := lookRange("blur", l.Blur, 0, 20); err != nil {
		return err
	}
	if err := lookRange("vignette", l.Vignette, 0, 1.57); err != nil {
		return err
	}
	if err := lookRange("vibrance", l.Vibrance, -2, 2); err != nil {
		return err
	}
	if _, _, err := ffmpeg.SplitFilterChain(l.Extra); err != nil {
		return fmt.Errorf("extra filters: %w", err)
	}
	return nil
}

// Specs compiles the look into ordered filter specs. Captions are burned after these.
func (l PictureLook) Specs() ([]ffmpeg.FilterSpec, error) {
	if err := l.Validate(); err != nil {
		return nil, err
	}
	look := l.effective()
	var specs []ffmpeg.FilterSpec
	if look.Brightness != 0 || look.contrast() != 1 || look.saturation() != 1 || look.gamma() != 1 {
		specs = append(specs, ffmpeg.FilterSpec{Type: "eq", Params: map[string]any{
			"brightness": look.Brightness,
			"contrast":   look.contrast(),
			"saturation": look.saturation(),
			"gamma":      look.gamma(),
		}})
	}
	if look.Hue != 0 {
		specs = append(specs, ffmpeg.FilterSpec{Type: "hue", Params: map[string]any{"h": look.Hue}})
	}
	if look.Vibrance != 0 {
		specs = append(specs, ffmpeg.FilterSpec{Type: "vibrance", Params: map[string]any{"intensity": look.Vibrance}})
	}
	switch look.Preset {
	case "grayscale", "noir":
		specs = append(specs, ffmpeg.FilterSpec{Type: "grayscale"})
	case "sepia":
		specs = append(specs, ffmpeg.FilterSpec{Type: "sepia"})
	case "negative":
		specs = append(specs, ffmpeg.FilterSpec{Type: "negative"})
	case "warm":
		specs = append(specs, ffmpeg.FilterSpec{Type: "color_temp", Params: map[string]any{"temperature": 4800.0}})
	case "cool":
		specs = append(specs, ffmpeg.FilterSpec{Type: "color_temp", Params: map[string]any{"temperature": 8200.0}})
	}
	if look.Sharpen > 0 {
		specs = append(specs, ffmpeg.FilterSpec{Type: "sharpen", Params: map[string]any{"amount": look.Sharpen}})
	}
	if look.Blur > 0 {
		specs = append(specs, ffmpeg.FilterSpec{Type: "blur", Params: map[string]any{"sigma": look.Blur}})
	}
	if look.Vignette > 0 {
		specs = append(specs, ffmpeg.FilterSpec{Type: "vignette", Params: map[string]any{"angle": look.Vignette}})
	}
	if strings.TrimSpace(look.Extra) != "" {
		specs = append(specs, ffmpeg.FilterSpec{Type: "ffmpeg", Params: map[string]any{"chain": strings.TrimSpace(look.Extra)}})
	}
	return specs, nil
}

// PreviewCSS is a CSS filter approximation of the menu and sliders.
func (l PictureLook) PreviewCSS() string {
	look := l.effective()
	var parts []string
	if look.Brightness != 0 {
		parts = append(parts, fmt.Sprintf("brightness(%.3f)", 1+look.Brightness))
	}
	if look.contrast() != 1 {
		parts = append(parts, fmt.Sprintf("contrast(%.3f)", look.contrast()))
	}
	if look.saturation() != 1 {
		parts = append(parts, fmt.Sprintf("saturate(%.3f)", look.saturation()))
	}
	if look.Hue != 0 {
		parts = append(parts, fmt.Sprintf("hue-rotate(%.1fdeg)", look.Hue))
	}
	if look.Vibrance != 0 {
		parts = append(parts, fmt.Sprintf("saturate(%.3f)", 1+look.Vibrance*0.6))
	}
	switch look.Preset {
	case "grayscale", "noir":
		parts = append(parts, "grayscale(1)")
	case "sepia":
		parts = append(parts, "sepia(.8)")
	case "negative":
		parts = append(parts, "invert(1)")
	case "warm":
		parts = append(parts, "sepia(.35)")
	case "cool":
		parts = append(parts, "hue-rotate(18deg)", "saturate(.85)")
	}
	if look.Blur > 0 {
		parts = append(parts, fmt.Sprintf("blur(%.2fpx)", look.Blur))
	}
	return strings.Join(parts, " ")
}

func (l PictureLook) effective() PictureLook {
	out := l
	if out.Contrast == nil {
		switch out.Preset {
		case "noir":
			out.Contrast = lookPtr(1.2)
		case "punch":
			out.Contrast = lookPtr(1.12)
		}
	}
	if out.Saturation == nil && out.Preset == "punch" {
		out.Saturation = lookPtr(1.1)
	}
	if out.Blur == 0 && out.Preset == "soft" {
		out.Blur = 0.8
	}
	if out.Vibrance == 0 && out.Preset == "vivid" {
		out.Vibrance = 0.45
	}
	return out
}

func (l PictureLook) contrast() float64 {
	if l.Contrast == nil {
		return 1
	}
	return *l.Contrast
}

func (l PictureLook) saturation() float64 {
	if l.Saturation == nil {
		return 1
	}
	return *l.Saturation
}

func (l PictureLook) gamma() float64 {
	if l.Gamma == nil {
		return 1
	}
	return *l.Gamma
}

// ContrastForm is the contrast slider value, including a menu default.
func (l PictureLook) ContrastForm() float64 { return l.effective().contrast() }

// SaturationForm is the saturation slider value, including a menu default.
func (l PictureLook) SaturationForm() float64 { return l.effective().saturation() }

// GammaForm is the gamma slider value.
func (l PictureLook) GammaForm() float64 { return l.effective().gamma() }

// BlurForm is the blur slider value, including the Soft menu default.
func (l PictureLook) BlurForm() float64 { return l.effective().Blur }

// VibranceForm is the vibrance slider value, including the Vivid menu default.
func (l PictureLook) VibranceForm() float64 { return l.effective().Vibrance }

// AppendPictureFilters appends the picture look to a saved project filter list.
// An empty look leaves the saved list unchanged. A look cannot be attached to a filter value that is not a list.
func AppendPictureFilters(filter json.RawMessage, picture *PictureLook) ([]byte, error) {
	var extra []ffmpeg.FilterSpec
	if picture != nil {
		var err error
		extra, err = picture.Specs()
		if err != nil {
			return nil, err
		}
	}
	raw := strings.TrimSpace(string(filter))
	if len(extra) == 0 {
		if raw == "" || raw == "null" {
			return []byte("[]"), nil
		}
		return []byte(raw), nil
	}
	var specs []ffmpeg.FilterSpec
	if raw == "" || raw == "null" {
		raw = "[]"
	}
	if err := json.Unmarshal([]byte(raw), &specs); err != nil {
		return nil, fmt.Errorf("project filter list cannot take a look: %w", err)
	}
	specs = append(specs, extra...)
	return json.Marshal(specs)
}

func lookFloat(form url.Values, key string) (float64, error) {
	text := strings.TrimSpace(form.Get(key))
	if text == "" {
		return 0, nil
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, fmt.Errorf("%s must be a number", strings.TrimPrefix(key, "look_"))
	}
	return value, nil
}

func lookOptionalFloat(form url.Values, key string, neutral float64) (*float64, error) {
	text := strings.TrimSpace(form.Get(key))
	if text == "" {
		return nil, nil
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, fmt.Errorf("%s must be a number", strings.TrimPrefix(key, "look_"))
	}
	if value == neutral {
		return nil, nil
	}
	return &value, nil
}

func lookRange(name string, value, min, max float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < min || value > max {
		return fmt.Errorf("%s must be from %g to %g", name, min, max)
	}
	return nil
}

func lookPtr(v float64) *float64 { return &v }
