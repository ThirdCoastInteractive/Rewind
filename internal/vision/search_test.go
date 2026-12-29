package vision

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestModelReadyUnreadableReportsPathUIDAndCause(t *testing.T) {
	t.Parallel()
	const body = `{"models":[{"name":"antelopev2","ready":false,"cause":"model_unreadable","error":"waiting_model: cause=model_unreadable path=/models/vision/antelopev2/detection/model.onnx uid=1000"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/capabilities" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	_, err := ModelReady(context.Background(), nil, &Client{URL: server.URL, HTTP: server.Client()}, FaceModel)
	if err == nil {
		t.Fatal("expected unreadable model error")
	}
	got := err.Error()
	for _, part := range []string{"waiting_model", "cause=model_unreadable", "/models/vision/antelopev2/detection/model.onnx", "uid=1000"} {
		if !strings.Contains(got, part) {
			t.Fatalf("error %q missing %s", got, part)
		}
	}
}

func TestNormalizeRejectsBadVectors(t *testing.T) {
	t.Parallel()
	cases := []string{
		`[]`,
		`[1,2,3]`,
		`[` + strings.Repeat("0,", 511) + `0]`,
		`[` + strings.Repeat("NaN,", 511) + `0]`,
		`"not-a-vector"`,
	}
	for _, raw := range cases {
		if _, err := Normalize(raw); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	vector, err := Normalize("[1," + strings.Repeat("0,", 510) + "0]")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(vector, "[1") {
		t.Fatalf("normalized=%s", vector)
	}
}

func TestSearchConsolidatesNearbyHits(t *testing.T) {
	t.Parallel()
	video := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	rows := []*db.SearchVisualEmbeddingsRow{
		{VideoID: video, SampleTs: 10, Similarity: 0.9},
		{VideoID: video, SampleTs: 12, Similarity: 0.8},
		{VideoID: video, SampleTs: 25, Similarity: 0.7},
		{VideoID: other, SampleTs: 11, Similarity: 0.6},
	}
	got := consolidate(rows, 20)
	if len(got) != 3 {
		t.Fatalf("len=%d", len(got))
	}
	if got[0].SampleTs != 10 || got[1].SampleTs != 25 || got[2].VideoID != other {
		t.Fatalf("%+v", got)
	}
	got = consolidate(rows, 1)
	if len(got) != 1 || got[0].SampleTs != 10 {
		t.Fatalf("limit: %+v", got)
	}
}

func TestSearchInputQuotedLimit(t *testing.T) {
	t.Parallel()
	var in SearchInput
	if err := json.Unmarshal([]byte(`{"text":"white tesla","limit":"8"}`), &in); err != nil {
		t.Fatal(err)
	}
	if in.Text != "white tesla" || int(in.Limit) != 8 {
		t.Fatalf("%+v", in)
	}
}

func TestSubjectMaskRequestsOneFrame(t *testing.T) {
	t.Parallel()
	const videoID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	var gotVideo, gotTimestamp string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/subject-mask" {
			t.Errorf("path %s", r.URL.Path)
		}
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			t.Error(err)
			return
		}
		gotVideo = r.FormValue("video_id")
		gotTimestamp = r.FormValue("timestamp")
		if _, _, err := r.FormFile("image"); err != nil {
			t.Errorf("image: %v", err)
		}
		img := image.NewGray(image.Rect(0, 0, 4, 3))
		img.SetGray(1, 1, color.Gray{Y: 255})
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("X-Vision-Model", SubjectModel)
		w.Header().Set("X-Vision-Video-Id", gotVideo)
		w.Header().Set("X-Vision-Timestamp", gotTimestamp)
		w.Header().Set("X-Vision-Width", "4")
		w.Header().Set("X-Vision-Height", "3")
		w.Header().Set("X-Vision-Mask-Encoding", "grayscale-png")
		if err := png.Encode(w, img); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	mask, err := (&Client{URL: server.URL, HTTP: server.Client()}).SubjectMask(context.Background(), videoID, 12.5, []byte("frame"))
	if err != nil {
		t.Fatal(err)
	}
	if gotVideo != videoID || gotTimestamp != "12.5" {
		t.Fatalf("request video=%s timestamp=%s", gotVideo, gotTimestamp)
	}
	if mask.Model != SubjectModel || mask.VideoID != videoID || mask.Timestamp != 12.5 || mask.Width != 4 || mask.Height != 3 || !bytes.HasPrefix(mask.PNG, []byte("\x89PNG")) {
		t.Fatalf("mask %+v", mask)
	}
}

func TestSubjectMaskMissingModelIsNotAMask(t *testing.T) {
	t.Parallel()
	const body = `{"detail":{"message":"subject segmenter not installed: model=mediapipe_selfie_segmentation action=python3 models.py mediapipe_selfie_segmentation --accept-subject-license"}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	_, err := (&Client{URL: server.URL, HTTP: server.Client()}).SubjectMask(context.Background(), "video-1", 1, []byte("frame"))
	if err == nil || !strings.Contains(err.Error(), "mediapipe_selfie_segmentation") || !strings.Contains(err.Error(), "accept-subject-license") || strings.Contains(err.Error(), "PNG") {
		t.Fatalf("error %v", err)
	}
}
