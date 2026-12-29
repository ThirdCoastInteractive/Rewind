package video_api

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type dvrSpanRecorder struct{ spans []sdktrace.ReadOnlySpan }

func (r *dvrSpanRecorder) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	r.spans = append(r.spans, spans...)
	return nil
}
func (*dvrSpanRecorder) Shutdown(context.Context) error { return nil }

func TestDVRRangeTrace(t *testing.T) {
	previous := otel.GetTracerProvider()
	recorder := &dvrSpanRecorder{}
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(recorder))
	otel.SetTracerProvider(provider)
	defer func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	}()
	media := filepath.Join(t.TempDir(), "video.live-job.ts")
	if err := os.WriteFile(media, []byte("oldnew"), 0644); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/stream?dvr=1", nil)
	req.Header.Set("X-Rewind-Playback", strings.Repeat("a", 32))
	req.Header.Set("X-Rewind-Target-Ms", "30000")
	req.Header.Set("Range", "bytes=3-5")
	c := echo.New().NewContext(req, httptest.NewRecorder())
	c.SetParamNames("id")
	c.SetParamValues("video")
	if err := serveDVR(c, media); err != nil {
		t.Fatal(err)
	}
	if len(recorder.spans) != 1 || recorder.spans[0].Name() != "dvr.range" {
		t.Fatalf("unexpected spans %v", recorder.spans)
	}
	values := make(map[string]string)
	for _, kv := range recorder.spans[0].Attributes() {
		values[string(kv.Key)] = kv.Value.Emit()
	}
	for key, want := range map[string]string{
		"video.id": "video", "playback.id": strings.Repeat("a", 32), "playback.target_ms": "30000",
		"http.response.status_code": "206", "http.response.body.size": "3", "dvr.first_byte": "3", "dvr.last_byte": "5",
	} {
		if values[key] != want {
			t.Errorf("%s got %q want %q", key, values[key], want)
		}
	}
}

func TestDVRPlaybackTelemetryBounds(t *testing.T) {
	e := playbackEvent{ID: strings.Repeat("a", 32), Engine: "mse", Event: "seeked", Target: 21600000, Elapsed: 215}
	if !e.valid() {
		t.Fatal("valid seek rejected")
	}
	for _, change := range []func(*playbackEvent){
		func(e *playbackEvent) { e.Event = "request body" },
		func(e *playbackEvent) { e.ID = "raw cookie" },
		func(e *playbackEvent) { e.Engine = "arbitrary label" },
		func(e *playbackEvent) { e.Elapsed = -1 },
	} {
		bad := e
		change(&bad)
		if bad.valid() {
			t.Fatalf("unexpectedly accepted %+v", bad)
		}
	}
}

func TestDVRNativePlaylistCorrelation(t *testing.T) {
	media := filepath.Join(t.TempDir(), "video.live-job.ts")
	if err := os.WriteFile(media+".m3u8", []byte("#EXTM3U\nstream?dvr=1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{strings.Repeat("e", 32), "untrusted"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/stream?playback="+id, nil)
		if err := serveDVR(echo.New().NewContext(req, rec), media); err != nil {
			t.Fatal(err)
		}
		want := "stream?dvr=1"
		if id != "untrusted" {
			want += "&playback=" + id
		}
		if rec.Body.String() != "#EXTM3U\n"+want+"\n" {
			t.Fatal(rec.Body.String())
		}
	}
}

func TestEventPlaylistServesOnlyRequestedTransportRange(t *testing.T) {
	root := t.TempDir()
	media := filepath.Join(root, "video.live-job.ts")
	if err := os.WriteFile(media, []byte("oldnew"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(media+".m3u8", []byte("#EXTM3U"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		url, byteRange, mime, body string
		code                       int
	}{
		{"/stream", "", "application/vnd.apple.mpegurl", "#EXTM3U", 200},
		{"/stream?dvr=1", "bytes=3-5", "video/mp2t", "new", 206},
	} {
		req := httptest.NewRequest("GET", tc.url, nil)
		if tc.byteRange != "" {
			req.Header.Set("Range", tc.byteRange)
		}
		rec := httptest.NewRecorder()
		if err := serveDVR(echo.New().NewContext(req, rec), media); err != nil {
			t.Fatal(err)
		}
		if rec.Code != tc.code || rec.Body.String() != tc.body || rec.Header().Get("Content-Type") != tc.mime || rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%d %s %v", rec.Code, rec.Body.String(), rec.Header())
		}
	}
}
