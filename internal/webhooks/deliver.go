package webhooks

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// Target is one signed POST.
type Target struct {
	URL        string
	Secret     string
	EventType  string
	DeliveryID string
	Headers    map[string]string
}

// NewSecret returns a 32-byte hex signing secret.
func NewSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// Post sends one signed event. The caller owns the timeout on client.
func Post(ctx context.Context, client *http.Client, target Target, body []byte, now time.Time) (int, time.Duration, error) {
	if client == nil {
		return 0, 0, fmt.Errorf("http client is required")
	}
	ts := now.Unix()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	for name, value := range target.Headers {
		canonical, err := canonicalHeader(name)
		if err != nil {
			continue
		}
		req.Header.Set(canonical, value)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Rewind-Event", target.EventType)
	req.Header.Set("X-Rewind-Delivery", target.DeliveryID)
	req.Header.Set("X-Rewind-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("X-Rewind-Signature", Sign(target.Secret, ts, body))
	start := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(start)
	if err != nil {
		return 0, latency, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, latency, nil
}

func uuidText(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return id.String()
}

func clipError(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if len(text) > 500 {
		return text[:500]
	}
	return text
}
