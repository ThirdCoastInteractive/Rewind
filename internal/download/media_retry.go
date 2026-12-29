package download

import (
	"context"
	"errors"
	"strings"
	"time"

	"thirdcoast.systems/rewind/pkg/ytdlp"
)

// Retry pre-transfer failures and explicitly checkpointed HLS transport
// interruptions. Keep the job, format, spool and disk budget intact.
func downloadWithRecovery(ctx context.Context, args []string, download func([]string) error, stopping func() bool, logLine func(string, string)) error {
	var skippedSubs, retriedPage bool
	var reconnects int
	for {
		started := time.Now()
		err := download(args)
		var failure *ytdlp.ExecError
		if err == nil || ctx.Err() != nil || errors.Is(err, ytdlp.ErrProcessTreeStillRunning) || !errors.As(err, &failure) {
			return err
		}
		// Inspect the actual error, never a warning or the URL in the command.
		_, message, ok := strings.Cut(failure.Stderr, "ERROR:")
		if !ok || strings.Contains(message, "ERROR:") || stopping() {
			return err
		}
		message = strings.ToLower(strings.TrimSpace(message))
		switch {
		case strings.HasPrefix(message, "hls segment capture interrupted; verified cache retained:") &&
			(strings.Contains(message, "connection closed abruptly") || strings.Contains(message, "connection reset") ||
				strings.Contains(message, "timed out") || strings.Contains(message, "remote end closed connection")):
			// A long broadcast can see multiple unrelated outages. Bound a
			// single outage, resetting the budget after a sustained run.
			if time.Since(started) >= 10*time.Minute {
				reconnects = 0
			}
			if reconnects >= 4 {
				return err
			}
			logLine("stderr", "[rewind] HLS transport interrupted. Reconnecting from saved fragments.")
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second << reconnects):
			}
			if stopping() {
				return err
			}
			reconnects++
		case !skippedSubs && strings.HasPrefix(message, "unable to download video subtitles for ") &&
			(strings.Contains(message, "http error ") || strings.Contains(message, "timed out")):
			// Missing tracks stay eligible for the normal subtitle backfill.
			skippedSubs = true
			logLine("stderr", "[rewind] Subtitle request failed. Retrying the video without requesting subtitles.")
			args = append(args, "--no-write-subs", "--no-write-auto-subs")
		case !retriedPage && strings.Contains(message, "unable to download webpage") && strings.Contains(message, "timed out"):
			retriedPage = true
			logLine("stderr", "[rewind] Page request timed out. Retrying once with a longer timeout.")
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
			if stopping() {
				return err
			}
			args = append(args, "--socket-timeout", "45")
		default:
			return err
		}
	}
}
