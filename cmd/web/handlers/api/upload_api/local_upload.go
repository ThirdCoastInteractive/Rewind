package upload_api

import (
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var localUploadDatePattern = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})-(\d{2})-(\d{2})(?:[^0-9]|$)`)

// localUploadTitle is the archive title for a local filename. A trailing
// ".video" before the container extension is a file-type marker, not part of the title.
func localUploadTitle(filename string) string {
	base := strings.TrimSpace(strings.TrimSuffix(filename, filepath.Ext(filename)))
	if strings.EqualFold(filepath.Ext(base), ".video") {
		stripped := strings.TrimSpace(strings.TrimSuffix(base, filepath.Ext(base)))
		if stripped != "" && stripped != "." && stripped != ".." {
			return stripped
		}
	}
	return base
}

// localUploadDate prefers a YYYY-MM-DD in the filename. Otherwise it is today.
func localUploadDate(filename string, now time.Time) string {
	match := localUploadDatePattern.FindStringSubmatch(filename)
	if match == nil {
		return now.Format("20060102")
	}
	parsed, err := time.Parse("2006-01-02", match[1]+"-"+match[2]+"-"+match[3])
	if err != nil {
		return now.Format("20060102")
	}
	return parsed.Format("20060102")
}
