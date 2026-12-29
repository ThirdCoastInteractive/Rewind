package application

import (
	"fmt"
	"os"
	"strings"

	"thirdcoast.systems/rewind/pkg/encryption"
)

// InitEncryptionManager initializes the encryption manager from environment configuration.
// The encryption key should be a 64-character hex string (32 bytes).
// The cipher type can be "chacha20-poly1305" (default), "xchacha20-poly1305", or "aes-256-gcm".
func InitEncryptionManager() (*encryption.Manager, error) {
	key, err := DecodeEncryptionKey(os.Getenv("ENCRYPTION_KEY"))
	if err != nil {
		return nil, err
	}

	// Get cipher type from environment (default: chacha20-poly1305)
	cipherType := os.Getenv("ENCRYPTION_CIPHER")
	if cipherType == "" {
		cipherType = "chacha20-poly1305"
	}

	// Create manager based on cipher type
	var manager *encryption.Manager
	switch strings.ToLower(cipherType) {
	case "chacha20-poly1305":
		manager, err = encryption.NewManagerWithChaCha20Poly1305(key)
	case "xchacha20-poly1305":
		manager, err = encryption.NewManagerWithXChaCha20Poly1305(key)
	case "aes-256-gcm":
		manager, err = encryption.NewManagerWithAES256GCM(key)
	default:
		return nil, fmt.Errorf("unsupported ENCRYPTION_CIPHER: %s (must be chacha20-poly1305, xchacha20-poly1305, or aes-256-gcm)", cipherType)
	}

	if err != nil {
		return nil, fmt.Errorf("create encryption manager: %w", err)
	}

	return manager, nil
}
