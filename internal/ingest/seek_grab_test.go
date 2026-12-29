package ingest

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeekLevelProgressResumesAndCountsParallelCells(t *testing.T) {
	ctx := withIngestProgress(context.Background())
	setIngestStep(ctx, "seek", 0)
	lvl := withSeekLevelProgress(ctx, 1, 3)
	advanceSeekLevel(lvl, 100, 400)
	if got := progressState(ctx).percent; math.Abs(got-125.0/3) > 0.001 {
		t.Fatalf("checkpoint progress = %v", got)
	}
	if err := parallelDo(lvl, 8, 100, func(c context.Context, _ int) error {
		advanceSeekLevel(c, 1, 400)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := progressState(ctx).percent; got != 50 {
		t.Fatalf("concurrent progress = %v", got)
	}
	lvl = withSeekLevelProgress(ctx, 2, 3)
	advanceSeekLevel(lvl, 400, 400)
	if got := progressState(ctx).percent; got < 99 || got >= 100 {
		t.Fatalf("progress before publication = %v", got)
	}
}

func TestSeekCueAndSheetCounts(t *testing.T) {
	if got, sheets := seekCueCount(30, 30), seekSheetCount(seekCueCount(30, 30), 120); got != 1 || sheets != 1 {
		t.Fatalf("30s coarse = %d cues / %d sheets, want 1 / 1", got, sheets)
	}
	cues := seekCueCount(3601, 30)
	sheets := seekSheetCount(cues, 12*10)
	if cues != 121 || sheets != 2 {
		t.Fatalf("3601s coarse = %d cues / %d sheets, want 121 / 2", cues, sheets)
	}
	cues = seekCueCount(29148.6, 30)
	sheets = seekSheetCount(cues, 12*10)
	if cues != 972 || sheets != 9 {
		t.Fatalf("29148.6s coarse = %d cues / %d sheets, want 972 / 9", cues, sheets)
	}
	cues = seekCueCount(29148.6, 10)
	sheets = seekSheetCount(cues, 10*10)
	if cues != 2915 || sheets != 30 {
		t.Fatalf("29148.6s medium = %d cues / %d sheets, want 2915 / 30", cues, sheets)
	}
	cues = seekCueCount(29148.6, 1)
	sheets = seekSheetCount(cues, 10*10)
	if cues != 29149 || sheets != 292 {
		t.Fatalf("29148.6s fine = %d cues / %d sheets, want 29149 / 292", cues, sheets)
	}
}

func TestSeekStrategy(t *testing.T) {
	if seekStrategy(30, 4.2) != "seek" || seekStrategy(10, 4.2) != "seek" {
		t.Fatal("intervals wider than the GOP should seek")
	}
	if seekStrategy(1, 4.2) != "linear" || seekStrategy(30, 0) != "linear" || seekStrategy(10, -1) != "linear" {
		t.Fatal("dense intervals and a failed probe should take one linear pass")
	}
}

func TestSeekKeyframeGapIgnoresNonKeyPackets(t *testing.T) {
	packets := "0.007000,K__\n0.040000,___\n0.074000,___\nN/A,K__\nNaN,K__\n6.947000,K__\n"
	gap := seekKeyframeGap(packets)
	if math.Abs(gap-6.94) > 0.000001 {
		t.Fatalf("keyframe gap = %g, want 6.94 seconds", gap)
	}
	if got := seekStrategy(1, gap); got != "linear" {
		t.Fatalf("1-second previews with a %g-second GOP use %q, want linear", gap, got)
	}
	if gap := seekKeyframeGap("0.007000,K__\r\n0.040000,___\r\n"); gap != 0 {
		t.Fatalf("single keyframe gap = %g, want unknown", gap)
	}
}

func TestSeekGrabArgsSeekBeforeDecode(t *testing.T) {
	lvl := seekBaseLevels[0]
	args := seekGrabArgs("video.mp4", lvl, 7200, "frame.rgb")
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "fps=") || strings.Contains(joined, "cuda") {
		t.Fatalf("grab args decode too much or use a GPU: %s", joined)
	}
	ss := indexOf(args, "-ss")
	in := indexOf(args, "-i")
	if ss < 0 || in < 0 || ss > in {
		t.Fatalf("-ss must come before -i: %v", args)
	}
	if args[ss+1] != "7200.000" {
		t.Fatalf("-ss = %s, want 7200.000", args[ss+1])
	}
	for _, flag := range []string{"-hwaccel", "-accurate_seek", "-frames:v"} {
		if indexOf(args, flag) < 0 {
			t.Fatalf("missing %s in %v", flag, args)
		}
	}
	if args[indexOf(args, "-hwaccel")+1] != "none" {
		t.Fatal("grab must stay on the CPU")
	}
	if !strings.Contains(joined, "scale=96:54:force_original_aspect_ratio=increase,crop=96:54") {
		t.Fatalf("grab does not scale the full frame: %s", joined)
	}
	if args[len(args)-1] != "frame.rgb" || !strings.Contains(joined, "rawvideo") {
		t.Fatalf("grab should write one raw frame: %v", args)
	}
}

func TestLinearSheetArgsOneChunk(t *testing.T) {
	lvl := seekBaseLevels[2]
	args := linearSheetArgs("video.mp4", lvl, 200, 100, "seek-002.jpg.partial")
	joined := strings.Join(args, " ")
	ss := indexOf(args, "-ss")
	in := indexOf(args, "-i")
	if ss < 0 || in < 0 || ss > in || args[ss+1] != "200.000" {
		t.Fatalf("linear chunk seek = %v", args)
	}
	if args[indexOf(args, "-threads")+1] != "4" || !strings.Contains(joined, "fps=1/1") || !strings.Contains(joined, "tile=10x10") {
		t.Fatalf("linear chunk args = %s", joined)
	}
	if !strings.Contains(joined, "-q:v 4") || !strings.Contains(joined, "-frames:v 1") || strings.Contains(joined, "cuda") {
		t.Fatalf("linear chunk quality or device = %s", joined)
	}
	if args[indexOf(args, "-hwaccel")+1] != "none" {
		t.Fatal("linear pass must stay on the CPU")
	}
}

func TestCheckpointPrefixDropsTornAndHole(t *testing.T) {
	dir := t.TempDir()
	writeMinimalJPEG(t, filepath.Join(dir, "seek-000.jpg"))
	writeMinimalJPEG(t, filepath.Join(dir, "seek-001.jpg"))
	if err := os.WriteFile(filepath.Join(dir, "seek-002.jpg"), []byte{0xFF, 0xD8, 0x00, 0x00}, 0644); err != nil {
		t.Fatal(err)
	}
	writeMinimalJPEG(t, filepath.Join(dir, "seek-003.jpg"))
	prefix, err := trimSeekCheckpoint(dir)
	if err != nil {
		t.Fatal(err)
	}
	if prefix != 2 {
		t.Fatalf("prefix = %d, want 2", prefix)
	}
	for _, name := range []string{"seek-002.jpg", "seek-003.jpg"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s still present: %v", name, err)
		}
	}
	if !completeJPEG(filepath.Join(dir, "seek-000.jpg")) || !completeJPEG(filepath.Join(dir, "seek-001.jpg")) {
		t.Fatal("closed sheets were removed")
	}
}

