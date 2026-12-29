package job_api

import (
	"math"
	"net/http/httptest"
	"testing"
)

func TestLogPage(t *testing.T) {
	for _, tc := range []struct {
		query         string
		limit, offset int
		before        int64
	}{
		{"", 50, 0, math.MaxInt64},
		{"limit=-1&offset=-2&before=-3", 50, 0, math.MaxInt64},
		{"limit=50000&offset=120", 1000, 120, math.MaxInt64},
		{"limit=20&offset=120&before=42", 20, 0, 42},
		{"limit=0&offset=2147483648", 50, 0, math.MaxInt64},
	} {
		r := httptest.NewRequest("GET", "/logs?"+tc.query, nil)
		if l, o, b := logPage(r); l != tc.limit || o != tc.offset || b != tc.before {
			t.Errorf("%q: got %d %d %d", tc.query, l, o, b)
		}
	}
}

func TestLogStreamReconnectCursor(t *testing.T) {
	for _, tc := range []struct {
		after, last string
		want        int64
	}{
		{"12", "25", 25}, {"12", "8", 12}, {"-1", "invalid", 0}, {"0", "9223372036854775808", 0},
	} {
		r := httptest.NewRequest("GET", "/stream?after="+tc.after, nil)
		r.Header.Set("Last-Event-ID", tc.last)
		if got := logStreamCursor(r); got != tc.want {
			t.Errorf("%+v got %d", tc, got)
		}
	}
}
