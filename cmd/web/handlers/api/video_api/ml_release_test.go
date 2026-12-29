package video_api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseMLReleaseKind(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		signals bool
		want    string
		wantErr bool
	}{
		{name: "selected kind", body: `{"mlKind":"audio_events"}`, signals: true, want: "audio_events"},
		{name: "all kinds", body: `{"mlKind":"all"}`, signals: true, want: ""},
		{name: "json kind", body: `{"kind":"transcribe"}`, want: "transcribe"},
		{name: "missing", body: `{}`, signals: true, wantErr: true},
		{name: "bad token", body: `{"kind":"transcribe;drop"}`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/ml/jobs/release", strings.NewReader(tc.body))
			got, err := parseMLReleaseKind(req, tc.signals)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error=%v, wantErr=%t", err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Fatalf("kind=%q, want %q", got, tc.want)
			}
		})
	}
}
