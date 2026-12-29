package download

import "testing"

func TestIsStreamURL(t *testing.T) {
	if !isStreamURL("https://www.youtube.com/live/abc123") {
		t.Fatal("expected /live/ URL to be a stream")
	}
	if !isStreamURL("https://www.youtube.com/@channel/streams") {
		t.Fatal("expected /streams URL to be a stream")
	}
	if isStreamURL("https://www.youtube.com/watch?v=abc123") {
		t.Fatal("expected /watch?v= URL not to be a stream")
	}
}

func TestShouldEnqueueMedia(t *testing.T) {
	if shouldEnqueueMedia("catalog") {
		t.Fatal("catalog capture must not enqueue media")
	}
	for _, capture := range []string{"", "media", "other"} {
		if !shouldEnqueueMedia(capture) {
			t.Fatalf("capture %q must enqueue media", capture)
		}
	}
}
