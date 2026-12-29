package agent

import (
	"strings"
	"testing"
	"time"
)

func TestClockLineNamesToday(t *testing.T) {
	line := clockLine(time.Date(2026, 10, 3, 15, 4, 5, 0, time.UTC))
	for _, want := range []string{"Saturday, 2026-10-03", "UTC", "current_time", "Never default to 2024"} {
		if !strings.Contains(line, want) {
			t.Fatalf("clock line %q missing %q", line, want)
		}
	}
}
