package thumbs

import (
	"context"
	"testing"
)

func TestSubjectMaskDoesNotCallASegmenter(t *testing.T) {
	_, err := (authorizedFrames{}).SubjectMask(context.Background(), "video", 1)
	if err == nil || err.Error() != "no stored subject mask" {
		t.Fatalf("got %v", err)
	}
}
