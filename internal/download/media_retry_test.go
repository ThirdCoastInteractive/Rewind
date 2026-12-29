package download

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"thirdcoast.systems/rewind/pkg/ytdlp"
)

func TestDownloadWithRecovery(t *testing.T) {
	drop := &ytdlp.ExecError{Stderr: "ERROR: HLS segment capture interrupted; verified cache retained: Failed to perform, curl: (35) BoringSSL SSL_connect: Connection closed abruptly"}
	gap := &ytdlp.ExecError{Stderr: "ERROR: HLS playlist ended with an unresolved segment gap; cache retained"}
	subs := &ytdlp.ExecError{Stderr: "WARNING: unavailable formats\nERROR: Unable to download video subtitles for 'en': HTTP Error 429: Too Many Requests"}
	page := &ytdlp.ExecError{Stderr: "ERROR: [fourthwall] show: Unable to download webpage: Failed to perform, curl: (28) Connection timed out after 20000 milliseconds"}
	media := &ytdlp.ExecError{Stderr: "ERROR: unable to download video data: HTTP Error 429: Too Many Requests"}
	auth := &ytdlp.ExecError{Stderr: "WARNING: Connection timed out\nERROR: [fourthwall] Members only"}
	for _, tc := range []struct {
		name    string
		results []error
		extra   []string
		stop    bool
	}{
		{"normal", []error{nil}, nil, false},
		{"resume checkpoint", []error{drop, nil}, nil, false},
		{"bounded reconnect", []error{drop, drop, drop, drop, drop}, nil, false},
		{"stop during outage", []error{drop}, nil, true},
		{"unresolved gap", []error{gap}, nil, false},
		{"captions", []error{subs, nil}, []string{"--no-write-subs", "--no-write-auto-subs"}, false},
		{"caption limit", []error{subs, subs}, []string{"--no-write-subs", "--no-write-auto-subs"}, false},
		{"webpage limit", []error{page, page}, []string{"--socket-timeout", "45"}, false},
		{"both", []error{page, subs, nil}, []string{"--socket-timeout", "45", "--no-write-subs", "--no-write-auto-subs"}, false},
		{"media failure after captions", []error{subs, media}, []string{"--no-write-subs", "--no-write-auto-subs"}, false},
		{"media rate limit", []error{media}, nil, false},
		{"access required", []error{auth}, nil, false},
		{"stop and keep", []error{subs}, nil, true},
		{"process still active", []error{errors.Join(page, ytdlp.ErrProcessTreeStillRunning)}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls, notices int
				var last []string
				args := []string{"--no-playlist", "--format", "best"}
				err := downloadWithRecovery(t.Context(), args, func(a []string) error {
					if calls >= len(tc.results) {
						t.Fatal("unexpected retry")
					}
					last = slices.Clone(a)
					calls++
					return tc.results[calls-1]
				}, func() bool { return tc.stop }, func(string, string) { notices++ })
				if calls != len(tc.results) || err != tc.results[len(tc.results)-1] || notices != calls-1 || !slices.Equal(last, append(args, tc.extra...)) {
					t.Fatalf("calls=%d notices=%d last=%v err=%v", calls, notices, last, err)
				}
			})
		})
	}
}

func TestDownloadCancelDuringPageRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	err := downloadWithRecovery(ctx, nil, func([]string) error {
		calls++
		return &ytdlp.ExecError{Stderr: "ERROR: Unable to download webpage: Connection timed out"}
	}, func() bool { return false }, func(string, string) { cancel() })
	if calls != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
