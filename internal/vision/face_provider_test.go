package vision

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/poster"
)

type testFaceFrame []byte

func (f testFaceFrame) FaceFrame(context.Context, string, float64) ([]byte, error) { return f, nil }

func TestFaceProviderUsesExactFrameAndCanonicalCoordinates(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 960, 540))
	img.Set(0, 0, color.White)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, nil); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/predict" {
			t.Fatalf("path = %s", r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(r.FormValue("entries"), "facial-recognition") {
			t.Fatalf("unexpected entries: %s", r.FormValue("entries"))
		}
		_, _, err := r.FormFile("image")
		if err != nil {
			t.Fatalf("image upload missing: %v", err)
		}
		_, _ = w.Write([]byte(`{"imageWidth":960,"imageHeight":540,"facial-recognition":[{"boundingBox":{"x1":120,"y1":90,"x2":360,"y2":270},"score":0.95,"embedding":""}]}`))
	}))
	defer server.Close()
	ready := false
	p := FaceProvider{Client: &Client{URL: server.URL}, Source: testFaceFrame(encoded.Bytes()), Ready: func(context.Context) error { ready = true; return nil }}
	faces, err := p.Faces(context.Background(), "video", 12.5)
	if err != nil {
		t.Fatal(err)
	}
	if !ready {
		t.Fatal("model readiness was not checked")
	}
	if len(faces) != 1 || faces[0] != (poster.Face{X: 240, Y: 180, W: 480, H: 360}) {
		t.Fatalf("canonical faces = %+v", faces)
	}
}
