package admin

import "testing"

func TestYouTubeNotifySubscribersFormValueDefaultsOff(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{{value: "", want: false}, {value: "false", want: false}, {value: "true", want: true}} {
		if got := youtubeNotifySubscribersFormValue(tc.value); got != tc.want {
			t.Errorf("value %q = %v, want %v", tc.value, got, tc.want)
		}
	}
}

func TestYouTubeStudioEditURLValidatesVideoID(t *testing.T) {
	if got := youtubeStudioEditURL("video_12345"); got != "https://studio.youtube.com/video/video_12345/edit" {
		t.Fatalf("valid video edit url = %q", got)
	}
	for _, id := range []string{"short", "video_12345/evil", "video_1234!"} {
		if got := youtubeStudioEditURL(id); got != "" {
			t.Errorf("invalid id %q produced %q", id, got)
		}
	}
}
