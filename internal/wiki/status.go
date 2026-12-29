package wiki

import (
	"regexp"
	"strings"
	"unicode"
)

const (
	StatusStub     = "stub"
	StatusThin     = "thin"
	StatusReal     = "real"
	StatusArchived = "archived"
	StatusDraft    = "draft"

	// CoverageThinWindows is the moment count that makes an unseeded empty
	// topic thin. The October 13 audit seed overrides this for the topics it listed.
	CoverageThinWindows = 8

	// ConfidentScore is the match_score at or above which a moment counts as confident.
	ConfidentScore = 0.6
)

// ShortAuthor is the last segment of an updated_by value, for the page meta line.
func ShortAuthor(updatedBy string) string {
	updatedBy = strings.TrimSpace(updatedBy)
	if IsSystemAuthor(updatedBy) {
		return "system"
	}
	if i := strings.LastIndex(updatedBy, ":"); i >= 0 && i < len(updatedBy)-1 {
		return updatedBy[i+1:]
	}
	if updatedBy == "" {
		return "system"
	}
	return updatedBy
}

// IsSystemAuthor reports vault writes that were not made by a person or an agent.
func IsSystemAuthor(updatedBy string) bool {
	updatedBy = strings.TrimSpace(updatedBy)
	return updatedBy == "" || updatedBy == "system" || strings.HasPrefix(updatedBy, "system:")
}

// NextStatus keeps an archived page archived, promotes a human or agent body
// to real, and leaves a seeded stub or thin page alone when the body stays empty.
func NextStatus(current, body, updatedBy string) string {
	if current == StatusArchived || current == StatusDraft {
		return current
	}
	if strings.TrimSpace(body) != "" && !IsSystemAuthor(updatedBy) {
		return StatusReal
	}
	if strings.TrimSpace(body) != "" && current == "" {
		return StatusReal
	}
	if current == "" {
		return StatusStub
	}
	return current
}

// NumberLed reports titles that sort under "#" after Z.
func NumberLed(title string) bool {
	title = strings.TrimSpace(title)
	if title == "" {
		return false
	}
	r := []rune(title)[0]
	return unicode.IsDigit(r)
}

// TitleLetter is the A–Z jump key. Digits and other leading characters are "#".
func TitleLetter(title string) string {
	title = strings.TrimSpace(title)
	if title == "" || NumberLed(title) {
		return "#"
	}
	r := []rune(title)[0]
	if r >= 'a' && r <= 'z' {
		r = r - 'a' + 'A'
	}
	if r >= 'A' && r <= 'Z' {
		return string(r)
	}
	return "#"
}

// CoverageBucket is the most-covered jump group for a moment count.
func CoverageBucket(windows int) string {
	switch {
	case windows >= 50:
		return "50+"
	case windows >= 15:
		return "15–49"
	case windows >= 5:
		return "5–14"
	case windows >= 1:
		return "1–4"
	default:
		return "0"
	}
}

var leadingOtherName = regexp.MustCompile(`^([A-Z][a-z]+(?: [A-Z][a-z]+){1,2})(?: & | Calls )`)

// ClassifyTitle mirrors the match rule in migration 00129.
// A window that leads with a different proper name is weak.
// A title or summary that names the topic is confident.
func ClassifyTitle(topicTitle, windowTitle, summary string) (score float64, reason, label string) {
	topicTitle = strings.TrimSpace(topicTitle)
	windowTitle = strings.TrimSpace(windowTitle)
	if m := leadingOtherName.FindStringSubmatch(windowTitle); len(m) == 2 {
		if !strings.EqualFold(m[1], topicTitle) {
			return 0.35, "window title names " + m[1], m[1]
		}
	}
	if topicTitle != "" && len([]rune(topicTitle)) >= 3 && containsPhrase(windowTitle, topicTitle) {
		return 0.92, "named in window title", ""
	}
	if topicTitle != "" && len([]rune(topicTitle)) >= 3 && containsPhrase(summary, topicTitle) {
		return 0.80, "named in window summary", ""
	}
	return 0.75, "entity match", ""
}

func containsPhrase(haystack, needle string) bool {
	return strings.Contains(strings.ToLower(" "+haystack+" "), strings.ToLower(" "+needle+" "))
}

// FormatRuntime renders a sum of window lengths.
func FormatRuntime(seconds int) string {
	if seconds < 0 {
		seconds = 0
	}
	if seconds < 60 {
		return itoa(seconds) + "s"
	}
	if seconds < 3600 {
		return itoa(seconds/60) + " min"
	}
	h := seconds / 3600
	m := (seconds % 3600) / 60
	if m == 0 {
		return itoa(h) + "h"
	}
	return itoa(h) + "h " + itoa(m) + "m"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [16]byte
	i := len(b)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
