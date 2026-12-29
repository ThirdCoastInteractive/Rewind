package ffmpeg

import "fmt"

// StripControlFilters drops stitch UI flags that are not ffmpeg filters.
func StripControlFilters(specs []FilterSpec) []FilterSpec {
	out := make([]FilterSpec, 0, len(specs))
	for _, s := range specs {
		if s.Type == "match_loudness" || s.Type == "burn_captions" {
			continue
		}
		out = append(out, s)
	}
	return out
}

// LookFilterSpecs maps Stitch look chips onto existing filter specs.
func LookFilterSpecs(look string) []FilterSpec {
	switch look {
	case "punch":
		return []FilterSpec{
			{Type: "contrast", Params: map[string]any{"value": 1.12}},
			{Type: "saturation", Params: map[string]any{"value": 1.1}},
		}
	case "warm":
		return []FilterSpec{{Type: "color_temp", Params: map[string]any{"temperature": 4800.0}}}
	case "cool":
		return []FilterSpec{{Type: "color_temp", Params: map[string]any{"temperature": 8200.0}}}
	case "noir":
		return []FilterSpec{
			{Type: "grayscale"},
			{Type: "contrast", Params: map[string]any{"value": 1.2}},
		}
	default:
		return nil
	}
}

// AppendStitchMix adds look and trim gain onto compiled per-segment filters.
// Export loudness normalization is applied once to the completed mix.
func AppendStitchMix(video, audio []string, look string, gainDb float64) (v, a []string) {
	v, a = video, audio
	if specs := LookFilterSpecs(look); len(specs) > 0 {
		if lv, la, err := CompileFilterStrings(specs, nil); err == nil {
			v = append(v, lv...)
			a = append(a, la...)
		}
	}
	a = RemoveLoudnormFilters(a)
	if gainDb != 0 {
		a = append(a, fmt.Sprintf("volume=%.3fdB", gainDb))
	}
	return v, a
}
