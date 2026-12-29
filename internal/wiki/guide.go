package wiki

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	heading3Pattern   = regexp.MustCompile(`(?m)^### `)
	stitchPattern     = regexp.MustCompile(`/stitch/`)
	clockPattern      = regexp.MustCompile(`\d{1,2}:\d{2}:\d{2}`)
	wikiLinkPattern   = regexp.MustCompile(`\[\[([^\]|#]+)`)
	guideH1Pattern    = regexp.MustCompile(`(?s)<h1\b[^>]*>.*?</h1>`)
	guideVideoPattern = regexp.MustCompile(`/videos/([0-9a-fA-F-]{36})`)
	guideStitchAnchor = regexp.MustCompile(`<a href="([^"]*/stitch/[^"]*)"`)
	fullVideoID       = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	shortVideoID      = regexp.MustCompile(`^[0-9a-fA-F]{8}$`)
)

// BodyStats counts the clipping-page figures the index shows:
// level-3 headings, stitch links, h:mm:ss timestamps, and unique wikilinks.
func BodyStats(body string) (nights, stitches, stamps, links int) {
	nights = len(heading3Pattern.FindAllString(body, -1))
	stitches = len(stitchPattern.FindAllString(body, -1))
	stamps = len(clockPattern.FindAllString(body, -1))
	seen := map[string]struct{}{}
	for _, m := range wikiLinkPattern.FindAllStringSubmatch(body, -1) {
		key := strings.TrimSpace(m[1])
		if key != "" {
			seen[key] = struct{}{}
		}
	}
	return nights, stitches, stamps, len(seen)
}

// GuideHTML drops the page H1, turns stitch links into chips, and turns
// timestamps into seek pills when a video link sits earlier in the page.
func GuideHTML(html string) string {
	if loc := guideH1Pattern.FindStringIndex(html); loc != nil {
		html = html[:loc[0]] + html[loc[1]:]
	}
	html = guideStitchAnchor.ReplaceAllString(html, `<a class="wiki-stitch" href="$1"`)
	return timestampPills(html)
}

// videoPrefixes maps an 8-character id prefix to the full video id when the
// page names that video in full somewhere. Clipping notes write `e4717f46`
// next to a clock and the full id later in a heading.
func videoPrefixes(html string) map[string]string {
	seen := map[string]string{}
	ambiguous := map[string]bool{}
	for _, id := range fullVideoID.FindAllString(html, -1) {
		prefix := strings.ToLower(id[:8])
		if ambiguous[prefix] {
			continue
		}
		if prev, ok := seen[prefix]; ok && !strings.EqualFold(prev, id) {
			delete(seen, prefix)
			ambiguous[prefix] = true
			continue
		}
		seen[prefix] = id
	}
	return seen
}

func timestampPills(html string) string {
	prefixes := videoPrefixes(html)
	var b strings.Builder
	lastVideo := ""
	i := 0
	for i < len(html) {
		if html[i] == '<' {
			j := strings.IndexByte(html[i:], '>')
			if j < 0 {
				b.WriteString(html[i:])
				break
			}
			tag := html[i : i+j+1]
			if m := guideVideoPattern.FindStringSubmatch(tag); m != nil {
				lastVideo = m[1]
			}
			b.WriteString(tag)
			i += j + 1
			continue
		}
		j := strings.IndexByte(html[i:], '<')
		if j < 0 {
			j = len(html) - i
		}
		chunk := html[i : i+j]
		b.WriteString(replaceClocks(chunk, lastVideo))
		lastVideo = absorbVideoRef(chunk, lastVideo, prefixes)
		i += j
	}
	return b.String()
}

func absorbVideoRef(text, videoID string, prefixes map[string]string) string {
	if ids := fullVideoID.FindAllString(text, -1); len(ids) > 0 {
		videoID = ids[len(ids)-1]
	}
	trimmed := strings.TrimSpace(text)
	if shortVideoID.MatchString(trimmed) {
		if id, ok := prefixes[strings.ToLower(trimmed)]; ok {
			videoID = id
		}
	}
	return videoID
}

func replaceClocks(text, videoID string) string {
	return clockPattern.ReplaceAllStringFunc(text, func(clock string) string {
		secs := clockToSeconds(clock)
		if videoID == "" {
			return `<span class="wiki-ts">` + clock + `</span>`
		}
		return fmt.Sprintf(`<a class="wiki-ts" href="/videos/%s?t=%d">%s</a>`, videoID, secs, clock)
	})
}

func clockToSeconds(clock string) int {
	parts := strings.Split(clock, ":")
	if len(parts) != 3 {
		return 0
	}
	h, _ := strconv.Atoi(parts[0])
	m, _ := strconv.Atoi(parts[1])
	s, _ := strconv.Atoi(parts[2])
	if m > 59 || s > 59 || h < 0 {
		return 0
	}
	return h*3600 + m*60 + s
}
