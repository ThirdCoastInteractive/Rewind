package thumbs

import (
	"context"
	"encoding/json"
	"image"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

type installErrFrames struct{}

func (installErrFrames) Grab(context.Context, string, float64, int) (image.Image, error) {
	return image.NewRGBA(image.Rect(0, 0, 32, 18)), nil
}

func (installErrFrames) SubjectMask(context.Context, string, float64) (image.Image, error) {
	return nil, errSubjectInstall
}

type grabOnlyFrames struct{}

func (grabOnlyFrames) Grab(context.Context, string, float64, int) (image.Image, error) {
	return image.NewRGBA(image.Rect(0, 0, 32, 18)), nil
}

var errSubjectInstall = errString("subject segmenter not installed: python3 models.py mediapipe_selfie_segmentation --accept-subject-license")

type errString string

func (e errString) Error() string { return string(e) }

type renderOnly struct{}

func TestRuntimeWiresSubjectCapture(t *testing.T) {
	// Both the web editor and MCP build their service through NewRuntime.
	service := NewRuntime(nil, t.TempDir()).Service
	if service.capturer == nil || service.library == nil {
		t.Fatal("the thumbnail editor cannot capture and store a person matte")
	}
}

func (renderOnly) Render(context.Context, pgtype.UUID, json.RawMessage, bool) (RenderArtifact, error) {
	return RenderArtifact{}, errString("render should not run")
}

func TestCutBackgroundRefusesSubjectCutoutBeforeDraft(t *testing.T) {
	s := &Service{renderer: renderOnly{}}
	_, err := s.CutBackground(context.Background(), Actor{}, pgtype.UUID{}, nil, 0, "subject")
	if err == nil || !strings.Contains(err.Error(), "no stored subject mask") || !strings.Contains(err.Error(), "draft was not changed") {
		t.Fatalf("subject cutout = %v", err)
	}
	_, err = (PosterRenderer{Frames: authorizedFrames{}}).SubjectMask(context.Background(), "video", 1)
	if err == nil || err.Error() != "no stored subject mask" {
		t.Fatalf("stored mask = %v", err)
	}
	_, err = (PosterRenderer{Frames: grabOnlyFrames{}}).SubjectMask(context.Background(), "video", 1)
	if err == nil || !strings.Contains(err.Error(), "subject mask unavailable") {
		t.Fatalf("missing provider = %v", err)
	}
}

func TestRenderSubjectMaskReadsStoredPNGOnly(t *testing.T) {
	raw := []byte(`{"size":[1280,720],"layers":[{"type":"frame","video":"v","box":[0,0,1280,720],"mask":"subject"}]}`)
	_, err := (PosterRenderer{Frames: installErrFrames{}}).Render(context.Background(), pgtype.UUID{}, raw, false)
	if err == nil || !strings.Contains(err.Error(), "stored subject mask is unavailable") {
		t.Fatalf("render called the segmenter: %v", err)
	}
	if strings.Contains(err.Error(), "mediapipe_selfie_segmentation") {
		t.Fatalf("render surfaced a live segmenter error: %v", err)
	}
}
