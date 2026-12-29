package poster

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	xdraw "golang.org/x/image/draw"
)

const (
	// Width and Height are the thumbnail size.
	Width  = 1280
	Height = 720
)

// Crop is a source rectangle in pixels.
type Crop struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// Compose scales frames into one 1280x720 image and draws words on top.
// A set crop is clipped before scaling. An unset crop scales the full frame.
// Frames are placed left to right. A missing font file is returned and nothing
// is written by the caller.
func Compose(frames []image.Image, crops []*Crop, words []string, style Style) (*image.RGBA, error) {
	dst := image.NewRGBA(image.Rect(0, 0, Width, Height))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.Black), image.Point{}, draw.Src)
	n := 0
	for _, img := range frames {
		if img != nil {
			n++
		}
	}
	if n > 0 {
		panelW := Width / n
		slot := 0
		for i, img := range frames {
			if img == nil {
				continue
			}
			x0 := slot * panelW
			x1 := x0 + panelW
			if slot == n-1 {
				x1 = Width
			}
			slot++
			cropped := clip(img, cropAt(crops, i))
			scaled := scaleTo(cropped, x1-x0, Height)
			draw.Draw(dst, image.Rect(x0, 0, x1, Height), scaled, scaled.Bounds().Min, draw.Src)
		}
	}
	if err := DrawWords(dst, words, style); err != nil {
		return nil, err
	}
	return dst, nil
}

func cropAt(crops []*Crop, i int) *Crop {
	if i < 0 || i >= len(crops) {
		return nil
	}
	return crops[i]
}

func clip(img image.Image, c *Crop) image.Image {
	if img == nil || c == nil || c.W <= 0 || c.H <= 0 {
		return img
	}
	b := img.Bounds()
	r := image.Rect(b.Min.X+c.X, b.Min.Y+c.Y, b.Min.X+c.X+c.W, b.Min.Y+c.Y+c.H).Intersect(b)
	if r.Empty() {
		return img
	}
	if s, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return s.SubImage(r)
	}
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), img, r.Min, draw.Src)
	return dst
}

func scaleTo(src image.Image, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if src == nil || w <= 0 || h <= 0 || src.Bounds().Empty() {
		return dst
	}
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

// ExportsDir is EXPORTS_DIR, or /exports, matching the stitch export root.
func ExportsDir() string {
	if d := strings.TrimSpace(os.Getenv("EXPORTS_DIR")); d != "" {
		return d
	}
	return "/exports"
}

// ThumbnailFile is the project thumbnail next to other stitch-assets.
// stitch.Store.AddAsset writes immutable assets in the same directory.
func ThumbnailFile(projectID string) string {
	projectID = strings.TrimSpace(projectID)
	return filepath.Join(ExportsDir(), "stitch-assets", projectID, "thumbnail.png")
}

// WritePNG writes path without removing sibling files in the directory.
// An existing thumbnail.png is replaced. Other project files stay.
func WritePNG(path string, img image.Image) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".thumb-*.png")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	err = png.Encode(tmp, img)
	cerr := tmp.Close()
	if err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err = os.Rename(tmpName, path); err != nil {
		// Windows rename does not replace. Remove only this thumbnail path.
		_ = os.Remove(path)
		if err = os.Rename(tmpName, path); err != nil {
			_ = os.Remove(tmpName)
			return err
		}
	}
	return nil
}
