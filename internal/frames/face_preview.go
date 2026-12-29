package frames

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// StoreFacePreview writes one bounded crop beside its source video for the web process to serve.
func StoreFacePreview(asset Asset, fingerprint, setID string, sampleIndex, faceIndex int32, boxJSON []byte, width, height int, jpegBytes []byte) error {
	path, err := facePreviewPath(asset, fingerprint, setID, sampleIndex, faceIndex)
	if err != nil {
		return err
	}
	var box map[string]float64
	if err = json.Unmarshal(boxJSON, &box); err != nil || width <= 0 || height <= 0 {
		return fmt.Errorf("invalid face preview geometry")
	}
	x1, ok1 := box["x1"]
	y1, ok2 := box["y1"]
	x2, ok3 := box["x2"]
	y2, ok4 := box["y2"]
	if !ok1 || !ok2 || !ok3 || !ok4 || x1 < 0 || y1 < 0 || x2 <= x1 || y2 <= y1 || x2 > float64(width) || y2 > float64(height) {
		return fmt.Errorf("invalid face preview box")
	}
	crop, err := CropJPEG(jpegBytes, x1/float64(width), y1/float64(height), (x2-x1)/float64(width), (y2-y1)/float64(height))
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".face-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err = tmp.Chmod(0600); err == nil {
		_, err = tmp.Write(crop)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmpName, path); err != nil {
		if _, statErr := os.Stat(path); statErr == nil {
			return nil
		}
	}
	return err
}

// ReadFacePreview returns a prepared crop without opening or decoding source media.
func ReadFacePreview(asset Asset, fingerprint, setID string, sampleIndex, faceIndex int32) ([]byte, error) {
	path, err := facePreviewPath(asset, fingerprint, setID, sampleIndex, faceIndex)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// HasFacePreview reports whether a prepared crop is already stored for this detection.
func HasFacePreview(asset Asset, fingerprint, setID string, sampleIndex, faceIndex int32) bool {
	path, err := facePreviewPath(asset, fingerprint, setID, sampleIndex, faceIndex)
	if err != nil {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func facePreviewPath(asset Asset, fingerprint, setID string, sampleIndex, faceIndex int32) (string, error) {
	if strings.TrimSpace(asset.Directory) == "" || len(fingerprint) != 24 || sampleIndex < 0 || faceIndex < 0 {
		return "", fmt.Errorf("invalid face preview key")
	}
	if _, err := uuid.Parse(setID); err != nil {
		return "", fmt.Errorf("invalid face index set id")
	}
	return filepath.Join(asset.Directory, ".rewind-face-previews", fingerprint, fmt.Sprintf("%s-%d-%d.jpg", setID, sampleIndex, faceIndex)), nil
}
