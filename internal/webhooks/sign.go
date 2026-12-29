package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// replayWindow is how far a signed timestamp may sit from now.
const replayWindow = 5 * time.Minute

// Sign is HMAC-SHA256 over the decimal unix timestamp, a dot, and the raw body.
func Sign(secret string, timestamp int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// Verify checks the signature and rejects a timestamp more than five minutes off.
// The signature may be hex or a sha256= prefix plus hex.
func Verify(secret, timestamp, signature string, body []byte, now time.Time) error {
	ts, err := strconv.ParseInt(strings.TrimSpace(timestamp), 10, 64)
	if err != nil {
		return fmt.Errorf("invalid timestamp")
	}
	delta := now.Unix() - ts
	if delta < 0 {
		delta = -delta
	}
	if delta > int64(replayWindow/time.Second) {
		return fmt.Errorf("timestamp is more than 5 minutes off")
	}
	got := strings.TrimPrefix(strings.TrimSpace(signature), "sha256=")
	want := Sign(secret, ts, body)
	if !hmac.Equal([]byte(got), []byte(want)) {
		return fmt.Errorf("invalid signature")
	}
	return nil
}
