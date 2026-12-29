package stitch

import (
	"fmt"
	"strings"
)

type OutputChoice struct{ Value, Label string }
type OutputChoices []OutputChoice

var (
	ExportFormats   = OutputChoices{{"mp4", "MP4"}, {"webm", "WebM"}}
	ExportQualities = OutputChoices{{"preview", "Preview"}, {"high", "High"}, {"max", "Max"}}
	CaptionModes    = OutputChoices{{"none", "None"}, {"burn", "Burn into video"}, {"srt", "SRT sidecar"}, {"vtt", "VTT sidecar"}}
)

func (choices OutputChoices) validate(field, value string) error {
	for _, option := range choices {
		if option.Value == value {
			return nil
		}
	}
	return fmt.Errorf("invalid %s %q (expected one of %s)", field, value, strings.Join(choices.Values(), ", "))
}

func (choices OutputChoices) Values() []string {
	values := make([]string, 0, len(choices))
	for _, option := range choices {
		values = append(values, option.Value)
	}
	return values
}

// Empty choices inherit renderer defaults. Editors may also save unrelated
// settings on older projects that already contain an unsupported choice.
func validateChangedOutputChoices(previous, next Settings) error {
	for _, field := range []struct {
		name, previous, next string
		options              OutputChoices
	}{
		{"format", previous.Format, next.Format, ExportFormats},
		{"quality", previous.Quality, next.Quality, ExportQualities},
		{"caption mode", previous.CaptionMode, next.CaptionMode, CaptionModes},
	} {
		value := strings.TrimSpace(field.next)
		if value != "" && value != strings.TrimSpace(field.previous) {
			if err := field.options.validate(field.name, value); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateOutputChoices(o RenderOptions, kind string) error {
	// PNG is an output for an individual frame, never a saved project format.
	if kind != "frame" || o.Format != "png" {
		if err := ExportFormats.validate("format", o.Format); err != nil {
			return err
		}
	}
	if err := ExportQualities.validate("quality", o.Quality); err != nil {
		return err
	}
	return CaptionModes.validate("caption mode", o.CaptionMode)
}
