package extensionpack

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestChromeArchiveIsAnUnpackedExtension(t *testing.T) {
	files := mustZip(t, ChromeArchive)
	if _, ok := files["manifest.json"]; !ok {
		t.Fatal("manifest.json is not at the root of the chrome zip")
	}
	if _, ok := files["service_worker.js"]; !ok {
		t.Fatal("missing service_worker.js")
	}
	common := files["common/rewind_common.js"]
	if !strings.Contains(common, "inspectPageLive") {
		t.Fatal("chrome archive is missing the shared live detector")
	}
	if strings.Contains(files["manifest.json"], "rewind@local") {
		t.Fatal("chrome archive contains the firefox manifest")
	}
	assertInstallable(t, files)
}

func TestFirefoxArchiveIsAnXPI(t *testing.T) {
	files := mustZip(t, FirefoxArchive)
	manifest := files["manifest.json"]
	if !strings.Contains(manifest, "rewind@local") {
		t.Fatal("firefox archive is missing its extension id")
	}
	if _, ok := files["background.js"]; !ok {
		t.Fatal("missing background.js")
	}
	if strings.Contains(files["INSTALL.txt"], "chrome://extensions") {
		t.Fatal("firefox instructions describe the chrome install")
	}
	assertInstallable(t, files)
}

func assertInstallable(t *testing.T, files map[string]string) {
	t.Helper()
	for name := range files {
		if strings.HasSuffix(strings.ToLower(name), "readme.md") {
			t.Fatalf("dev readme was packaged: %s", name)
		}
		if strings.Contains(name, `\`) || strings.Contains(name, "..") {
			t.Fatalf("unsafe zip path %q", name)
		}
	}
	if !strings.Contains(files["INSTALL.txt"], "log in") {
		t.Fatal("missing install instructions")
	}
}

func mustZip(t *testing.T, build func() ([]byte, error)) map[string]string {
	t.Helper()
	body, err := build()
	if err != nil {
		t.Fatal(err)
	}
	if len(body) < 4 || string(body[:2]) != "PK" {
		t.Fatal("archive is not a zip")
	}
	reader, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]string, len(reader.File))
	for _, file := range reader.File {
		rc, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		contents, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[file.Name] = string(contents)
	}
	return files
}
