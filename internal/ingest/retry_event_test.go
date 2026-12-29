package ingest

import "testing"

func TestExhaustedIngestIsDownloadFailure(t *testing.T) {
	blank := "  "
	assets := "all"
	if !exhaustedIngestIsDownloadFailure(nil, "video") || !exhaustedIngestIsDownloadFailure(&blank, "") {
		t.Fatal("video ingest should emit video.download_failed")
	}
	for _, kind := range []string{"metadata", "playlist", "metadata-catalog"} {
		if exhaustedIngestIsDownloadFailure(nil, kind) {
			t.Fatalf("%s is not a video download failure", kind)
		}
	}
	if exhaustedIngestIsDownloadFailure(&assets, "video") {
		t.Fatal("asset regeneration is not a download failure")
	}
}
