package webhooks

import "time"

// deliveryWindow is how long a delivery keeps retrying.
const deliveryWindow = 24 * time.Hour

// failureDisableStreak turns a webhook off after this many exhausted deliveries.
const failureDisableStreak = 5

// backoff is the wait after each failed attempt. Index 0 is unused.
// Attempt 1 just failed, so the next wait is backoff[1].
var backoff = []time.Duration{
	0,
	30 * time.Second,
	2 * time.Minute,
	8 * time.Minute,
	30 * time.Minute,
	2 * time.Hour,
	6 * time.Hour,
	12 * time.Hour,
}

// Schedule returns the next try. dead means the 24h window is over.
func Schedule(created time.Time, attempt int, now time.Time) (time.Time, bool) {
	if attempt < 1 {
		attempt = 1
	}
	if attempt >= len(backoff) {
		return now, true
	}
	next := now.Add(backoff[attempt])
	if !created.IsZero() && next.Sub(created) > deliveryWindow {
		return next, true
	}
	return next, false
}
