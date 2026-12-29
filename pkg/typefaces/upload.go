package typefaces

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
)

const maxUploadBytes = 5 << 20

func uploadedDir() string {
	return filepath.Join(Dir(), "uploaded")
}

// SaveUpload installs one .ttf or .otf under FONTS_DIR/uploaded.
// Bundled families are refused. A regular file is stored at weight 400.
// A bold file (OS/2 weight >= 700, or a filename containing ExtraBold or Bold)
// keeps that weight so loadFamily treats it as the bold file.
func SaveUpload(data []byte, filename string) (Face, error) {
	if len(data) == 0 {
		return Face{}, fmt.Errorf("font file is empty")
	}
	if len(data) > maxUploadBytes {
		return Face{}, fmt.Errorf("font file is larger than 5 MiB")
	}
	base := uploadBaseName(filename)
	ext := strings.ToLower(filepath.Ext(base))
	if ext != ".ttf" && ext != ".otf" {
		return Face{}, fmt.Errorf("font must be .ttf or .otf")
	}
	parsed, err := opentype.Parse(data)
	if err != nil {
		return Face{}, fmt.Errorf("cannot parse font: %w", err)
	}
	family := fontFamilyName(parsed)
	if family == "" {
		family = cleanFontFilename(base)
	}
	if family == "" {
		return Face{}, fmt.Errorf("font has no family name")
	}
	id := slug(family)
	if id == "" {
		return Face{}, fmt.Errorf("font has no family name")
	}
	if blocksBundledUpload(id, family) {
		return Face{}, fmt.Errorf("cannot overwrite bundled font %s", id)
	}
	weight := uploadWeight(data, base)
	dir := filepath.Join(uploadedDir(), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Face{}, err
	}
	stored := fmt.Sprintf("latin-%d-normal%s", weight, ext)
	dest := filepath.Join(dir, stored)
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return Face{}, err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return Face{}, err
	}
	meta := familyMeta{
		ID:     id,
		Family: family,
		Files:  []familyFile{{Weight: weight, Style: "normal", Path: stored}},
	}
	if err := writeFamilyMeta(dir, meta); err != nil {
		return Face{}, err
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		name := e.Name()
		if name == "family.json" || name == stored || e.IsDir() {
			continue
		}
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".ttf") || strings.HasSuffix(lower, ".otf") || strings.HasSuffix(lower, ".tmp") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	face, err := loadFamily(dir)
	if err != nil {
		return Face{}, err
	}
	face.Source = "uploaded"
	return face, nil
}

func appendInstalledDir(out []Face, root, source string) []Face {
	ents, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		f, err := loadFamily(filepath.Join(root, e.Name()))
		if err != nil {
			continue
		}
		f.Source = source
		out = append(out, f)
	}
	return out
}

func uploadBaseName(filename string) string {
	filename = strings.TrimSpace(strings.ReplaceAll(filename, "\\", "/"))
	return filepath.Base(filename)
}

func cleanFontFilename(base string) string {
	name := strings.TrimSuffix(base, filepath.Ext(base))
	name = strings.NewReplacer("_", " ", "-", " ").Replace(name)
	return strings.Join(strings.Fields(name), " ")
}

func fontFamilyName(f *sfnt.Font) string {
	if f == nil {
		return ""
	}
	for _, id := range []sfnt.NameID{sfnt.NameIDTypographicFamily, sfnt.NameIDFamily} {
		name, err := f.Name(nil, id)
		if err != nil {
			continue
		}
		name = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
			if r < 32 || r == 0x7f {
				return -1
			}
			return r
		}, name)), " ")
		if name != "" {
			return name
		}
	}
	return ""
}

func uploadWeight(data []byte, base string) int {
	weight := os2Weight(data)
	nameBold, nameWeight := filenameBold(base)
	if weight >= 700 || nameBold {
		if weight >= 700 {
			return weight
		}
		if nameWeight >= 700 {
			return nameWeight
		}
		return 700
	}
	return 400
}

func filenameBold(base string) (bool, int) {
	stem := strings.TrimSuffix(strings.ToLower(base), filepath.Ext(strings.ToLower(base)))
	compact := strings.NewReplacer("-", "", "_", "", " ", "").Replace(stem)
	if strings.Contains(compact, "extrabold") {
		return true, 800
	}
	if strings.Contains(compact, "bold") {
		return true, 700
	}
	return false, 0
}

// os2Weight reads usWeightClass from the OS/2 table. Zero means the table is absent.
func os2Weight(data []byte) int {
	if len(data) < 12 {
		return 0
	}
	numTables := int(binary.BigEndian.Uint16(data[4:6]))
	for i := 0; i < numTables; i++ {
		off := 12 + i*16
		if off+16 > len(data) {
			return 0
		}
		if string(data[off:off+4]) != "OS/2" {
			continue
		}
		tableOff := int(binary.BigEndian.Uint32(data[off+8 : off+12]))
		tableLen := int(binary.BigEndian.Uint32(data[off+12 : off+16]))
		if tableLen < 6 || tableOff < 0 || tableOff+6 > len(data) {
			return 0
		}
		return int(binary.BigEndian.Uint16(data[tableOff+4 : tableOff+6]))
	}
	return 0
}

func bundledUploadID(id string) bool {
	switch slug(id) {
	case "tomorrow", "unifraktur-cook", "unifrakturcook", "anton", "bebas-neue", "bebasneue", "oswald", "montserrat", "montserrat-extra-bold", "montserrat-extrabold", "archivo-black", "archivoblack", "bangers", "luckiest-guy", "luckiestguy":
		return true
	default:
		return false
	}
}

func blocksBundledUpload(id, family string) bool {
	if bundledUploadID(id) || bundledUploadID(slug(family)) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(family)) {
	case "tomorrow", "unifrakturcook", "unifraktur cook", "anton", "bebas neue", "bebasneue", "oswald", "montserrat", "montserrat extrabold", "montserrat extra bold", "archivo black", "bangers", "luckiest guy":
		return true
	default:
		return false
	}
}
