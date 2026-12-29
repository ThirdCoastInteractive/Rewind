package main

import "testing"

func TestShouldPromoteFollowOn(t *testing.T) {
	if !shouldPromoteFollowOn(40, false) {
		t.Fatal("fresh claim should promote follow-on jobs")
	}
	if !shouldPromoteFollowOn(160, true) {
		t.Fatal("a newly archived file should promote even when the claim started in the sweep")
	}
	if shouldPromoteFollowOn(10, false) {
		t.Fatal("an operator caption request should not drag sweep jobs ahead of a new file")
	}
	if shouldPromoteFollowOn(160, false) {
		t.Fatal("catchup transcription should leave follow-on jobs in the sweep")
	}
	if shouldPromoteFollowOn(450, false) {
		t.Fatal("comment tone priority is sweep work")
	}
}
