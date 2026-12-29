package components

import "strings"

// speakerSwatches are stable display colors for diarization labels.
// The same label keeps the same color on the timeline and in the transcript.
var speakerSwatches = [...]string{
	"#60a5fa",
	"#a78bfa",
	"#f472b6",
	"#4ade80",
	"#fbbf24",
	"#38bdf8",
	"#fb7185",
	"#c4b5fd",
}

// SpeakerSwatch returns the display color for a speaker label.
// The raw label is not part of the result.
func SpeakerSwatch(label string) string {
	label = strings.ToLower(strings.TrimSpace(label))
	if label == "" {
		label = "anonymous"
	}
	hash := 0
	for _, r := range label {
		hash = hash*31 + int(r)
	}
	if hash < 0 {
		hash = -hash
	}
	return speakerSwatches[hash%len(speakerSwatches)]
}

// SpeakerColorStyle is a CSS color declaration for a stored person swatch.
// An unsafe value is empty.
func SpeakerColorStyle(color string) string {
	color = SafeSpeakerColor(color)
	if color == "" {
		return ""
	}
	return "color:" + color
}

// SpeakerSwatchStyle is the filled mark for a stored person swatch.
// An unsafe value is empty.
func SpeakerSwatchStyle(color string) string {
	color = SafeSpeakerColor(color)
	if color == "" {
		return ""
	}
	return "background:" + color
}

// SpeakerBadgeStyle is the chip's left bar for a stored person swatch.
// An unsafe value is empty.
func SpeakerBadgeStyle(badge SpeakerBadge) string {
	color := SafeSpeakerColor(badge.Color)
	if color == "" {
		return ""
	}
	return "border-left:4px solid " + color
}

// SafeSpeakerColor returns color when it is a #rrggbb value safe to paint.
// Any other string is empty so the hashed swatch stays in use.
func SafeSpeakerColor(color string) string {
	color = strings.TrimSpace(color)
	if len(color) != 7 || color[0] != '#' {
		return ""
	}
	for i := 1; i < len(color); i++ {
		c := color[i]
		switch {
		case c >= '0' && c <= '9':
		case c >= 'a' && c <= 'f':
		case c >= 'A' && c <= 'F':
		default:
			return ""
		}
	}
	return color
}

// TranscriptCueStyle is the speaker color bar for one transcript row.
// A stored #rrggbb wins. Otherwise the bar follows the primary speaker.
// A cue with no speaker gets no bar.
func TranscriptCueStyle(cue TranscriptCue) string {
	color := SafeSpeakerColor(cue.SpeakerColor)
	if color == "" {
		if strings.TrimSpace(cue.PrimarySpeaker) != "" {
			color = SpeakerSwatch(cue.PrimarySpeaker)
		} else if len(cue.Speakers) > 0 {
			color = SpeakerSwatch(cue.Speakers[0].Speaker)
		}
	}
	if color == "" || strings.ContainsAny(color, ";{}") {
		return ""
	}
	return "border-left:4px solid " + color
}

// transcriptNameColor is the fallback label color when no badge is shown.
// A stored #rrggbb wins over the hashed swatch.
func transcriptNameColor(cue TranscriptCue) string {
	if color := SafeSpeakerColor(cue.SpeakerColor); color != "" {
		return color
	}
	return SpeakerSwatch(cue.PrimarySpeaker)
}

// TranscriptPrimaryName is the primary speaker's display name, or the label
// when no mapped name is on the cue.
func TranscriptPrimaryName(cue TranscriptCue) string {
	label := strings.TrimSpace(cue.PrimarySpeaker)
	if label == "" {
		return ""
	}
	if badge, ok := transcriptPrimaryBadge(cue); ok {
		if name := strings.TrimSpace(badge.DisplayName); name != "" {
			return name
		}
	}
	return label
}

func rawPrimaryBadge(cue TranscriptCue) (SpeakerBadge, bool) {
	label := strings.TrimSpace(cue.PrimarySpeaker)
	if label == "" {
		return SpeakerBadge{}, false
	}
	for _, badge := range cue.Speakers {
		if strings.EqualFold(strings.TrimSpace(badge.Speaker), label) {
			return badge, true
		}
	}
	return SpeakerBadge{}, false
}

// transcriptPrimaryBadge is the primary speaker's chip. Another badge for the
// same person is folded in so a wiki link on that label is not dropped.
// Primary selection itself stays on the cue.
func transcriptPrimaryBadge(cue TranscriptCue) (SpeakerBadge, bool) {
	primary, ok := rawPrimaryBadge(cue)
	if !ok {
		return SpeakerBadge{}, false
	}
	group := []SpeakerBadge{primary}
	for _, badge := range cue.Speakers {
		if strings.EqualFold(strings.TrimSpace(badge.Speaker), strings.TrimSpace(cue.PrimarySpeaker)) {
			continue
		}
		if sameSpeakerPerson(primary, badge) {
			group = append(group, badge)
		}
	}
	if len(group) == 1 {
		return primary, true
	}
	return collapseSpeakerBadgeGroup(group), true
}

// TranscriptAlsoSpeakingLabel is the other overlapping speakers, as a small
// chip. It is empty when the cue has no primary, so a second speaker is never
// shown as the only one.
func TranscriptAlsoSpeakingLabel(cue TranscriptCue) string {
	if strings.TrimSpace(cue.PrimarySpeaker) == "" || len(cue.AlsoSpeaking) == 0 {
		return ""
	}
	primary, hasPrimary := rawPrimaryBadge(cue)
	names := make([]string, 0, len(cue.AlsoSpeaking))
	for _, label := range cue.AlsoSpeaking {
		label = strings.TrimSpace(label)
		if label == "" || strings.EqualFold(label, cue.PrimarySpeaker) {
			continue
		}
		name := label
		var matched SpeakerBadge
		found := false
		for _, badge := range cue.Speakers {
			if strings.EqualFold(strings.TrimSpace(badge.Speaker), label) {
				matched = badge
				found = true
				if display := strings.TrimSpace(badge.DisplayName); display != "" {
					name = display
				}
				break
			}
		}
		if hasPrimary && found && sameSpeakerPerson(primary, matched) {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return ""
	}
	return "+ " + strings.Join(names, ", ")
}
