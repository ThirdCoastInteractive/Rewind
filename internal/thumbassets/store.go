// Package thumbassets stores built-in and uploaded thumbnail images.
//
// Built-in stickers, arrows, bursts, and textures are checked in under packs
// and embedded in this package. Each built-in uses its kind as the pack name.
// An empty pack means that kind, so Open("texture", "", "paper") and
// Open("texture", "texture", "paper") both return the paper texture. Logo has
// no built-in pack; uploads may use it. Fonts stay in pkg/typefaces.
//
// Open checks a built-in before the upload directory, so an upload cannot hide
// a built-in key. SaveUpload writes under THUMBNAIL_ASSET_DIR, or under
// rewind-thumbnail-assets in the system temp directory when that variable is
// unset. It does not write into the module tree.
package thumbassets

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed packs
var packFS embed.FS

const (
	// MaxUploadBytes is the largest PNG or JPEG SaveUpload accepts.
	MaxUploadBytes = 2 << 20

	assetDirEnv  = "THUMBNAIL_ASSET_DIR"
	assetDirName = "rewind-thumbnail-assets"
	formatPNG    = "png"
	formatJPEG   = "jpeg"
)

// ErrRejected is returned when SaveUpload refuses a name or a file.
var ErrRejected = errors.New("thumbnail asset rejected")

// Item is one built-in or uploaded thumbnail asset.
// Path is the embedded packs path for a built-in and the filesystem path for an upload.
type Item struct {
	Kind string
	Pack string
	Key  string
	Path string
}

// Open returns the image for a built-in or uploaded asset.
// An empty pack selects the kind. Built-ins are read before the upload directory.
func Open(kind, pack, key string) (image.Image, error) {
	if err := validateName(kind, pack, key); err != nil {
		return nil, err
	}
	img, err := openBuiltin(kind, pack, key)
	if err == nil {
		return img, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	img, err = openUpload(kind, pack, key)
	if err == nil {
		return img, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		stored := canonicalPack(kind, pack)
		return nil, fmt.Errorf("thumbnail asset %s/%s/%s: %w", kind, stored, key, os.ErrNotExist)
	}
	return nil, err
}

// SaveUpload stores a PNG or JPEG and returns the path written.
// kind, pack, and key must not contain a slash, backslash, or "..".
// An empty key is rejected. An empty pack is stored as the kind.
// The file must be a PNG or JPEG of at most 2 MiB. Bytes are decoded before
// they are written. The write goes to a temp file in the destination directory
// and is renamed into place.
func SaveUpload(kind, pack, key string, data []byte, mime string) (string, error) {
	if err := validateName(kind, pack, key); err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", fmt.Errorf("%w: empty file", ErrRejected)
	}
	if len(data) > MaxUploadBytes {
		return "", fmt.Errorf("%w: file exceeds 2MiB", ErrRejected)
	}
	format, err := sniff(data, mime)
	if err != nil {
		return "", err
	}
	return writeUpload(kind, canonicalPack(kind, pack), key, format, data)
}

// List returns built-in assets and uploads in the asset directory.
func List() []Item {
	items := append(listBuiltins(), listUploads()...)
	sort.Slice(items, func(i, j int) bool {
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		if items[i].Pack != items[j].Pack {
			return items[i].Pack < items[j].Pack
		}
		if items[i].Key != items[j].Key {
			return items[i].Key < items[j].Key
		}
		return items[i].Path < items[j].Path
	})
	return items
}

func canonicalPack(kind, pack string) string {
	if pack == "" {
		return kind
	}
	return pack
}

func assetDir() string {
	if d := strings.TrimSpace(os.Getenv(assetDirEnv)); d != "" {
		return d
	}
	return filepath.Join(os.TempDir(), assetDirName)
}

func uploadRoot() (string, error) {
	return filepath.Abs(assetDir())
}

func validateName(kind, pack, key string) error {
	if err := validatePart(kind, false); err != nil {
		return err
	}
	if err := validatePart(pack, true); err != nil {
		return err
	}
	if key == "" {
		return fmt.Errorf("%w: empty key", ErrRejected)
	}
	return validatePart(key, false)
}

