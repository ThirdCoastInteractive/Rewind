package wiki

import (
	"net/url"
	"regexp"
	"strings"
)

// wikiPersonAnchor matches an opening wikilink anchor produced by RenderHTML.
// The slug runs until a quote, hash, or query.
var wikiPersonAnchor = regexp.MustCompile(`<a href="/wiki/(creator|channel|clipping|topic|docs)/([^"#?]*)[^"]*"([^>]*)>`)

// PaintPersonSwatches inserts a person-color mark inside wikilink anchors.
// colors is keyed by tree/slug. An unsafe value is skipped.
// The link text keeps its existing color. The mark is a separate swatch.
func PaintPersonSwatches(html string, colors map[string]string) string {
	if html == "" || len(colors) == 0 {
		return html
	}
	return wikiPersonAnchor.ReplaceAllStringFunc(html, func(tag string) string {
		parts := wikiPersonAnchor.FindStringSubmatch(tag)
		if len(parts) < 3 {
			return tag
		}
		slug, err := url.PathUnescape(parts[2])
		if err != nil {
			slug = parts[2]
		}
		color := personSwatchColor(colors[parts[1]+"/"+slug])
		if color == "" {
			return tag
		}
		return tag + personSwatchHTML(color)
	})
}

func personSwatchColor(color string) string {
	color = strings.ToLower(strings.TrimSpace(color))
	if len(color) != 7 || color[0] != '#' {
		return ""
	}
	for i := 1; i < 7; i++ {
		c := color[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ""
		}
	}
	return color
}

func personSwatchHTML(color string) string {
	return `<span aria-hidden="true" style="display:inline-block;width:0.75rem;height:0.75rem;margin-right:0.35rem;vertical-align:baseline;background:` + color + `;border:1px solid rgba(128,128,128,.55)"></span>`
}
