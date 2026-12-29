package content

import "testing"

func TestYouTubeAttemptMessageDoesNotHideBlockedResult(t *testing.T) {
	for _, tc := range []struct {
		result map[string]any
		want   string
	}{
		{map[string]any{"state": "already_in_progress", "message": "Upload is already in progress. Wait."}, "Upload is already in progress. Wait."},
		{map[string]any{"published": true}, "YouTube accepted the upload."},
		{nil, "The upload did not start. Check the upload status and recovery options."},
	} {
		if got := youtubeAttemptMessage(tc.result); got != tc.want {
			t.Fatalf("message=%q want=%q", got, tc.want)
		}
	}
}
