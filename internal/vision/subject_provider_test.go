package vision

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type stubSubjectFrame struct {
	jpeg []byte
	err  error
}

func TestSubjectCropIsSegmentedAndMappedBackToSource(t *testing.T) {
	const id = "video-1"
	var frame bytes.Buffer
	if err := jpeg.Encode(&frame, image.NewGray(image.Rect(0, 0, 192, 108)), nil); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file, _, err := r.FormFile("image")
		if err != nil {
			t.Error(err)
			return
		}
		defer file.Close()
		cfg, err := jpeg.DecodeConfig(file)
		if err != nil || cfg.Width != 80 || cfg.Height != 40 {
			t.Errorf("sent crop %dx%d: %v", cfg.Width, cfg.Height, err)
			return
		}
		matte := image.NewGray(image.Rect(0, 0, 80, 40))
		for i := range matte.Pix {
			matte.Pix[i] = 255
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("X-Vision-Model", SubjectModel)
		w.Header().Set("X-Vision-Video-Id", id)
		w.Header().Set("X-Vision-Timestamp", "3")
		w.Header().Set("X-Vision-Mask-Encoding", "grayscale-png")
		if err := png.Encode(w, matte); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	p := SubjectMaskProvider{Client: &Client{URL: server.URL, HTTP: server.Client()}, Source: stubSubjectFrame{jpeg: frame.Bytes()}}
	got, err := p.SubjectMaskForCrop(context.Background(), id, 3, []float64{600, 200, 1400, 600})
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds() != image.Rect(0, 0, 192, 108) {
		t.Fatalf("stored bounds %v", got.Bounds())
	}
	for x := 0; x < 192; x++ {
		for y := 0; y < 108; y++ {
			_, _, _, alpha := got.At(x, y).RGBA()
			if (alpha == 0xffff) != image.Pt(x, y).In(image.Rect(60, 20, 140, 60)) {
				t.Fatalf("incorrect matte at %d,%d", x, y)
			}
		}
	}
}

func (s stubSubjectFrame) SubjectFrame(context.Context, string, float64) ([]byte, error) {
	return s.jpeg, s.err
}

func TestSubjectMaskProviderKeepsInstallError(t *testing.T) {
	t.Parallel()
	const body = `{"detail":{"message":"subject segmenter not installed: model=mediapipe_selfie_segmentation action=python3 models.py mediapipe_selfie_segmentation --accept-subject-license"}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	_, err := (SubjectMaskProvider{
		Client: &Client{URL: server.URL, HTTP: server.Client()},
		Source: stubSubjectFrame{jpeg: []byte("frame")},
	}).SubjectMask(context.Background(), "video-1", 1)
	if err == nil || !strings.Contains(err.Error(), "python3 models.py mediapipe_selfie_segmentation --accept-subject-license") {
		t.Fatalf("install error = %v", err)
	}
	if strings.Contains(strings.ToLower(err.Error()), "ellipse") || strings.Contains(err.Error(), "decode subject mask") {
		t.Fatalf("install error was replaced: %v", err)
	}
}

func TestSubjectMaskProviderCopiesGrayIntoAlpha(t *testing.T) {
	t.Parallel()
	const videoID = "video-1"
	const frame = "exact-jpeg"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			t.Error(err)
			return
		}
		uploaded, _, err := r.FormFile("image")
		if err != nil {
			t.Error(err)
			return
		}
		defer uploaded.Close()
		got := new(bytes.Buffer)
		if _, err = got.ReadFrom(uploaded); err != nil || got.String() != frame {
			t.Errorf("uploaded frame %q err %v", got.String(), err)
		}
		img := image.NewGray(image.Rect(0, 0, 2, 1))
		img.SetGray(0, 0, color.Gray{Y: 0})
		img.SetGray(1, 0, color.Gray{Y: 255})
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("X-Vision-Model", SubjectModel)
		w.Header().Set("X-Vision-Video-Id", videoID)
		w.Header().Set("X-Vision-Timestamp", r.FormValue("timestamp"))
		w.Header().Set("X-Vision-Width", "2")
		w.Header().Set("X-Vision-Height", "1")
		w.Header().Set("X-Vision-Mask-Encoding", "grayscale-png")
		if err := png.Encode(w, img); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	mask, err := (SubjectMaskProvider{
		Client: &Client{URL: server.URL, HTTP: server.Client()},
		Source: stubSubjectFrame{jpeg: []byte(frame)},
	}).SubjectMask(context.Background(), videoID, 3)
	if err != nil {
		t.Fatal(err)
	}
	rgba, ok := mask.(*image.RGBA)
	if !ok {
		t.Fatalf("mask type %T", mask)
	}
	bg := rgba.RGBAAt(0, 0)
	person := rgba.RGBAAt(1, 0)
	if bg.A != 0 || person.A != 255 {
		t.Fatalf("coverage alpha background %+v person %+v", bg, person)
	}
}
