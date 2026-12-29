package download

import "testing"

func TestVideoDownloadKind(t *testing.T) {
	for _, kind := range []string{"", "video", " video "} {
		if !videoDownloadKind(kind) {
			t.Fatalf("%q should emit video.download_failed", kind)
		}
	}
	for _, kind := range []string{"playlist", "metadata", "metadata-catalog"} {
		if videoDownloadKind(kind) {
			t.Fatalf("%q is not a video download", kind)
		}
	}
}
