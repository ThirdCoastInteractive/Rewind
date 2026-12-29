package uploadretention

import (
	"testing"
	"thirdcoast.systems/rewind/internal/youtube"
)

func publicUpload() youtube.UploadState {
	var s youtube.UploadState
	s.ID = "a1234567890"
	s.Snippet.ChannelID = "owner"
	s.Status.UploadStatus = "processed"
	s.Status.PrivacyStatus = "public"
	s.ProcessingDetails.ProcessingStatus = "succeeded"
	s.FileDetails.FileSize = "4"
	return s
}

func TestRequiresVerifiedPublicFile(t *testing.T) {
	r := &candidate{YoutubeVideoID: "a1234567890", Bytes: 4}
	if !confirmed(r, publicUpload()) {
		t.Fatal("rejected verified upload")
	}
	for name, mutate := range map[string]func(*youtube.UploadState){
		"different upload": func(s *youtube.UploadState) { s.ID = "b1234567890" },
		"unowned":          func(s *youtube.UploadState) { s.Snippet.ChannelID = "" },
		"private":          func(s *youtube.UploadState) { s.Status.PrivacyStatus = "private" },
		"unlisted":         func(s *youtube.UploadState) { s.Status.PrivacyStatus = "unlisted" },
		"scheduled":        func(s *youtube.UploadState) { s.Status.PublishAt = "later" },
		"processing":       func(s *youtube.UploadState) { s.Status.UploadStatus = "uploaded" },
		"failed":           func(s *youtube.UploadState) { s.ProcessingDetails.ProcessingStatus = "failed" },
		"wrong size":       func(s *youtube.UploadState) { s.FileDetails.FileSize = "5" },
	} {
		s := publicUpload()
		mutate(&s)
		if confirmed(r, s) {
			t.Error(name)
		}
	}
}
