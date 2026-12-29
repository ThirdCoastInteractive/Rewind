package video_api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseMLPauseInput(t *testing.T) {
	cases := []struct {
		name            string
		body            string
		datastarSignals bool
		want            bool
		wantErr         bool
	}{
		{name: "DataStar signal", body: `{"mlPaused":true}`, datastarSignals: true, want: true},
		{name: "JSON value on rendered endpoint", body: `{"paused":true}`, datastarSignals: true, want: true},
		{name: "JSON false value", body: `{"paused":false}`, want: false},
		{name: "missing DataStar value", body: `{}`, datastarSignals: true, wantErr: true},
		{name: "missing JSON value", body: `{}`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/ml/jobs/pause", strings.NewReader(tc.body))
			got, err := parseMLPauseInput(req, tc.datastarSignals)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error=%v, wantErr=%t", err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Fatalf("paused=%t, want %t", got, tc.want)
			}
		})
	}
}
