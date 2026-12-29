// Package typefaces lists bundled and downloaded fonts for titles and captions.
// Google families are pulled as TTF via Fontsource (the Google Fonts corpus).
package typefaces

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Face is one installed family with at least a regular or bold TTF.
type Face struct {
	ID       string   `json:"id"`
	Family   string   `json:"family"`
	Source   string   `json:"source"` // bundled | google
	Regular  string   `json:"regular,omitempty"`
	Bold     string   `json:"bold,omitempty"`
	Dir      string   `json:"dir,omitempty"`
	Category string   `json:"category,omitempty"`
	Weights  []int    `json:"weights,omitempty"`
	Aliases  []string `json:"aliases,omitempty"`
}

type familyMeta struct {
	ID       string       `json:"id"`
	Family   string       `json:"family"`
	Category string       `json:"category,omitempty"`
	Files    []familyFile `json:"files"`
}

type familyFile struct {
	Weight int    `json:"weight"`
	Style  string `json:"style"`
	Path   string `json:"path"`
}

// Dir is the persistent downloaded-font root (FONTS_DIR, default /fonts in
// the container or ./bin/fonts for a host binary).
func Dir() string {
	if d := strings.TrimSpace(os.Getenv("FONTS_DIR")); d != "" {
		return d
	}
	if st, err := os.Stat("/fonts"); err == nil && st.IsDir() {
		return "/fonts"
	}
	return filepath.Join("bin", "fonts")
}

func googleDir() string {
	return filepath.Join(Dir(), "google")
}

// Bundled are the families shipped in the image.
func Bundled() []Face {
	paths := bundledPaths()
	return []Face{
		{ID: "tomorrow", Family: "Tomorrow", Source: "bundled", Category: "sans-serif"},
		{ID: "unifraktur-cook", Family: "UnifrakturCook", Source: "bundled", Category: "display"},
		{ID: "anton", Family: "Anton", Source: "bundled", Regular: paths["Anton"], Bold: paths["Anton"], Category: "display", Weights: []int{400}},
		{ID: "archivo-black", Family: "Archivo Black", Source: "bundled", Regular: paths["Archivo Black"], Bold: paths["Archivo Black"], Category: "sans-serif", Weights: []int{400}},
		{ID: "bangers", Family: "Bangers", Source: "bundled", Regular: paths["Bangers"], Bold: paths["Bangers"], Category: "display", Weights: []int{400}},
		{ID: "bebas-neue", Family: "Bebas Neue", Source: "bundled", Regular: paths["Bebas Neue"], Bold: paths["Bebas Neue"], Category: "display", Weights: []int{400}},
		{ID: "luckiest-guy", Family: "Luckiest Guy", Source: "bundled", Regular: paths["Luckiest Guy"], Bold: paths["Luckiest Guy"], Category: "display", Weights: []int{400}},
		{ID: "oswald", Family: "Oswald", Source: "bundled", Regular: paths["Oswald"], Bold: paths["Oswald"], Category: "sans-serif", Weights: []int{200, 300, 400, 500, 600, 700}},
		{ID: "montserrat", Family: "Montserrat", Source: "bundled", Regular: paths["Montserrat"], Bold: paths["Montserrat ExtraBold"], Category: "sans-serif", Weights: []int{100, 200, 300, 400, 500, 600, 700, 800, 900}},
		{ID: "montserrat-extra-bold", Family: "Montserrat ExtraBold", Source: "bundled", Regular: paths["Montserrat ExtraBold"], Bold: paths["Montserrat ExtraBold"], Category: "sans-serif", Weights: []int{800}},
	}
}

// Installed is bundled plus every downloaded Google family and admin upload.
func Installed() []Face {
	out := appendInstalledDir(Bundled(), googleDir(), "google")
	out = appendInstalledDir(out, uploadedDir(), "uploaded")
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			ri, rj := 2, 2
			if out[i].Source == "bundled" {
				ri = 0
			} else if out[i].Source == "google" {
				ri = 1
			}
			if out[j].Source == "bundled" {
				rj = 0
			} else if out[j].Source == "google" {
				rj = 1
			}
			return ri < rj
		}
		return strings.ToLower(out[i].Family) < strings.ToLower(out[j].Family)
	})
	return out
}

// File returns a TTF path for family. bold prefers 700 then the heaviest file.
func File(family string, bold bool) string {
	family = strings.TrimSpace(family)
	if family == "" {
		return ""
	}
	for _, f := range Installed() {
		if !sameFamily(f, family) {
			continue
		}
		if bold {
			if f.Bold != "" {
				return f.Bold
			}
			return f.Regular
		}
		if f.Regular != "" {
			return f.Regular
		}
		return f.Bold
	}
	return ""
}

// InstalledIndex is family/id/slug → true for picker Use vs Install.
func InstalledIndex() map[string]bool {
	m := map[string]bool{}
	for _, f := range Installed() {
		m[strings.ToLower(f.Family)] = true
		m[f.ID] = true
		m[slug(f.Family)] = true
	}
	return m
}

// Lookup returns the installed face for a family name or id.
func Lookup(family string) (Face, bool) {
	family = strings.TrimSpace(family)
	for _, f := range Installed() {
		if sameFamily(f, family) {
			return f, true
		}
	}
	return Face{}, false
}

func sameFamily(f Face, name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if strings.ToLower(f.Family) == n || f.ID == n || slug(f.Family) == n {
		return true
	}
	for _, alias := range f.Aliases {
		if strings.EqualFold(alias, n) || slug(alias) == n {
			return true
		}
	}
	return false
}

func slug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevDash = false
		default:
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

func loadFamily(dir string) (Face, error) {
	// Snapshots resolve relative files against Face.Dir. Return absolute
	// paths even when the host uses the default relative bin/fonts root.
	dir, err := filepath.Abs(dir)
	if err != nil {
		return Face{}, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "family.json"))
	if err != nil {
		return Face{}, err
	}
	var meta familyMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return Face{}, err
	}
	f := Face{
		ID:       meta.ID,
		Family:   meta.Family,
		Source:   "uploaded",
		Dir:      dir,
		Category: meta.Category,
	}
	var regular, bold string
	bestRegDist, bestBold := 999, -1
	for _, file := range meta.Files {
		if !strings.EqualFold(file.Style, "normal") {
			continue
		}
		p := file.Path
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		if st, err := os.Stat(p); err != nil || st.Size() == 0 {
			continue
		}
		dist := file.Weight - 400
		if dist < 0 {
			dist = -dist
		}
		if dist < bestRegDist {
			bestRegDist = dist
			regular = p
		}
		if file.Weight >= 600 && file.Weight > bestBold {
			bestBold = file.Weight
			bold = p
		}
	}
	f.Regular = regular
	f.Bold = bold
	for _, file := range meta.Files {
		if strings.EqualFold(file.Style, "normal") && !containsWeight(f.Weights, file.Weight) {
			f.Weights = append(f.Weights, file.Weight)
		}
	}
	sort.Ints(f.Weights)
	if f.Bold == "" {
		f.Bold = f.Regular
	}
	if f.Regular == "" && f.Bold == "" {
		return Face{}, os.ErrNotExist
	}
	return f, nil
}

func containsWeight(weights []int, weight int) bool {
	for _, w := range weights {
		if w == weight {
			return true
		}
	}
	return false
}

func writeFamilyMeta(dir string, meta familyMeta) error {
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "family.json"), b, 0o644)
}
