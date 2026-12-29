package main

import "testing"

func TestContextPrerequisiteAction(t *testing.T) {
	cases := []struct {
		name string
		hold contextHoldView
		want string
	}{
		{name: "cancelled speakers", hold: contextHoldView{Reason: "cancelled:diarize"}, want: contextActionExplain},
		{name: "missing file", hold: contextHoldView{Reason: "missing_file:transcribe"}, want: contextActionExplain},
		{name: "coverage low token", hold: contextHoldView{Reason: "coverage_low:transcribe"}, want: contextActionExplain},
		{name: "bad cue", hold: contextHoldView{Reason: "dependency:audio_events", FailedCue: true, AttemptCap: 4}, want: contextActionRequeueCue},
		{name: "missing sound prerequisite enqueues", hold: contextHoldView{Reason: "dependency:audio_events", VideoPath: "/downloads/v/v.mp4"}, want: contextActionEnqueuePrereq},
		{name: "missing speaker prerequisite enqueues", hold: contextHoldView{Reason: "dependency:diarize", VideoPath: "/downloads/v/v.mp4"}, want: contextActionEnqueuePrereq},
		{name: "bad cue at cap", hold: contextHoldView{Reason: "dependency:diarize", FailedCue: true, AttemptCap: 6}, want: contextActionWait},
		{name: "active sound job", hold: contextHoldView{Reason: "dependency:audio_events", Active: true, FailedCue: true, AttemptCap: 1}, want: contextActionWait},
		{name: "partial transcript", hold: contextHoldView{Reason: "dependency:transcribe", LatestStatus: "succeeded", VideoPath: "/downloads/v/v.mp4"}, want: contextActionGapFill},
		{name: "cues already span the file", hold: contextHoldView{Reason: "dependency:transcribe", LatestStatus: "succeeded", VideoPath: "/downloads/v/v.mp4", TranscriptReady: true}, want: contextActionWait},
		{name: "captions already queued", hold: contextHoldView{Reason: "dependency:transcribe", LatestStatus: "queued", VideoPath: "/downloads/v/v.mp4"}, want: contextActionWait},
		{name: "captions lost the file", hold: contextHoldView{Reason: "dependency:transcribe", LatestStatus: "failed", LatestError: "waiting_assets: video not found", VideoPath: "/downloads/v/v.mp4"}, want: contextActionExplain},
		{name: "no video path", hold: contextHoldView{Reason: "dependency:transcribe", LatestStatus: "failed", LatestError: "coverage_low"}, want: contextActionExplain},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := contextPrerequisiteAction(tc.hold); got != tc.want {
				t.Fatalf("action = %s, want %s", got, tc.want)
			}
		})
	}
}
