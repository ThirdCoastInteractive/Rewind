package templates

import (
	"strings"
	"testing"
)

func TestDownloadErrorSummary(t *testing.T) {
	prefix := "ytdlp: command failed (exit 1): " + strings.Repeat("--flag ", 40) + "ERROR: "
	for raw, want := range map[string]string{
		prefix + "[fourthwall] show: Unable to download webpage: curl: (28) Connection timed out after 20000 milliseconds": "connection timed out",
		prefix + "Unable to download video subtitles for 'en': HTTP Error 429: Too Many Requests":                          "subtitle request (HTTP 429)",
		prefix + "Unable to download video data: HTTP Error 429":                                                           "video data",
		"Disk full": "Disk full",
	} {
		if got := downloadErrorSummary(raw); !strings.Contains(got, want) || strings.Contains(got, "--flag") {
			t.Errorf("summary %q, want %q", got, want)
		}
	}
}
