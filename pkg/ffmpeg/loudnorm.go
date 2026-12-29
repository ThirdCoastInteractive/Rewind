package ffmpeg

import (
	"strconv"
	"strings"
)

const DefaultLoudnessI = -14.0

const ExportLoudnormFilter = "loudnorm=I=-14:TP=-1:LRA=11"

// ExportAudioFormatFilter pins the mix at 48 kHz stereo. The AAC encoder
// lists 96 kHz first, and loudnorm accepts every rate, so the link between
// them otherwise becomes 96 kHz.
const ExportAudioFormatFilter = "aformat=sample_rates=48000:sample_fmts=fltp:channel_layouts=stereo"

// ExportAudioTail is the final loudness pass plus the 48 kHz pin. The pin
// has to follow loudnorm so that filter does not upsample the mix.
func ExportAudioTail() string {
	return ExportLoudnormFilter + "," + ExportAudioFormatFilter
}

// RemoveLoudnormFilters removes legacy per-source normalization before the
// completed export mix receives its fixed final normalization.
func RemoveLoudnormFilters(filters []string) []string {
	out := make([]string, 0, len(filters))
	for _, filter := range filters {
		trimmed := strings.TrimSpace(filter)
		if trimmed == "loudnorm" || strings.HasPrefix(trimmed, "loudnorm=") {
			continue
		}
		out = append(out, filter)
	}
	return out
}

// FinalExportAudioFilters replaces legacy loudnorm with the fixed export
// normalization at the end of the completed audio chain.
func FinalExportAudioFilters(filters []string) []string {
	return append(RemoveLoudnormFilters(filters), ExportLoudnormFilter, ExportAudioFormatFilter)
}

// LoudnormFilter builds the export loudnorm stage.
// Zero integrated loudness or LRA uses -14 and 11. True peak 0 is 0 dBTP.
// The default targets return ExportLoudnormFilter unchanged.
func LoudnormFilter(integrated, truePeak, lra float64) string {
	if integrated == 0 {
		integrated = DefaultLoudnessI
	}
	if lra == 0 {
		lra = 11
	}
	if integrated == DefaultLoudnessI && truePeak == -1 && lra == 11 {
		return ExportLoudnormFilter
	}
	return "loudnorm=I=" + formatLoudnorm(integrated) + ":TP=" + formatLoudnorm(truePeak) + ":LRA=" + formatLoudnorm(lra)
}

func formatLoudnorm(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// WithExportLoudnorm replaces the fixed export loudnorm stage.
// An empty filter keeps ExportLoudnormFilter.
func WithExportLoudnorm(filter string) Option {
	return OptionFunc(func(cmd *Command) {
		cmd.exportLoudnorm = strings.TrimSpace(filter)
	})
}

// ExportAudioFiltersFor applies a custom loudnorm stage, or the fixed one when filter is empty.
func ExportAudioFiltersFor(filters []string, loudnorm string) []string {
	if strings.TrimSpace(loudnorm) == "" {
		return FinalExportAudioFilters(filters)
	}
	return append(RemoveLoudnormFilters(filters), loudnorm, ExportAudioFormatFilter)
}
