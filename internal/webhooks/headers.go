package webhooks

import (
	"encoding/hex"
	"fmt"
	"net/textproto"
	"strings"
	"unicode"

	"thirdcoast.systems/rewind/pkg/encryption"
)

const (
	maxWebhookHeaders = 8
	maxHeaderName     = 64
	maxHeaderValue    = 4096
)

// blockedHeaders are hop-by-hop or Rewind signature headers. A subscription
// cannot replace the signature or the JSON content type.
var blockedHeaders = map[string]struct{}{
	"host":                {},
	"content-length":      {},
	"content-type":        {},
	"connection":          {},
	"transfer-encoding":   {},
	"trailer":             {},
	"upgrade":             {},
	"te":                  {},
	"keep-alive":          {},
	"x-rewind-event":      {},
	"x-rewind-delivery":   {},
	"x-rewind-timestamp":  {},
	"x-rewind-signature":  {},
}

// NormalizeHeaders checks a name/value map and returns canonical names.
// A nil or empty map is no headers.
func NormalizeHeaders(in map[string]string) (map[string]string, []string, error) {
	if len(in) == 0 {
		return nil, nil, nil
	}
	if len(in) > maxWebhookHeaders {
		return nil, nil, fmt.Errorf("too many webhook headers")
	}
	out := make(map[string]string, len(in))
	names := make([]string, 0, len(in))
	seen := map[string]struct{}{}
	for rawName, value := range in {
		name, err := canonicalHeader(rawName)
		if err != nil {
			return nil, nil, err
		}
		if _, ok := seen[strings.ToLower(name)]; ok {
			return nil, nil, fmt.Errorf("duplicate webhook header %s", name)
		}
		if err = validateHeaderValue(value); err != nil {
			return nil, nil, err
		}
		seen[strings.ToLower(name)] = struct{}{}
		out[name] = value
		names = append(names, name)
	}
	sortStrings(names)
	return out, names, nil
}

// SealHeaders encrypts header values. The ciphertext does not contain the
// plaintext, and an empty map stores nothing.
func SealHeaders(enc *encryption.Manager, headers map[string]string) (string, []string, error) {
	norm, names, err := NormalizeHeaders(headers)
	if err != nil {
		return "", nil, err
	}
	if len(norm) == 0 {
		return "", []string{}, nil
	}
	if enc == nil {
		return "", nil, fmt.Errorf("encryption is required to store webhook headers")
	}
	field, err := encryption.Encrypt(enc, norm)
	if err != nil {
		return "", nil, fmt.Errorf("webhook headers could not be stored")
	}
	stored, err := field.Value()
	if err != nil {
		return "", nil, fmt.Errorf("webhook headers could not be stored")
	}
	raw, ok := stored.([]byte)
	if !ok || len(raw) == 0 {
		return "", nil, fmt.Errorf("webhook headers could not be stored")
	}
	return hex.EncodeToString(raw), names, nil
}

// OpenHeaders decrypts a stored header map for one delivery.
// Empty ciphertext is no headers. A failure does not include the stored bytes.
func OpenHeaders(enc *encryption.Manager, ciphertext string) (map[string]string, error) {
	ciphertext = strings.TrimSpace(ciphertext)
	if ciphertext == "" {
		return nil, nil
	}
	if enc == nil {
		return nil, fmt.Errorf("webhook headers unavailable")
	}
	raw, err := hex.DecodeString(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("webhook headers unavailable")
	}
	var field encryption.EncryptedField[map[string]string]
	if err = field.Scan(raw); err != nil {
		return nil, fmt.Errorf("webhook headers unavailable")
	}
	headers, err := encryption.DecryptValue(enc, &field)
	if err != nil {
		return nil, fmt.Errorf("webhook headers unavailable")
	}
	return headers, nil
}

// MaskHeaderNames is the public label for saved headers. Values stay hidden.
func MaskHeaderNames(names []string) string {
	parts := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		parts = append(parts, name+": ••••")
	}
	return strings.Join(parts, ", ")
}

func canonicalHeader(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("header name is required")
	}
	if len(name) > maxHeaderName {
		return "", fmt.Errorf("header name is too long")
	}
	for _, r := range name {
		if r > unicode.MaxASCII || unicode.IsSpace(r) || r == ':' || !isTokenRune(r) {
			return "", fmt.Errorf("header name %q is invalid", raw)
		}
	}
	canonical := textproto.CanonicalMIMEHeaderKey(name)
	if _, blocked := blockedHeaders[strings.ToLower(canonical)]; blocked {
		return "", fmt.Errorf("header %s is reserved", canonical)
	}
	return canonical, nil
}

func validateHeaderValue(value string) error {
	if value == "" {
		return fmt.Errorf("header value is required")
	}
	if len(value) > maxHeaderValue {
		return fmt.Errorf("header value is too long")
	}
	for _, r := range value {
		if r == '\r' || r == '\n' || r == 0 {
			return fmt.Errorf("header value contains a line break")
		}
	}
	return nil
}

func isTokenRune(r rune) bool {
	return r > 32 && r < 127 && !strings.ContainsRune("()<>@,;:\\\"/[]?={}", r)
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		j := i
		for j > 0 && values[j] < values[j-1] {
			values[j], values[j-1] = values[j-1], values[j]
			j--
		}
	}
}
