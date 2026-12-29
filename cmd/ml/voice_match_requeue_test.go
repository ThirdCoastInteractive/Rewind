package main

import (
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/voicematch"
)

func TestVoiceMatchSucceededSkipsSameKey(t *testing.T) {
	key := "source:turns"
	job := &db.MlJob{Kind: "voice_match", InputHash: key, ModelDigest: voicematch.Model, PromptVersion: voicematch.PromptVersion, Status: "succeeded"}
	if !voiceMatchSucceeded([]*db.MlJob{job}, "voice_match", "", voicematch.Model, voicematch.PromptVersion, key) {
		t.Fatal("succeeded voice match should stay")
	}
	job.Status = "failed"
	if voiceMatchSucceeded([]*db.MlJob{job}, "voice_match", "", voicematch.Model, voicematch.PromptVersion, key) {
		t.Fatal("failed voice match should be requeued")
	}
	job.Status = "succeeded"
	job.InputHash = "other"
	if voiceMatchSucceeded([]*db.MlJob{job}, "voice_match", "", voicematch.Model, voicematch.PromptVersion, key) {
		t.Fatal("a different turn hash should be requeued")
	}
}
