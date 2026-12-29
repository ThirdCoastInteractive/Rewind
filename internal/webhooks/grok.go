package webhooks

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	// DeliveryRewind is a signed Rewind event envelope.
	DeliveryRewind = "rewind"
	// DeliveryGrokBot posts the event to a Grok Bot routine webhook.
	DeliveryGrokBot = "grok_bot"
)

// NormalizeDelivery accepts rewind, grok_bot, or blank (rewind).
func NormalizeDelivery(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DeliveryRewind, nil
	}
	if raw == DeliveryRewind || raw == DeliveryGrokBot {
		return raw, nil
	}
	return "", fmt.Errorf("delivery must be rewind or grok_bot")
}

// GrokAuthorization turns a routine key into an Authorization header value.
// The key may be the raw secret, "Bearer <key>", or the full header line.
func GrokAuthorization(key string) (string, error) {
	key = strings.TrimSpace(key)
	lower := strings.ToLower(key)
	if strings.HasPrefix(lower, "authorization:") {
		key = strings.TrimSpace(key[len("authorization:"):])
		lower = strings.ToLower(key)
	}
	if strings.HasPrefix(lower, "bearer ") {
		key = strings.TrimSpace(key[len("bearer "):])
	}
	if key == "" {
		return "", fmt.Errorf("grok bot key is required")
	}
	if len(key) > 2000 {
		return "", fmt.Errorf("grok bot key is too long")
	}
	for _, r := range key {
		if r <= 32 || r >= 127 {
			return "", fmt.Errorf("grok bot key is invalid")
		}
	}
	return "Bearer " + key, nil
}

// RequireGrokAuth checks that headers carry a bearer token.
func RequireGrokAuth(headers map[string]string) error {
	norm, _, err := NormalizeHeaders(headers)
	if err != nil {
		return err
	}
	value := ""
	if norm != nil {
		value = norm["Authorization"]
	}
	if !strings.HasPrefix(value, "Bearer ") || strings.TrimSpace(strings.TrimPrefix(value, "Bearer ")) == "" {
		return fmt.Errorf("grok bot key is required")
	}
	return nil
}

// BindReceiver applies a form or tool choice. A Grok Bot key replaces headers
// with Authorization. An empty key on update keeps the saved bearer header.
func BindReceiver(delivery, grokKey string, headers map[string]string, setHeaders, creating bool, savedNames []string) (string, map[string]string, bool, error) {
	mode, err := NormalizeDelivery(delivery)
	if err != nil {
		return "", nil, false, err
	}
	if mode != DeliveryGrokBot {
		return DeliveryRewind, headers, setHeaders, nil
	}
	if strings.TrimSpace(grokKey) != "" {
		auth, err := GrokAuthorization(grokKey)
		if err != nil {
			return "", nil, false, err
		}
		return DeliveryGrokBot, map[string]string{"Authorization": auth}, true, nil
	}
	if creating || !headerNamed(savedNames, "Authorization") {
		return "", nil, false, fmt.Errorf("grok bot key is required")
	}
	return DeliveryGrokBot, headers, setHeaders, nil
}

func headerNamed(names []string, want string) bool {
	want = strings.ToLower(want)
	for _, name := range names {
		if strings.ToLower(strings.TrimSpace(name)) == want {
			return true
		}
	}
	return false
}

// EventBody is the POST JSON. A Grok Bot routine also gets context.
func EventBody(delivery, id, eventType string, created time.Time, data json.RawMessage) ([]byte, error) {
	if delivery == DeliveryGrokBot {
		return GrokEnvelope(id, eventType, created, data)
	}
	return Envelope(id, eventType, created, data)
}

// GrokEnvelope is the routine body. context is the text the bot reads with
// its instruction. The other fields are the Rewind event.
func GrokEnvelope(id, eventType string, created time.Time, data json.RawMessage) ([]byte, error) {
	if len(data) == 0 {
		data = []byte("{}")
	}
	when := created.UTC().Format(time.RFC3339Nano)
	return json.Marshal(struct {
		Context   string          `json:"context"`
		ID        string          `json:"id"`
		Type      string          `json:"type"`
		CreatedAt string          `json:"created_at"`
		Data      json.RawMessage `json:"data"`
	}{
		Context:   grokContext(eventType, id, when, data),
		ID:        id,
		Type:      eventType,
		CreatedAt: when,
		Data:      data,
	})
}

// grokContext is the text a Grok Bot routine reads with its instruction.
// A summary in the event data leads that text.
func grokContext(eventType, id, when string, data json.RawMessage) string {
	base := fmt.Sprintf("Rewind event %s (%s) at %s. Read id, type, created_at, and data in this JSON body.", eventType, id, when)
	var payload map[string]any
	if json.Unmarshal(data, &payload) != nil {
		return base
	}
	summary, _ := payload["summary"].(string)
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return base
	}
	return summary + "\n" + base
}

// GrokTerminal reports a response that will not start a run and should not be retried.
func GrokTerminal(code int) bool {
	switch code {
	case 400, 401, 403, 404, 409, 422, 429:
		return true
	default:
		return false
	}
}

func deliveryFailureMessage(delivery string, code int, postErr error) string {
	if postErr != nil {
		return clipError(postErr)
	}
	if delivery == DeliveryGrokBot && GrokTerminal(code) {
		return GrokTerminalMessage(code)
	}
	if code > 0 {
		return "non-2xx response"
	}
	return "delivery failed"
}

// GrokTerminalMessage is the delivery log line for a terminal Grok Bot response.
func GrokTerminalMessage(code int) string {
	switch code {
	case 401, 403:
		return "Grok Bot rejected the key. This delivery was not retried."
	case 429:
		return "Grok Bot hourly limit. This delivery was not retried."
	case 404:
		return "Grok Bot webhook URL was not found. This delivery was not retried."
	default:
		return "Grok Bot did not start a run. This delivery was not retried."
	}
}
