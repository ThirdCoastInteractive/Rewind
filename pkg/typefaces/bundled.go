package typefaces

import (
	"embed"
	"os"
	"path/filepath"
	"sync"
)

//go:embed fonts/Anton-Regular.ttf fonts/BebasNeue-Regular.ttf fonts/Oswald-wght.ttf fonts/Montserrat-wght.ttf fonts/Montserrat-ExtraBold.ttf fonts/ArchivoBlack-Regular.ttf fonts/Bangers-Regular.ttf fonts/LuckiestGuy-Regular.ttf
var bundledFS embed.FS

var bundledOnce sync.Once
var bundledFontPaths map[string]string

func bundledPaths() map[string]string {
	bundledOnce.Do(func() {
		bundledFontPaths = map[string]string{}
		dir, err := os.MkdirTemp("", "rewind-caption-fonts-")
		if err != nil {
			return
		}
		for family, file := range map[string]string{
			"Anton":                "Anton-Regular.ttf",
			"Archivo Black":        "ArchivoBlack-Regular.ttf",
			"Bangers":              "Bangers-Regular.ttf",
			"Bebas Neue":           "BebasNeue-Regular.ttf",
			"Luckiest Guy":         "LuckiestGuy-Regular.ttf",
			"Montserrat":           "Montserrat-wght.ttf",
			"Montserrat ExtraBold": "Montserrat-ExtraBold.ttf",
			"Oswald":               "Oswald-wght.ttf",
		} {
			data, err := bundledFS.ReadFile("fonts/" + file)
			if err != nil {
				continue
			}
			path := filepath.Join(dir, file)
			if os.WriteFile(path, data, 0o600) == nil {
				bundledFontPaths[family] = path
			}
		}
	})
	return bundledFontPaths
}
