// Package publicurl builds public links from explicit instance configuration.
package publicurl

import (
	"fmt"
	"net/url"
	"os"
	"strings"
)

func Absolute(relative string) (string, error) {
	base := strings.TrimSpace(os.Getenv("BASE_URL"))
	if base == "" {
		base = "http://localhost:8080"
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("BASE_URL must be an absolute public HTTP(S) URL")
	}
	target, err := url.Parse(relative)
	if err != nil || target.IsAbs() || target.Host != "" || !strings.HasPrefix(target.Path, "/") {
		return "", fmt.Errorf("invalid public path")
	}
	return parsed.ResolveReference(target).String(), nil
}