func TestAssembleRawTileKeepsCueOrder(t *testing.T) {
	dir := t.TempDir()
	const w, h = 2, 2
	frameBytes := w * h * 3
	red := bytesOf(frameBytes, 0xFF, 0x00, 0x00)
	blue := bytesOf(frameBytes, 0x00, 0x00, 0xFF)
	redPath := filepath.Join(dir, "red.rgb")
	bluePath := filepath.Join(dir, "blue.rgb")
	if err := os.WriteFile(redPath, red, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bluePath, blue, 0644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "sheet.raw")
	paths := []string{redPath, "", "", bluePath}
	if err := writePaddedRawSheet(paths, w, h, 2, 2, dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != frameBytes*4 {
		t.Fatalf("raw sheet length = %d", len(got))
	}
	if string(got[:frameBytes]) != string(red) || string(got[3*frameBytes:]) != string(blue) {
		t.Fatal("frames were not kept in tile order")
	}
	for _, b := range got[frameBytes : 2*frameBytes] {
		if b != 0 {
			t.Fatal("missing cell was not black")
		}
	}
	sheet, x, y := seekCellOrigin(3, 2, 2, w, h)
	if sheet != 0 || x != w || y != h {
		t.Fatalf("cue 3 cell = sheet %d x %d y %d", sheet, x, y)
	}
}

func TestResumeSkipsFinishedSheets(t *testing.T) {
	dir := t.TempDir()
	lvl := seekLevelSpec{
		Name: "coarse", IntervalSeconds: 30,
		ThumbWidth: 2, ThumbHeight: 2, Cols: 2, Rows: 1,
	}
	writeMinimalJPEG(t, filepath.Join(dir, "seek-000.jpg"))
	writeMinimalJPEG(t, filepath.Join(dir, "seek-001.jpg"))
	grabs := 0
	run := func(_ context.Context, args []string) error {
		dest := args[len(args)-1]
		if strings.HasSuffix(dest, ".rgb") {
			grabs++
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "fps=") {
				t.Errorf("resumed grab used fps: %s", joined)
			}
			ss := args[indexOf(args, "-ss")+1]
			switch ss {
			case "0.000", "30.000", "60.000", "90.000":
				t.Errorf("grabbed a finished cue at %s", ss)
			case "120.000":
			default:
				t.Errorf("unexpected grab time %s", ss)
			}
			return os.WriteFile(dest, make([]byte, 2*2*3), 0644)
		}
		if strings.HasSuffix(dest, ".part.jpg") {
			return os.WriteFile(dest, []byte{0xFF, 0xD8, 0x00, 0xFF, 0xD9}, 0644)
		}
		t.Errorf("unexpected ffmpeg output %s", dest)
		return nil
	}
	if err := generateSeekSheets(context.Background(), "video.mp4", dir, lvl, 150, 4.2, run); err != nil {
		t.Fatal(err)
	}
	if grabs != 1 {
		t.Fatalf("grabs = %d, want 1", grabs)
	}
	if !completeJPEG(filepath.Join(dir, "seek-002.jpg")) {
		t.Fatal("resume did not write the next sheet")
	}
}

func indexOf(args []string, flag string) int {
	for i, arg := range args {
		if arg == flag {
			return i
		}
	}
	return -1
}

func writeMinimalJPEG(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte{0xFF, 0xD8, 0x00, 0xFF, 0xD9}, 0644); err != nil {
		t.Fatal(err)
	}
}

func bytesOf(n int, r, g, b byte) []byte {
	out := make([]byte, n)
	for i := 0; i+2 < len(out); i += 3 {
		out[i], out[i+1], out[i+2] = r, g, b
	}
	return out
}
