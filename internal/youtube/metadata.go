package youtube

import (
	"fmt"
	"strings"
)

// ValidateUploadMetadata requires the publishing text before an upload can start.
// Whitespace-only fields and tag lists containing only blank entries are missing.
func ValidateUploadMetadata(title, description string, tags []string) error {
	missing := []string{}
	if strings.TrimSpace(title) == "" {
		missing = append(missing, "title")
	}
	if strings.TrimSpace(description) == "" {
		missing = append(missing, "description")
	}
	if len(trimTags(tags)) == 0 {
		missing = append(missing, "tags (at least one)")
	}
	if len(missing) != 0 {
		return fmt.Errorf("YouTube upload blocked: add %s before uploading", strings.Join(missing, ", "))
	}
	return nil
}
