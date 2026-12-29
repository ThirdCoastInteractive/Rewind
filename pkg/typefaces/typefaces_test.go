package typefaces

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/font/opentype"
)

func TestSlug(t *testing.T) {
	t.Parallel()
	if got := slug("Playfair Display"); got != "playfair-display" {
		t.Fatalf("got %q", got)
	}
	if got := slug("UnifrakturCook"); got != "unifrakturcook" {
		t.Fatalf("got %q", got)
	}
}

func TestBundledCaptionFamiliesHaveRenderableFiles(t *testing.T) {
	faces := Bundled()
	want := map[string]bool{
		"Anton": true, "Archivo Black": true, "Bangers": true, "Bebas Neue": true,
		"Luckiest Guy": true, "Oswald": true, "Montserrat": true, "Montserrat ExtraBold": true,
	}
	for _, face := range faces {
		if _, ok := want[face.Family]; ok {
			st, err := os.Stat(face.Regular)
			if err != nil || st.Size() < 10000 {
				t.Errorf("font %s unavailable: %s (%v)", face.Family, face.Regular, err)
			}
			if len(face.Weights) == 0 {
				t.Errorf("font %s has no weight metadata", face.Family)
			}
			delete(want, face.Family)
		}
	}
	for family := range want {
		t.Errorf("bundled family missing: %s", family)
	}
}

func TestTypefaceHookFontsParse(t *testing.T) {
	for _, family := range []string{"Archivo Black", "Bangers", "Luckiest Guy"} {
		path := File(family, true)
		if path == "" {
			t.Fatalf("%s did not resolve", family)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", family, err)
		}
		if !openTypeMagic(b) {
			t.Fatalf("%s is not a TrueType/OpenType file", family)
		}
		if _, err := opentype.Parse(b); err != nil {
			t.Fatalf("%s: %v", family, err)
		}
	}
	if File("Bangers", true) == "" {
		t.Fatal(`typefaces.File("Bangers", true) is empty`)
	}
}

func openTypeMagic(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	switch string(b[:4]) {
	case "true", "OTTO", "ttcf":
		return true
	default:
		return b[0] == 0x00 && b[1] == 0x01 && b[2] == 0x00 && b[3] == 0x00
	}
}

func TestMontserratBoldUsesStaticExtraBoldFace(t *testing.T) {
	regular, bold := File("Montserrat", false), File("Montserrat", true)
	if regular == "" || bold == "" || regular == bold {
		t.Fatalf("Montserrat regular/bold paths: %q / %q", regular, bold)
	}
	if st, err := os.Stat(bold); err != nil || st.Size() < 10000 {
		t.Fatalf("ExtraBold face unavailable: %q (%v)", bold, err)
	}
}

func TestLoadFamily(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	regular := filepath.Join(dir, "latin-400-normal.ttf")
	if err := os.WriteFile(regular, make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	meta := familyMeta{
		ID:     "playfair-display",
		Family: "Playfair Display",
		Files:  []familyFile{{Weight: 400, Style: "normal", Path: "latin-400-normal.ttf"}},
	}
	if err := writeFamilyMeta(dir, meta); err != nil {
		t.Fatal(err)
	}
	f, err := loadFamily(dir)
	if err != nil {
		t.Fatal(err)
	}
	if f.Family != "Playfair Display" || f.Regular == "" {
		t.Fatalf("%+v", f)
	}
	if f.Bold != f.Regular {
		t.Fatalf("bold should fall back to regular: %+v", f)
	}
}

func TestFileUsesFONTS_DIR(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FONTS_DIR", root)
	fam := filepath.Join(root, "google", "inter")
	if err := os.MkdirAll(fam, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fam, "latin-700-normal.ttf"), make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeFamilyMeta(fam, familyMeta{
		ID: "inter", Family: "Inter",
		Files: []familyFile{{Weight: 700, Style: "normal", Path: "latin-700-normal.ttf"}},
	}); err != nil {
		t.Fatal(err)
	}
	p := File("Inter", true)
	if p == "" {
		t.Fatal("expected path")
	}
	f, ok := Lookup("Inter")
	if !ok || f.ID != "inter" {
		t.Fatalf("lookup %+v %v", f, ok)
	}
}
