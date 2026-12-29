package stitch

import (
	"fmt"
	"sort"
	"strings"

	"thirdcoast.systems/rewind/pkg/typefaces"
)

// CaptionFontKnown reports whether a family is installed or bundled for captions.
func CaptionFontKnown(family string) bool {
	_, ok := typefaces.Lookup(strings.TrimSpace(family))
	return ok
}

// ValidateCaptionTextStyle ensures a caption mutation will not exceed saved wrap limits.
func ValidateCaptionTextStyle(text string, style CaptionStyle) error {
	if style.MaxLines <= 0 {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	count := 0
	for _, line := range lines {
		if style.MaxCharsPerLine > 0 {
			count += len(wrapTeaserText(line, style.MaxCharsPerLine))
		} else {
			count++
		}
	}
	if count > style.MaxLines {
		return fmt.Errorf("caption text exceeds max_lines %d", style.MaxLines)
	}
	return nil
}

// CanonicalCaptionFont returns the renderer family name for an installed alias.
func CanonicalCaptionFont(family string) string {
	if face, ok := typefaces.Lookup(strings.TrimSpace(family)); ok {
		return face.Family
	}
	return strings.TrimSpace(family)
}

// CaptionFontFamilies returns the installed family names for actionable errors.
func CaptionFontFamilies() []string {
	faces := typefaces.Installed()
	out := make([]string, 0, len(faces))
	for _, face := range faces {
		out = append(out, face.Family)
	}
	sort.Strings(out)
	return out
}

// UnknownCaptionFontError explains which available family names can be used.
func UnknownCaptionFontError(family string) error {
	return fmt.Errorf("unknown font %q; available: %s", family, strings.Join(CaptionFontFamilies(), ", "))
}
