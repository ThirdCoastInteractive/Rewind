package application

import (
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

// DecodeEncryptionKey returns the 32-byte key from hex. The published all-zero
// example is rejected so a copied .env cannot boot with a public key.
func DecodeEncryptionKey(keyHex string) ([]byte, error) {
	keyHex = strings.TrimSpace(keyHex)
	if keyHex == "" {
		return nil, fmt.Errorf("ENCRYPTION_KEY environment variable not set")
	}
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		return nil, fmt.Errorf("invalid ENCRYPTION_KEY format (must be 64-char hex string): %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("ENCRYPTION_KEY must be exactly 32 bytes (64 hex chars), got %d bytes", len(key))
	}
	if allZero(key) {
		return nil, fmt.Errorf("ENCRYPTION_KEY is the published all-zero placeholder; generate one with: openssl rand -hex 32")
	}
	return key, nil
}

// ValidateSessionSecret rejects an empty value and the secrets shipped in old .env examples.
func ValidateSessionSecret(secret string) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return fmt.Errorf("SESSION_SECRET is not set; generate one with: openssl rand -hex 32")
	}
	switch strings.ToLower(secret) {
	case "change-me-please", "change-me", "changeme", "secret", "password":
		return fmt.Errorf("SESSION_SECRET is a published placeholder; generate one with: openssl rand -hex 32")
	default:
		return nil
	}
}

// ValidatePostgresPassword rejects the password shipped in .env.example.
func ValidatePostgresPassword() error {
	password := strings.TrimSpace(os.Getenv("POSTGRES_PASSWORD"))
	if strings.EqualFold(password, "change-me-please") || strings.EqualFold(password, "changeme") {
		return fmt.Errorf("POSTGRES_PASSWORD is a published placeholder; choose a different password")
	}
	dsn := strings.ToLower(os.Getenv("DATABASE_DSN"))
	if strings.Contains(dsn, ":change-me-please@") || strings.Contains(dsn, ":changeme@") {
		return fmt.Errorf("DATABASE_DSN uses the published placeholder database password")
	}
	return nil
}

// ValidateServiceTokens requires a distinct bearer for each sidecar whose URL is set.
// The encryption key must not travel between containers as that bearer.
func ValidateServiceTokens() error {
	key := strings.TrimSpace(os.Getenv("ENCRYPTION_KEY"))
	pairs := [][2]string{
		{"VISION_TOKEN", "VISION_URL"},
		{"DIARIZE_TOKEN", "DIARIZE_URL"},
		{"AUDIO_EVENTS_TOKEN", "AUDIO_EVENTS_URL"},
	}
	for _, pair := range pairs {
		if strings.TrimSpace(os.Getenv(pair[1])) == "" {
			continue
		}
		token := strings.TrimSpace(os.Getenv(pair[0]))
		if token == "" {
			return fmt.Errorf("%s is required when %s is set; generate one with: openssl rand -hex 32", pair[0], pair[1])
		}
		if strings.EqualFold(token, "change-me-please") || strings.EqualFold(token, "changeme") || isZeroHex(token) {
			return fmt.Errorf("%s is a published placeholder; generate one with: openssl rand -hex 32", pair[0])
		}
		if key != "" && subtle.ConstantTimeCompare([]byte(token), []byte(key)) == 1 {
			return fmt.Errorf("%s must not be the same secret as ENCRYPTION_KEY", pair[0])
		}
	}
	return nil
}

// ValidateProcessSecrets is the rewind process gate: encryption, session, database password, and sidecar tokens.
func ValidateProcessSecrets() error {
	if _, err := DecodeEncryptionKey(os.Getenv("ENCRYPTION_KEY")); err != nil {
		return err
	}
	if err := ValidateSessionSecret(os.Getenv("SESSION_SECRET")); err != nil {
		return err
	}
	if err := ValidatePostgresPassword(); err != nil {
		return err
	}
	return ValidateServiceTokens()
}

// ValidateMLSecrets is the rewind-ml gate. Session cookies are not its job.
func ValidateMLSecrets() error {
	if _, err := DecodeEncryptionKey(os.Getenv("ENCRYPTION_KEY")); err != nil {
		return err
	}
	if err := ValidatePostgresPassword(); err != nil {
		return err
	}
	return ValidateServiceTokens()
}

func allZero(key []byte) bool {
	for _, b := range key {
		if b != 0 {
			return false
		}
	}
	return true
}

func isZeroHex(value string) bool {
	key, err := hex.DecodeString(strings.TrimSpace(value))
	if err != nil || len(key) == 0 {
		return false
	}
	return allZero(key)
}