func validatePart(s string, emptyOK bool) error {
	if s == "" {
		if emptyOK {
			return nil
		}
		return fmt.Errorf("%w: empty name", ErrRejected)
	}
	if strings.Contains(s, "..") || strings.Contains(s, "/") || strings.Contains(s, `\`) {
		return fmt.Errorf("%w: name contains a path separator", ErrRejected)
	}
	return nil
}

func openBuiltin(kind, pack, key string) (image.Image, error) {
	if canonicalPack(kind, pack) != kind {
		return nil, fs.ErrNotExist
	}
	f, err := packFS.Open("packs/" + kind + "/" + key + extPNG)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	return img, nil
}

func openUpload(kind, pack, key string) (image.Image, error) {
	root, err := uploadRoot()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, kind, canonicalPack(kind, pack))
	var last error = os.ErrNotExist
	for _, ext := range []string{extPNG, extJPG, extJPEG} {
		path := filepath.Join(dir, key+ext)
		if err := contained(root, path); err != nil {
			return nil, err
		}
		img, err := openImageFile(path)
		if err == nil {
			return img, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		last = err
	}
	return nil, last
}

func openImageFile(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(MaxUploadBytes)+1))
	if err != nil {
		return nil, err
	}
	img, _, err := decodeBytes(data)
	if err != nil {
		return nil, err
	}
	return img, nil
}

func listBuiltins() []Item {
	var items []Item
	walkErr := fs.WalkDir(packFS, "packs", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(path), extPNG) {
			return nil
		}
		parts := strings.Split(path, "/")
		if len(parts) != 3 {
			return nil
		}
		items = append(items, Item{
			Kind: parts[1],
			Pack: parts[1],
			Key:  strings.TrimSuffix(parts[2], extPNG),
			Path: path,
		})
		return nil
	})
	if walkErr != nil {
		return nil
	}
	return items
}

func listUploads() []Item {
	root, err := uploadRoot()
	if err != nil {
		return nil
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil
	}
	var items []Item
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		ext := filepath.Ext(path)
		if !isImageExt(ext) {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		parts := strings.Split(rel, string(os.PathSeparator))
		if len(parts) != 3 {
			return nil
		}
		items = append(items, Item{
			Kind: parts[0],
			Pack: parts[1],
			Key:  strings.TrimSuffix(parts[2], ext),
			Path: path,
		})
		return nil
	})
	if walkErr != nil {
		return nil
	}
	return items
}

func isImageExt(ext string) bool {
	switch strings.ToLower(ext) {
	case extPNG, extJPG, extJPEG:
		return true
	default:
		return false
	}
}

func sniff(data []byte, mime string) (string, error) {
	img, format, err := decodeBytes(data)
	if err != nil {
		return "", err
	}
	if img.Bounds().Empty() {
		return "", fmt.Errorf("%w: empty image", ErrRejected)
	}
	if !mimeMatches(mime, format) {
		return "", fmt.Errorf("%w: content type does not match image", ErrRejected)
	}
	return format, nil
}

func decodeBytes(data []byte) (image.Image, string, error) {
	if img, err := png.Decode(bytes.NewReader(data)); err == nil {
		return img, formatPNG, nil
	}
	if img, err := jpeg.Decode(bytes.NewReader(data)); err == nil {
		return img, formatJPEG, nil
	}
	return nil, "", fmt.Errorf("%w: not a png or jpeg", ErrRejected)
}

func mimeMatches(mime, format string) bool {
	value := strings.ToLower(strings.TrimSpace(mime))
	if i := strings.Index(value, ";"); i >= 0 {
		value = strings.TrimSpace(value[:i])
	}
	switch value {
	case "", "application/octet-stream", "binary/octet-stream":
		return true
	case "image/png":
		return format == formatPNG
	case "image/jpeg", "image/jpg", "image/pjpeg":
		return format == formatJPEG
	default:
		return false
	}
}

func writeUpload(kind, pack, key, format string, data []byte) (string, error) {
	root, err := uploadRoot()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, kind, pack)
	if err := contained(root, dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	ext := extPNG
	if format == formatJPEG {
		ext = extJPG
	}
	dst := filepath.Join(dir, key+ext)
	if err := contained(root, dst); err != nil {
		return "", err
	}
	if err := writeAtomic(dir, dst, data); err != nil {
		return "", err
	}
	if err := removeOtherExts(dir, key, ext); err != nil {
		return "", err
	}
	return dst, nil
}

func writeAtomic(dir, dst string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if ok {
			return
		}
		removeTemp(tmpName)
	}()
	if err := writeSynced(tmp, data); err != nil {
		return err
	}
	if err := replaceFile(tmpName, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

func writeSynced(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		return closeWith(f, err)
	}
	if err := f.Sync(); err != nil {
		return closeWith(f, err)
	}
	return f.Close()
}

func closeWith(f *os.File, err error) error {
	closeErr := f.Close()
	if closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return err
}

func replaceFile(src, dst string) error {
	err := os.Rename(src, dst)
	if err == nil {
		return nil
	}
	removeErr := os.Remove(dst)
	if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		return err
	}
	return os.Rename(src, dst)
}

func removeOtherExts(dir, key, keep string) error {
	for _, ext := range []string{extPNG, extJPG, extJPEG} {
		if ext == keep {
			continue
		}
		err := os.Remove(filepath.Join(dir, key+ext))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func removeTemp(name string) {
	err := os.Remove(name)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return
	}
}

func contained(root, path string) error {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return err
	}
	dotdot := ".." + string(os.PathSeparator)
	if rel == ".." || strings.HasPrefix(rel, dotdot) {
		return fmt.Errorf("%w: path escapes asset directory", ErrRejected)
	}
	return nil
}
