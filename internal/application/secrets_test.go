package application

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDecodeEncryptionKeyRejectsPublishedPlaceholder(t *testing.T) {
	_, err := DecodeEncryptionKey("0000000000000000000000000000000000000000000000000000000000000000")
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "placeholder"))
}

func TestValidateSessionSecretRejectsPublishedPlaceholder(t *testing.T) {
	require.Error(t, ValidateSessionSecret("change-me-please"))
	require.Error(t, ValidateSessionSecret(""))
	require.NoError(t, ValidateSessionSecret("a-real-session-secret-value"))
}

func TestValidateServiceTokensRejectsEncryptionKeyReuse(t *testing.T) {
	key := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	t.Setenv("ENCRYPTION_KEY", key)
	t.Setenv("VISION_URL", "http://rewind-ml:3003")
	t.Setenv("VISION_TOKEN", key)
	t.Setenv("DIARIZE_URL", "")
	t.Setenv("AUDIO_EVENTS_URL", "")
	err := ValidateServiceTokens()
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "VISION_TOKEN"))
}

func TestValidateServiceTokensAcceptsDistinctToken(t *testing.T) {
	t.Setenv("ENCRYPTION_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("VISION_URL", "http://rewind-ml:3003")
	t.Setenv("VISION_TOKEN", "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210")
	t.Setenv("DIARIZE_URL", "http://rewind-ml:3005")
	t.Setenv("DIARIZE_TOKEN", "1111111111111111111111111111111111111111111111111111111111111111")
	t.Setenv("AUDIO_EVENTS_URL", "")
	require.NoError(t, ValidateServiceTokens())
}
