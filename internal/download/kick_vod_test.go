package download

import (
	"encoding/json"
	"testing"
)

const (
	kickCaptureID = "01a156b5-d6c0-780a-a3c9-5b76b6b4a6f1"
	kickChannelID = "3150403"
)

func TestKickVODCandidateUsesSavedBroadcastAndChannel(t *testing.T) {
	saved := []byte(`{"webpage_url":"https://kick.com/kinocasinogaming","channel_id":3150403,"rewind_capture_id":"` + kickCaptureID + `"}`)
	got, id, channel, ok := kickVODCandidate("https://kick.com/livestreams/legacy-slug", saved)
	if !ok || got != "https://kick.com/kinocasinogaming/videos/"+kickCaptureID || id != kickCaptureID || channel != kickChannelID {
		t.Fatalf("candidate = (%q, %q, %q, %v)", got, id, channel, ok)
	}
}

func TestKickVODCandidateRejectsUnverifiedSources(t *testing.T) {
	saved := []byte(`{"webpage_url":"https://kick.com/kinocasinogaming","channel_id":3150403,"rewind_capture_id":"` + kickCaptureID + `"}`)
	for _, src := range []string{
		"https://kick.com/kinocasinogaming",
		"https://kick.com/video/" + kickCaptureID,
		"https://kick.com/livestreams/slug?x=1",
		"https://evil.example/livestreams/slug",
	} {
		if candidate, _, _, ok := kickVODCandidate(src, saved); ok {
			t.Errorf("candidate for %q = %q; want no candidate", src, candidate)
		}
	}
	for _, raw := range [][]byte{
		[]byte(`{}`),
		[]byte(`{"webpage_url":"https://kick.com/kinocasinogaming","channel_id":3150403,"rewind_capture_id":"not-a-uuid"}`),
		[]byte(`{"webpage_url":"https://kick.com/kinocasinogaming/videos","channel_id":3150403,"rewind_capture_id":"` + kickCaptureID + `"}`),
	} {
		if candidate, _, _, ok := kickVODCandidate("https://kick.com/livestreams/slug", raw); ok {
			t.Errorf("candidate for saved info %s = %q; want none", raw, candidate)
		}
	}
}

func TestKickVODMatchesOnlyCompletedExactBroadcastAndChannel(t *testing.T) {
	valid := []byte(`{"id":"` + kickCaptureID + `","channel":{"id":3150403},"is_live":false}`)
	if !kickVODMatchesCapture(valid, kickCaptureID, kickChannelID) {
		t.Fatal("exact completed VOD did not match saved capture")
	}
	wasLive := []byte(`{"id":"` + kickCaptureID + `","channel_id":"3150403","live_status":"was_live"}`)
	if !kickVODMatchesCapture(wasLive, kickCaptureID, kickChannelID) {
		t.Fatal("explicit was_live VOD without is_live did not match")
	}
	for name, raw := range map[string][]byte{
		"different broadcast": []byte(`{"id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","channel":{"id":3150403},"is_live":false}`),
		"different channel":   []byte(`{"id":"` + kickCaptureID + `","channel":{"id":21769644},"is_live":false}`),
		"still live":          []byte(`{"id":"` + kickCaptureID + `","channel":{"id":3150403},"is_live":true,"live_status":"is_live"}`),
		"missing completion":  []byte(`{"id":"` + kickCaptureID + `","channel":{"id":3150403}}`),
	} {
		t.Run(name, func(t *testing.T) {
			if kickVODMatchesCapture(raw, kickCaptureID, kickChannelID) {
				t.Fatal("unverified or live response matched the saved capture")
			}
		})
	}
}

func TestPreserveKickCaptureIdentity(t *testing.T) {
	got := preserveKickCaptureIdentity([]byte(`{"id":"`+kickCaptureID+`"}`), kickCaptureID)
	var info map[string]any
	if err := json.Unmarshal(got, &info); err != nil {
		t.Fatal(err)
	}
	if info["rewind_capture_id"] != kickCaptureID {
		t.Fatalf("rewind_capture_id = %#v", info["rewind_capture_id"])
	}
}
