package audioevents

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// FingerprintFile returns a stable, cheap identity for a local media file or remote source URL.
// Local files use resolved path and size without reading video bytes. Modification time is
// omitted: a bind mount can report a new mtime for an unchanged file and that was enqueueing
// a fresh diarize, audio, and context job on every check.
func FingerprintFile(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("media path is empty")
	}
	identity := ""
	if parsed, err := url.Parse(path); err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
		query := parsed.Query()
		for key := range query {
			if isSigningQueryParameter(key) {
				query.Del(key)
			}
		}
		parsed.RawQuery = query.Encode()
		parsed.Fragment = ""
		identity = "rewind-media-url-v1\n" + parsed.String()
	} else {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return "", fmt.Errorf("resolve media path: %w", err)
		}
		resolved, err = filepath.Abs(resolved)
		if err != nil {
			return "", err
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return "", fmt.Errorf("stat media path: %w", err)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("media path is not a regular file")
		}
		identity = fmt.Sprintf("rewind-media-v2\n%s\n%d", filepath.Clean(resolved), info.Size())
	}
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:]), nil
}

func isSigningQueryParameter(key string) bool {
	key = strings.ToLower(key)
	switch key {
	case "exp", "expires", "sig", "signature",
		"x-amz-algorithm", "x-amz-credential", "x-amz-date", "x-amz-expires",
		"x-amz-signedheaders", "x-amz-signature", "x-amz-security-token",
		"x-goog-algorithm", "x-goog-credential", "x-goog-date", "x-goog-expires",
		"x-goog-signedheaders", "x-goog-signature":
		return true
	default:
		return false
	}
}
