// Package library stores immutable plate and clipart versions.
package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/runtimecfg"
)

const (
	// SettingMaxBytes is the admin runtime setting for the library byte cap.
	// The migration does not choose a number.
	SettingMaxBytes = runtimecfg.LibraryMaxBytes
	// MaxImportBytes is the cap for one URL import.
	MaxImportBytes int64 = 8 << 20
)

var (
	// ErrCapUnset means library.max_bytes is missing or zero.
	ErrCapUnset = errors.New("library.max_bytes is not set")
	// ErrCapExceeded means the new bytes would pass the admin cap.
	ErrCapExceeded = errors.New("library byte cap exceeded")
	// ErrOpaqueBackground means the PNG margin is a checkerboard or solid white.
	ErrOpaqueBackground = errors.New("opaque_background")
	// ErrUploadPath means the body tried to name a filesystem path.
	ErrUploadPath = errors.New("upload path is not accepted")
	// ErrUploadExpired means the upload session can no longer accept bytes.
	ErrUploadExpired = errors.New("upload expired")
	// ErrUploadConflict means a second finalize hashed to a different object.
	ErrUploadConflict = errors.New("upload hash does not match the completed object")
	// ErrPrivateURL means the import target is loopback, private, or link-local.
	ErrPrivateURL = errors.New("import url is not a public address")
)

// Hash is the sha256 hex of the stored bytes.
func Hash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// RejectPathPayload rejects a JSON body that carries a path.
// PNG bytes are accepted. The upload schema has no path field.
func RejectPathPayload(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return errors.New("empty upload")
	}
	if trimmed[0] != '{' {
		return nil
	}
	if bytes.Contains(bytes.ToLower(trimmed), []byte(`"path"`)) {
		return ErrUploadPath
	}
	return errors.New("upload must be a png")
}

// FinalizeState decides a second finalize. A matching hash reuses the version.
func FinalizeState(state string, expires, now time.Time, storedHash, gotHash string) (reuse bool, err error) {
	if now.After(expires) && state != "complete" {
		return false, ErrUploadExpired
	}
	if state == "complete" {
		if storedHash != "" && storedHash == gotHash {
			return true, nil
		}
		return false, ErrUploadConflict
	}
	if state != "open" {
		return false, ErrUploadExpired
	}
	return false, nil
}

// DecodePNG decodes a PNG and reports whether any pixel is transparent.
func DecodePNG(raw []byte) (image.Image, bool, error) {
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, false, errors.New("clipart must be a png")
	}
	return img, hasAlpha(img), nil
}

func hasAlpha(img image.Image) bool {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a != 0xffff {
				return true
			}
		}
	}
	return false
}

// OpaqueBackground reports a checkerboard or solid-white margin.
// A transparent margin is not an opaque background.
func OpaqueBackground(img image.Image) bool {
	if img == nil {
		return true
	}
	b := img.Bounds()
	if b.Dx() < 4 || b.Dy() < 4 {
		return true
	}
	samples, opaque, white := 0, 0, 0
	colors := map[uint32]int{}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if x >= b.Min.X+2 && x < b.Max.X-2 && y >= b.Min.Y+2 && y < b.Max.Y-2 {
				continue
			}
			samples++
			r, g, bl, a := img.At(x, y).RGBA()
			rr, gg, bb, aa := int(r>>8), int(g>>8), int(bl>>8), int(a>>8)
			if aa > 250 {
				opaque++
			}
			if rr > 245 && gg > 245 && bb > 245 && aa > 250 {
				white++
			}
			colors[uint32(rr/16)<<16|uint32(gg/16)<<8|uint32(bb/16)]++
		}
	}
	if samples == 0 || opaque*10 < samples*9 {
		return false
	}
	if white*10 >= samples*9 {
		return true
	}
	return checkerMargin(colors, samples)
}

func checkerMargin(colors map[uint32]int, samples int) bool {
	if len(colors) != 2 {
		return false
	}
	var keys []uint32
	for key, n := range colors {
		if n*20 < samples {
			return false
		}
		keys = append(keys, key)
	}
	return grayish(keys[0]) && grayish(keys[1]) && keys[0] != keys[1]
}

func grayish(q uint32) bool {
	r, g, b := int(q>>16), int((q>>8)&0xff), int(q&0xff)
	d := r - g
	if d < 0 {
		d = -d
	}
	e := g - b
	if e < 0 {
		e = -e
	}
	return d <= 1 && e <= 1
}

// KeyGreen removes a flat green field. SDXL returns RGB, so clipart is keyed here.
func KeyGreen(src image.Image) *image.RGBA {
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := src.At(x, y).RGBA()
			rr, gg, bb, aa := uint8(r>>8), uint8(g>>8), uint8(bl>>8), uint8(a>>8)
			if gg > 170 && int(gg) > int(rr)+40 && int(gg) > int(bb)+40 {
				aa = 0
			}
			out.SetRGBA(x-b.Min.X, y-b.Min.Y, color.RGBA{R: rr, G: gg, B: bb, A: aa})
		}
	}
	return out
}

// EncodePNG returns PNG bytes.
func EncodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ValidateImportURL refuses loopback, private, link-local, and non-http URLs.
func ValidateImportURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ErrPrivateURL
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ErrPrivateURL
	}
	return checkHost(u.Hostname())
}

func checkHost(host string) error {
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "" || host == "localhost" {
		return ErrPrivateURL
	}
	if ip := net.ParseIP(host); ip != nil {
		if privateIP(ip) {
			return ErrPrivateURL
		}
		return nil
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return ErrPrivateURL
	}
	for _, ip := range ips {
		if privateIP(ip) {
			return ErrPrivateURL
		}
	}
	return nil
}

func privateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

// ImportURL fetches a public image. Redirects are checked again so a public
// name cannot rebind to a private address. There is no path parameter.
func ImportURL(ctx context.Context, raw string) ([]byte, string, error) {
	if err := ValidateImportURL(raw); err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", err
	}
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			return ValidateImportURL(req.URL.String())
		},
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("import status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxImportBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(body)) > MaxImportBytes {
		return nil, "", errors.New("import exceeds the size cap")
	}
	kind := http.DetectContentType(body)
	if kind != "image/png" && kind != "image/jpeg" {
		return nil, "", errors.New("import must be a png or jpeg")
	}
	return body, kind, nil
}
