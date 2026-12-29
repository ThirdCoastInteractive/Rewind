package web

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/internal/extensionpack"
)

func TestExtensionDownloadHeadersAndZip(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/extension/rewind-chrome.zip", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	if err := serveExtensionArchive(c, "rewind-chrome.zip", extensionpack.ChromeArchive); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.Contains(got, `filename="rewind-chrome.zip"`) {
		t.Fatalf("disposition %q", got)
	}
	if rec.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("content type %q", rec.Header().Get("Content-Type"))
	}

	reader, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var manifest string
	for _, file := range reader.File {
		if file.Name != "manifest.json" {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		manifest = string(body)
	}
	if !strings.Contains(manifest, "Rewind Video Archiver") {
		t.Fatal("downloaded zip is missing the chrome manifest")
	}
}
