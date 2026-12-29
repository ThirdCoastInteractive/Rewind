package frames

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestFineCellsCoverage(t *testing.T) {
	t.Parallel()
	missing := t.TempDir()
	cells, complete, err := LoadFineCells(Asset{Directory: missing, Duration: 10})
	if err != nil || complete || cells != nil {
		t.Fatalf("missing sheet cells=%d complete=%v err=%v", len(cells), complete, err)
	}

	coarse := t.TempDir()
	writeLevel(t, coarse, "coarse", 30, 96, 54, [][2]float64{{0, 30}})
	if _, complete, err = LoadFineCells(Asset{Directory: coarse, Duration: 30}); err != nil || complete {
		t.Fatalf("coarse complete=%v err=%v", complete, err)
	}

	medium := t.TempDir()
	writeLevel(t, medium, "medium", 10, 160, 90, [][2]float64{{0, 1}, {1, 2}, {2, 3}})
	if _, complete, err = LoadFineCells(Asset{Directory: medium, Duration: 3}); err != nil || complete {
		t.Fatalf("medium complete=%v err=%v", complete, err)
	}

	namedWrong := t.TempDir()
	writeLevel(t, namedWrong, "fine", 10, 160, 90, [][2]float64{{0, 1}, {1, 2}, {2, 3}})
	if _, complete, err = LoadFineCells(Asset{Directory: namedWrong, Duration: 3}); err != nil || complete {
		t.Fatalf("fine interval 10 complete=%v err=%v", complete, err)
	}

	short := t.TempDir()
	writeLevel(t, short, "fine", 1, 160, 90, [][2]float64{{0, 1}})
	cells, complete, err = LoadFineCells(Asset{Directory: short, Duration: 10})
	if err != nil || complete || len(cells) != 1 {
		t.Fatalf("short cells=%d complete=%v err=%v", len(cells), complete, err)
	}

	late := t.TempDir()
	writeLevel(t, late, "fine", 1, 160, 90, [][2]float64{{2, 3}, {3, 4}})
	if _, complete, err = LoadFineCells(Asset{Directory: late, Duration: 4}); err != nil || complete {
		t.Fatalf("late start complete=%v err=%v", complete, err)
	}

	hole := t.TempDir()
	writeLevel(t, hole, "fine", 1, 160, 90, [][2]float64{{0, 1}, {2.6, 4}})
	if _, complete, err = LoadFineCells(Asset{Directory: hole, Duration: 4}); err != nil || complete {
		t.Fatalf("hole complete=%v err=%v", complete, err)
	}

	exact := t.TempDir()
	writeLevel(t, exact, "fine", 1, 160, 90, [][2]float64{{0, 1}, {2.5, 4}})
	if _, complete, err = LoadFineCells(Asset{Directory: exact, Duration: 4}); err != nil || !complete {
		t.Fatalf("1.5s hole complete=%v err=%v", complete, err)
	}

	reach := t.TempDir()
	cues := make([][2]float64, 8)
	for i := range cues {
		cues[i] = [2]float64{float64(i), float64(i + 1)}
	}
	writeLevel(t, reach, "fine", 1, 160, 90, cues)
	if _, complete, err = LoadFineCells(Asset{Directory: reach, Duration: 10}); err != nil || complete {
		t.Fatalf("stops before duration-1.5s complete=%v err=%v", complete, err)
	}
	cues = append(cues, [2]float64{8, 9})
	writeLevel(t, reach, "fine", 1, 160, 90, cues)
	cells, complete, err = LoadFineCells(Asset{Directory: reach, Duration: 10})
	if err != nil || !complete || len(cells) != 9 {
		t.Fatalf("reaches duration-1.5s cells=%d complete=%v err=%v", len(cells), complete, err)
	}

	escaped := t.TempDir()
	root := filepath.Join(escaped, "seek")
	if err = os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"format":"rewind-seek-v1","levels":[{"name":"fine","interval_seconds":1,"thumb_width":160,"thumb_height":90,"vtt_path":"../out.vtt"}]}`
	if err = os.WriteFile(filepath.Join(root, "seek.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = LoadFineCells(Asset{Directory: escaped, Duration: 1}); err == nil {
		t.Fatal("accepted a seek path that leaves the sheet directory")
	}
}

func writeLevel(t *testing.T, dir, name string, interval float64, w, h int, cues [][2]float64) {
	t.Helper()
	root := filepath.Join(dir, "seek")
	sheet := filepath.Join(root, "levels", name)
	if err := os.MkdirAll(sheet, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sheet, "seek-000.jpg"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := "WEBVTT\n\n"
	for _, cue := range cues {
		body += fmt.Sprintf("%s --> %s\nseek-000.jpg#xywh=0,0,%d,%d\n\n", vttClock(cue[0]), vttClock(cue[1]), w, h)
	}
	if err := os.WriteFile(filepath.Join(sheet, "seek.vtt"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"format":"rewind-seek-v1","levels":[{"name":%q,"interval_seconds":%v,"thumb_width":%d,"thumb_height":%d,"vtt_path":"levels/%s/seek.vtt"}]}`, name, interval, w, h, name)
	if err := os.WriteFile(filepath.Join(root, "seek.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
}

func vttClock(seconds float64) string {
	whole := int(seconds)
	h := whole / 3600
	m := (whole % 3600) / 60
	s := seconds - float64(h*3600+m*60)
	return fmt.Sprintf("%02d:%02d:%06.3f", h, m, s)
}
