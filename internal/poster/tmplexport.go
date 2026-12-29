package poster

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"math"

	xdraw "golang.org/x/image/draw"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

// EncodeUpload writes a JPEG smaller than thumbtmpl.MaxUploadBytes.
// Quality drops before the image is scaled. The result stays at or above thumbtmpl.YouTubeFloor.
// It returns an error when the floor size still does not fit under the cap.
func EncodeUpload(img image.Image, aspect string) ([]byte, error) {
	if img == nil {
		return nil, fmt.Errorf("nil image")
	}
	floorW, floorH, maxBytes, err := thumbtmpl.YouTubeFloor(aspect)
	if err != nil {
		return nil, err
	}
	cur := cloneRGBA(img)
	w, h := cur.Bounds().Dx(), cur.Bounds().Dy()
	if w < 1 || h < 1 {
		return nil, fmt.Errorf("image is empty")
	}
	if w < floorW || h < floorH {
		nw, nh := scaleAtLeast(w, h, floorW, floorH)
		cur = scaleRGBA(cur, nw, nh)
		w, h = nw, nh
	}
	qualities := []int{90, 82, 74, 66, 58, 50, 42, 34, 26, 18, 12, 8, 4, 1}
	for step := 0; step < 16; step++ {
		if encoded, ok := encodeUnder(cur, qualities, maxBytes); ok {
			return encoded, nil
		}
		nw, nh, ok := nextUploadSize(w, h, floorW, floorH)
		if !ok {
			return nil, fmt.Errorf("jpeg exceeds %d bytes at %dx%d", maxBytes, w, h)
		}
		cur = scaleRGBA(cur, nw, nh)
		w, h = nw, nh
	}
	return nil, fmt.Errorf("jpeg exceeds %d bytes at %dx%d", maxBytes, w, h)
}

func encodeUnder(img image.Image, qualities []int, maxBytes int) ([]byte, bool) {
	for _, q := range qualities {
		if q < 1 {
			q = 1
		}
		if q > 100 {
			q = 100
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, false
		}
		if buf.Len() < maxBytes {
			return buf.Bytes(), true
		}
	}
	return nil, false
}

func nextUploadSize(w, h, floorW, floorH int) (int, int, bool) {
	if w <= floorW && h <= floorH {
		return w, h, false
	}
	minScale := math.Max(float64(floorW)/float64(w), float64(floorH)/float64(h))
	if minScale >= 1 {
		return w, h, false
	}
	scale := 0.85
	if scale < minScale {
		scale = minScale
	}
	nw := int(math.Round(float64(w) * scale))
	nh := int(math.Round(float64(h) * scale))
	if nw < floorW {
		nw = floorW
	}
	if nh < floorH {
		nh = floorH
	}
	if nw >= w && nh >= h {
		if w == floorW && h == floorH {
			return w, h, false
		}
		return floorW, floorH, true
	}
	return nw, nh, true
}

func scaleAtLeast(w, h, floorW, floorH int) (int, int) {
	scale := math.Max(float64(floorW)/float64(w), float64(floorH)/float64(h))
	if scale < 1 {
		scale = 1
	}
	nw := int(math.Ceil(float64(w) * scale))
	nh := int(math.Ceil(float64(h) * scale))
	if nw < floorW {
		nw = floorW
	}
	if nh < floorH {
		nh = floorH
	}
	return nw, nh
}

func cloneRGBA(src image.Image) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

func scaleRGBA(src *image.RGBA, w, h int) *image.RGBA {
	if src == nil {
		return image.NewRGBA(image.Rect(0, 0, w, h))
	}
	if src.Bounds().Dx() == w && src.Bounds().Dy() == h {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}
