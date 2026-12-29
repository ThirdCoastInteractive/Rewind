package format

import (
	"html"
	"strings"
)

// PlainTitle stores a title with characters, not HTML entities.
// Feed and page titles sometimes arrive already escaped. Decode a few
// times so "&amp;amp;" becomes "&", then stop.
func PlainTitle(title string) string {
	title = strings.TrimSpace(title)
	for i := 0; i < 3; i++ {
		next := html.UnescapeString(title)
		if next == title {
			break
		}
		title = strings.TrimSpace(next)
	}
	return title
}
