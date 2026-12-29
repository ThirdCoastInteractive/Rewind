package frames

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// FineCell is one 160 by 90 tile on the fine seek sheet.
// Start and End are the VTT cue bounds in seconds.
// Path is the sprite file and Rect is the tile inside it.
type FineCell struct {
	Start float64
	End   float64
	Path  string
	Rect  image.Rectangle
}

// LoadFineCells reads the fine seek level for asset.
// complete is true only when those cues cover asset.Duration with no hole
// bigger than 1.5s and the last cue reaches duration-1.5s.
// A missing or short fine sheet returns complete false and a nil error.
func LoadFineCells(asset Asset) (cells []FineCell, complete bool, err error) {
	root := filepath.Join(asset.Directory, "seek")
	raw, readErr := os.ReadFile(filepath.Join(root, "seek.json"))
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return nil, false, nil
		}
		return nil, false, readErr
	}
	var manifest struct {
		Format string  `json:"format"`
		Levels []level `json:"levels"`
	}
	if json.Unmarshal(raw, &manifest) != nil || manifest.Format != "rewind-seek-v1" {
		return nil, false, nil
	}
	lvl, ok := fineLevel(manifest.Levels)
	if !ok || strings.TrimSpace(lvl.VTT) == "" {
		return nil, false, nil
	}
	cells, err = readFineCues(root, lvl)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	sort.Slice(cells, func(i, j int) bool {
		if cells[i].Start == cells[j].Start {
			return cells[i].End < cells[j].End
		}
		return cells[i].Start < cells[j].Start
	})
	return cells, fineComplete(cells, asset.Duration), nil
}

func fineLevel(levels []level) (level, bool) {
	for _, lvl := range levels {
		if lvl.Name != "fine" || lvl.Width != 160 || lvl.Height != 90 {
			continue
		}
		if lvl.Interval < 0.99 || lvl.Interval > 1.01 {
			continue
		}
		return lvl, true
	}
	return level{}, false
}

func readFineCues(root string, lvl level) ([]FineCell, error) {
	path, err := inside(root, lvl.VTT)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []FineCell
	scan := bufio.NewScanner(bytes.NewReader(raw))
	for scan.Scan() {
		line := scan.Text()
		if !strings.Contains(line, " --> ") {
			continue
		}
		parts := strings.Split(line, " --> ")
		start, startErr := seconds(strings.TrimSpace(parts[0]))
		if startErr != nil || len(parts) < 2 {
			return nil, nil
		}
		fields := strings.Fields(parts[1])
		if len(fields) == 0 {
			return nil, nil
		}
		end, endErr := seconds(fields[0])
		if endErr != nil || end <= start {
			return nil, nil
		}
		if !scan.Scan() {
			return nil, nil
		}
		ref := strings.Split(strings.TrimSpace(scan.Text()), "#xywh=")
		if len(ref) != 2 {
			return nil, nil
		}
		var x, y, w, h int
		if _, scanErr := fmt.Sscanf(ref[1], "%d,%d,%d,%d", &x, &y, &w, &h); scanErr != nil || x < 0 || y < 0 || w != 160 || h != 90 {
			return nil, nil
		}
		imgPath, pathErr := inside(root, filepath.Join(filepath.Dir(lvl.VTT), ref[0]))
		if pathErr != nil {
			return nil, pathErr
		}
		out = append(out, FineCell{Start: start, End: end, Path: imgPath, Rect: image.Rect(x, y, x+w, y+h)})
	}
	if scan.Err() != nil {
		return nil, nil
	}
	return out, nil
}

func fineComplete(cells []FineCell, duration float64) bool {
	if len(cells) == 0 || !(duration > 0) {
		return false
	}
	if cells[0].Start > 1.5 {
		return false
	}
	cursor := cells[0].End
	for i := 1; i < len(cells); i++ {
		if cells[i].Start > cursor+1.5 {
			return false
		}
		if cells[i].End > cursor {
			cursor = cells[i].End
		}
	}
	return cursor >= duration-1.5
}
