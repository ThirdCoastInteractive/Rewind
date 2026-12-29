package video_api

import "testing"

func TestVoiceRequestMatchesExactCurrentVersion(t *testing.T) {
	const fingerprint = "sha256:current"
	const turnHash = "turns:current"
	cases := []struct {
		name, fingerprint, turnHash string
		want                        bool
	}{
		{name: "current source and turns", fingerprint: fingerprint, turnHash: turnHash, want: true},
		{name: "stale source", fingerprint: "sha256:old", turnHash: turnHash},
		{name: "stale diarization", fingerprint: fingerprint, turnHash: "turns:old"},
		{name: "missing source", turnHash: turnHash},
		{name: "missing turn hash", fingerprint: fingerprint},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := voiceRequestMatchesVersion(tc.fingerprint, tc.turnHash, fingerprint, turnHash); got != tc.want {
				t.Fatalf("version match = %t, want %t", got, tc.want)
			}
		})
	}
}
