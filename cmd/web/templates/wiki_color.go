package templates

import (
	"strings"

	"thirdcoast.systems/rewind/internal/people"
)

// WikiPersonHex is the stored person swatch for a vault page.
// An unknown page or an unsafe value is empty.
func WikiPersonHex(colors map[string]string, tree, slug string) string {
	if len(colors) == 0 {
		return ""
	}
	color := strings.ToLower(strings.TrimSpace(colors[tree+"/"+slug]))
	if !people.ValidPersonColor(color) {
		return ""
	}
	return color
}

// WikiPersonSwatchStyle is the filled mark for WikiPersonHex.
// An unknown page is empty.
func WikiPersonSwatchStyle(colors map[string]string, tree, slug string) string {
	color := WikiPersonHex(colors, tree, slug)
	if color == "" {
		return ""
	}
	return "background:" + color + ";vertical-align:middle"
}
