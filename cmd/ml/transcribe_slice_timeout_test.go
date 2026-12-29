package main

import (
	"testing"
	"time"
)

func TestSliceWhisperTimeout(t *testing.T) {
	cases := []struct {
		name       string
		slice      float64
		configured time.Duration
		want       time.Duration
	}{
		{name: "five minute slice unset", slice: 300, configured: 0, want: 15 * time.Minute},
		{name: "configured shorter", slice: 300, configured: time.Minute, want: time.Minute},
		{name: "short slice floor", slice: 10, configured: 0, want: 60 * time.Second},
		{name: "zero slice floor", slice: 0, configured: 0, want: 60 * time.Second},
		{name: "negative slice floor", slice: -5, configured: 0, want: 60 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sliceWhisperTimeout(tc.slice, tc.configured); got != tc.want {
				t.Fatalf("sliceWhisperTimeout(%v, %v) = %v, want %v", tc.slice, tc.configured, got, tc.want)
			}
		})
	}
}
