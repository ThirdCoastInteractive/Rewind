package typefaces

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
)

func TestSaveUploadRejects(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FONTS_DIR", root)

	_, err := SaveUpload(make([]byte, 6<<20), "big.ttf")
	if err == nil || !strings.Contains(err.Error(), "5 MiB") {
		t.Fatalf("oversize: %v", err)
	}
	_, err = SaveUpload([]byte("hello"), "notes.txt")
	if err == nil || !strings.Contains(err.Error(), ".ttf") {
		t.Fatalf("extension: %v", err)
	}
	_, err = SaveUpload([]byte("this is not a font"), "garbage.ttf")
	if err == nil || !strings.Contains(err.Error(), "cannot parse font") {
		t.Fatalf("garbage: %v", err)
	}
	_, err = SaveUpload(nil, "empty.otf")
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty: %v", err)
	}
	if ents, _ := os.ReadDir(root); len(ents) != 0 {
		t.Fatalf("rejections wrote %d entries", len(ents))
	}
}

func TestSaveUploadBundledName(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FONTS_DIR", root)
	data, err := bundledFS.ReadFile("fonts/Anton-Regular.ttf")
	if err != nil {
		t.Fatal(err)
	}
	_, err = SaveUpload(data, "Anton-Regular.ttf")
	if err == nil || !strings.Contains(err.Error(), "bundled") {
		t.Fatalf("anton: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "uploaded", "anton")); !os.IsNotExist(err) {
		t.Fatalf("bundled upload wrote a directory: %v", err)
	}
}

func TestSaveUploadGoRegular(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FONTS_DIR", root)
	face, err := SaveUpload(goregular.TTF, "Go-Regular.ttf")
	if err != nil {
		t.Fatal(err)
	}
	if face.Source != "uploaded" || face.ID == "" || face.Family == "" || face.Regular == "" {
		t.Fatalf("%+v", face)
	}
	if face.ID != slug(face.Family) {
		t.Fatalf("id %q family %q", face.ID, face.Family)
	}
	if len(face.Weights) != 1 || face.Weights[0] != 400 {
		t.Fatalf("weights %v", face.Weights)
	}
	raw, err := os.ReadFile(filepath.Join(uploadedDir(), face.ID, "family.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"weight": 400`) {
		t.Fatalf("meta %s", raw)
	}
	found := false
	for _, f := range Installed() {
		if f.ID == face.ID && f.Source == "uploaded" {
			found = true
		}
	}
	if !found {
		t.Fatal("Installed omitted the upload")
	}
}

func TestSaveUploadBoldFilename(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FONTS_DIR", root)
	face, err := SaveUpload(goregular.TTF, "WidgetExtraBold.ttf")
	if err != nil {
		t.Fatal(err)
	}
	if len(face.Weights) != 1 || face.Weights[0] != 800 {
		t.Fatalf("weights %v", face.Weights)
	}
	if face.Bold == "" || face.Bold != face.Regular {
		t.Fatalf("bold file %+v", face)
	}
}

func TestSaveUploadParsedBoldWeight(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FONTS_DIR", root)
	parsed, err := opentype.Parse(gobold.TTF)
	if err != nil {
		t.Fatal(err)
	}
	if fontFamilyName(parsed) == "" {
		t.Fatal("expected a name-table family")
	}
	// Go Bold's OS/2 class is 600. The filename still marks it bold.
	if w := os2Weight(gobold.TTF); w != 600 {
		t.Fatalf("os/2 weight %d", w)
	}
	face, err := SaveUpload(gobold.TTF, "GoBold.ttf")
	if err != nil {
		t.Fatal(err)
	}
	if len(face.Weights) != 1 || face.Weights[0] != 700 {
		t.Fatalf("weights %v", face.Weights)
	}
	if face.Bold == "" {
		t.Fatal("bold file missing")
	}
}

func TestSaveUploadOS2Weight(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FONTS_DIR", root)
	data := append([]byte(nil), goregular.TTF...)
	if !patchOS2Weight(data, 700) {
		t.Fatal("could not patch usWeightClass")
	}
	if w := os2Weight(data); w != 700 {
		t.Fatalf("patched weight %d", w)
	}
	face, err := SaveUpload(data, "Custom-Regular.ttf")
	if err != nil {
		t.Fatal(err)
	}
	if len(face.Weights) != 1 || face.Weights[0] != 700 || face.Bold == "" {
		t.Fatalf("%+v", face)
	}
}

func patchOS2Weight(data []byte, weight int) bool {
	if len(data) < 12 {
		return false
	}
	numTables := int(data[4])<<8 | int(data[5])
	for i := 0; i < numTables; i++ {
		off := 12 + i*16
		if off+16 > len(data) || string(data[off:off+4]) != "OS/2" {
			continue
		}
		tableOff := int(data[off+8])<<24 | int(data[off+9])<<16 | int(data[off+10])<<8 | int(data[off+11])
		if tableOff+6 > len(data) {
			return false
		}
		data[tableOff+4] = byte(weight >> 8)
		data[tableOff+5] = byte(weight)
		return true
	}
	return false
}

func TestUploadCleanFilename(t *testing.T) {
	if got := cleanFontFilename("My_Cool-Font.otf"); got != "My Cool Font" {
		t.Fatalf("got %q", got)
	}
}

func TestInstalledSkipsBrokenUpload(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FONTS_DIR", root)
	if err := os.MkdirAll(filepath.Join(root, "uploaded", "broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range Installed() {
		if f.ID == "broken" {
			t.Fatal("broken dir was listed")
		}
	}
}

func TestUploadUninstall(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FONTS_DIR", root)
	face, err := SaveUpload(goregular.TTF, "Go-Regular.ttf")
	if err != nil {
		t.Fatal(err)
	}
	bundledDir := filepath.Join(root, "uploaded", "anton")
	if err := os.MkdirAll(bundledDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundledDir, "family.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall("anton"); err == nil || !strings.Contains(err.Error(), "bundled") {
		t.Fatalf("anton uninstall: %v", err)
	}
	if _, err := os.Stat(bundledDir); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(face.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "uploaded", face.ID)); !os.IsNotExist(err) {
		t.Fatalf("uploaded dir remains: %v", err)
	}
	if err := Uninstall(face.ID); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("second uninstall: %v", err)
	}
}
