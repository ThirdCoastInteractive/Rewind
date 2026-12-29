package analyzer

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestClassifyAvailability(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		err     error
		raw     string
		state   string
		reached bool
	}{
		{name: "public", raw: "public", state: "public", reached: true},
		{name: "public spaced", raw: " Public ", state: "public", reached: true},
		{name: "unlisted", raw: "unlisted", state: "unlisted", reached: true},
		{name: "subscriber_only", raw: "subscriber_only", state: "members_only", reached: true},
		{name: "members_only", raw: "members_only", state: "members_only", reached: true},
		{name: "members hyphen", raw: "members-only", state: "members_only", reached: true},
		{name: "private raw", raw: "private", state: "private", reached: true},
		{name: "premium_only", raw: "premium_only", state: "members_only", reached: true},
		{name: "needs_auth", raw: "needs_auth", state: "unknown", reached: true},
		{name: "deleted raw", raw: "deleted", state: "deleted", reached: true},
		{name: "missing raw", raw: "missing", state: "missing", reached: true},
		{name: "unknown raw", raw: "unknown", state: "unknown", reached: true},
		{name: "unrecognized raw", raw: "paid_event", state: "unknown", reached: true},
		{name: "blank raw", raw: "  ", state: "", reached: false},
		{name: "empty success", raw: "", state: "", reached: false},
		{name: "empty error", err: errors.New(""), state: "", reached: false},
		{name: "nil error empty raw", err: nil, state: "", reached: false},
		{name: "deadline", err: context.DeadlineExceeded, state: "", reached: false},
		{name: "canceled", err: context.Canceled, state: "", reached: false},
		{name: "timeout text", err: errors.New(`Get "https://example.test": i/o timeout`), state: "", reached: false},
		{name: "connection reset", err: errors.New("read tcp 10.0.0.1:443: connection reset by peer"), state: "", reached: false},
		{name: "connection refused", err: errors.New("dial tcp: connection refused"), state: "", reached: false},
		{name: "forcibly closed", err: errors.New("wsasend: An existing connection was forcibly closed by the remote host"), state: "", reached: false},
		{name: "timeout wins over unavailable text", err: fmt.Errorf("Video unavailable: %w", context.DeadlineExceeded), state: "", reached: false},
		{name: "private video", err: errors.New("ERROR: Private video. Sign in if you've been granted access to this video"), state: "private", reached: true},
		{name: "video is private", err: errors.New("ERROR: This video is private"), state: "private", reached: true},
		{name: "video unavailable", err: errors.New("ERROR: Video unavailable"), state: "missing", reached: true},
		{name: "unavailable", err: errors.New("this video is unavailable"), state: "missing", reached: true},
		{name: "removed", err: errors.New("This video has been removed by the uploader"), state: "deleted", reached: true},
		{name: "deleted text", err: errors.New("video was deleted"), state: "deleted", reached: true},
		{name: "removed beats unavailable", err: errors.New("Video unavailable. This video has been removed"), state: "deleted", reached: true},
		{name: "members-only error", err: errors.New("Join this channel to get access to members-only content like this video"), state: "members_only", reached: true},
		{name: "raw wins over private error", err: errors.New("Private video"), raw: "public", state: "public", reached: true},
		{name: "unrecognized raw falls through to error", err: errors.New("Private video"), raw: "not-a-state", state: "private", reached: true},
		{name: "generic exit", err: errors.New("ytdlp: command failed (exit 1): yt-dlp --dump-single-json"), state: "", reached: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state, reached := ClassifyAvailability(tc.err, tc.raw)
			if state != tc.state || reached != tc.reached {
				t.Fatalf("ClassifyAvailability(%v, %q) = (%q, %v), want (%q, %v)", tc.err, tc.raw, state, reached, tc.state, tc.reached)
			}
		})
	}
}
