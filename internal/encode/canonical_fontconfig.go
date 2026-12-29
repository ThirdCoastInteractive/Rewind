package encode

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"thirdcoast.systems/rewind/internal/stitch"
)

// anonymousFontConfig verifies captured fonts and asks Fontconfig to load them
// from their existing immutable directories, without copying font files.
func anonymousFontConfig(fonts []stitch.FontReference, files *[]*os.File) ([]string, error) {
	if len(fonts) == 0 {
		return nil, nil
	}
	dirs := map[string]bool{}
	for _, font := range fonts {
		if strings.TrimSpace(font.Path) == "" {
			return nil, fmt.Errorf("canonical frame font %q has no installed path", font.Family)
		}
		data, err := os.ReadFile(font.Path)
		if err != nil {
			return nil, fmt.Errorf("canonical frame font %q: %w", font.Family, err)
		}
		sum := sha256.Sum256(data)
		if font.Hash != "" && !strings.EqualFold(font.Hash, hex.EncodeToString(sum[:])) {
			return nil, fmt.Errorf("canonical frame font %q changed since the snapshot", font.Family)
		}
		if len(font.Data) > 0 && !bytes.Equal(font.Data, data) {
			return nil, fmt.Errorf("canonical frame font %q differs from the snapshot", font.Family)
		}
		dirs[filepath.Dir(font.Path)] = true
	}
	var config strings.Builder
	config.WriteString("<?xml version=\"1.0\"?><fontconfig><cachedir>/dev/null</cachedir>")
	for dir := range dirs {
		config.WriteString("<dir>")
		_ = xml.EscapeText(&config, []byte(dir))
		config.WriteString("</dir>")
	}
	config.WriteString("</fontconfig>")
	fd := 3 + len(*files)
	f, path, err := newAnonymousRenderAsset("rewind-fontconfig", []byte(config.String()), fd)
	if err != nil {
		return nil, err
	}
	*files = append(*files, f)
	// Fontconfig otherwise falls back to $XDG_CACHE_HOME/fontconfig if its
	// configured cache directory cannot be used. /dev/null cannot contain a
	// directory, so the fallback remains in-memory and produces no files.
	return []string{"FONTCONFIG_FILE=" + path, "XDG_CACHE_HOME=/dev/null"}, nil
}
