package youtube

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const maxDescription = 5000

// Chapter is one YouTube timeline marker. The first marker starts at 0.
type Chapter struct {
	Title        string
	StartSeconds float64
}

// WithChapters appends timestamp lines unless the description already includes them.
func WithChapters(description string, chapters []Chapter) (string, error) {
	description = strings.TrimSpace(strings.ReplaceAll(description, "\r\n", "\n"))
	if len(chapters) == 0 {
		return description, nil
	}
	lines := make([]string, 0, len(chapters))
	for _, chapter := range chapters {
		title := strings.TrimSpace(chapter.Title)
		if title == "" {
			continue
		}
		lines = append(lines, formatStamp(chapter.StartSeconds)+" "+title)
	}
	if len(lines) == 0 {
		return description, nil
	}
	block := strings.Join(lines, "\n")
	// Packaging may already contain the chapter list, followed by links or tags.
	// Match complete lines so a timestamp mentioned in prose does not suppress it.
	if strings.Contains("\n"+description+"\n", "\n"+block+"\n") {
		block = description
	} else if description != "" {
		block = description + "\n\n" + block
	}
	if utf8.RuneCountInString(block) > maxDescription {
		return "", fmt.Errorf("youtube description exceeds %d characters", maxDescription)
	}
	return block, nil
}

func formatStamp(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	total := int(seconds)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}
