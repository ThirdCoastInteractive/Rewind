package webhooks

import (
	"fmt"
	"net/url"
	"strings"
)

// ValidateURL accepts an https URL with a host and no user info.
func ValidateURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("webhook url must be https")
	}
	if strings.Contains(raw, " ") {
		return "", fmt.Errorf("webhook url must be https")
	}
	return u.String(), nil
}
