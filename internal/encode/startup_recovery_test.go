package encode

import (
	"context"
	"errors"
	"testing"
)

type recordingStartupRecovery struct {
	clip, stitch int
	clipErr      error
}

func (q *recordingStartupRecovery) ResetStuckExports(context.Context) error {
	q.clip++
	return q.clipErr
}
func (q *recordingStartupRecovery) ResetStuckStitchJobs(context.Context) error {
	q.stitch++
	return nil
}

func TestStartupRecovery(t *testing.T) {
	for _, tc := range []struct {
		name  string
		skip  bool
		err   error
		calls int
	}{
		{name: "default", calls: 1},
		{name: "auxiliary", skip: true, calls: 0},
		{name: "clip failure still recovers stitch", err: errors.New("clip failure"), calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &recordingStartupRecovery{clipErr: tc.err}
			recoverStartupExports(context.Background(), q, tc.skip)
			if q.clip != tc.calls || q.stitch != tc.calls {
				t.Fatalf("recovery calls clip=%d stitch=%d, want %d", q.clip, q.stitch, tc.calls)
			}
		})
	}
}
