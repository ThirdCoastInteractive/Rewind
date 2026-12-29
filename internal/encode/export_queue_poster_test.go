package encode

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func testPosterPNG(t *testing.T) []byte {
	t.Helper()
	var data bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestExtractReadyExportPosterReusesValidPNGAndPersistsPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "job.poster.png")
	want := testPosterPNG(t)
	if err := os.WriteFile(path, want, 0o600); err != nil {
		t.Fatal(err)
	}
	rendered, persisted := false, ""
	err := extractReadyExportPosterAt(path, func() ([]byte, error) {
		rendered = true
		return nil, errors.New("render must be skipped")
	}, func(got string) error {
		persisted = got
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if rendered || persisted != path {
		t.Fatalf("rendered=%t persisted=%q; want render skipped and path persisted", rendered, persisted)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("reused poster changed: err=%v", err)
	}
}

func TestExtractReadyExportPosterRendersMissingPNG(t *testing.T) {
	path := filepath.Join(t.TempDir(), "job.poster.png")
	want := testPosterPNG(t)
	rendered, persisted := false, ""
	err := extractReadyExportPosterAt(path, func() ([]byte, error) {
		rendered = true
		return want, nil
	}, func(got string) error {
		persisted = got
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("generated poster mismatch: err=%v", err)
	}
	if !rendered || persisted != path {
		t.Fatalf("rendered=%t persisted=%q; want render and persisted path", rendered, persisted)
	}
}

func TestExtractReadyExportPosterRegeneratesInvalidExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "job.poster.png")
	if err := os.WriteFile(path, []byte("not a png"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := testPosterPNG(t)
	rendered := false
	err := extractReadyExportPosterAt(path, func() ([]byte, error) {
		rendered = true
		return want, nil
	}, func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) || !rendered {
		t.Fatalf("invalid poster wasn't replaced: rendered=%t err=%v", rendered, err)
	}
}

func TestExtractReadyExportPosterPropagatesFailures(t *testing.T) {
	t.Run("render", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "job.poster.png")
		wantErr := errors.New("render failed")
		persisted := false
		err := extractReadyExportPosterAt(path, func() ([]byte, error) { return nil, wantErr }, func(string) error {
			persisted = true
			return nil
		})
		if !errors.Is(err, wantErr) || persisted {
			t.Fatalf("error=%v persisted=%t; want render error and no update", err, persisted)
		}
	})

	t.Run("persist", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "job.poster.png")
		wantErr := errors.New("database update failed")
		err := extractReadyExportPosterAt(path, func() ([]byte, error) { return testPosterPNG(t), nil }, func(string) error { return wantErr })
		if !errors.Is(err, wantErr) {
			t.Fatalf("error=%v, want persistence failure", err)
		}
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("poster remains after failed persistence: %v", statErr)
		}
	})
}
