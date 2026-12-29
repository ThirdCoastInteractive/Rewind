package vision

import (
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/frames"
)

func TestPlanFaceSamples(t *testing.T) {
	t.Parallel()
	t.Run("held shot", func(t *testing.T) {
		sigs, times := sigRun(25, fillSig(12), nil)
		shots, actions := PlanFaceSamples(0, 25, 5, sigs, times, nil)
		assertActions(t, actions, 5)
		want := []SampleAction{
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionCopy, Source: 0},
			{Kind: ActionCopy, Source: 0},
			{Kind: ActionCopy, Source: 0},
			{Kind: ActionCopy, Source: 0},
		}
		assertSame(t, actions, want)
		if len(shots) != 1 || shots[0].Start != 0 || shots[0].End != 25 || shots[0].Setup != 0 {
			t.Fatalf("shots %+v", shots)
		}
	})
	t.Run("hard cut", func(t *testing.T) {
		sigs, times := sigRun(20, fillSig(0), map[int]BlockSig{5: fillSig(18), 6: fillSig(18), 7: fillSig(18), 8: fillSig(18), 9: fillSig(18), 10: fillSig(18), 11: fillSig(18), 12: fillSig(18), 13: fillSig(18), 14: fillSig(18), 15: fillSig(18), 16: fillSig(18), 17: fillSig(18), 18: fillSig(18), 19: fillSig(18)})
		_, actions := PlanFaceSamples(0, 20, 5, sigs, times, nil)
		assertActions(t, actions, 4)
		assertSame(t, actions, []SampleAction{
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionCopy, Source: 1},
			{Kind: ActionCopy, Source: 1},
		})
	})
	t.Run("cut back", func(t *testing.T) {
		at := map[int]BlockSig{}
		for i := 5; i < 10; i++ {
			at[i] = fillSig(40)
		}
		sigs, times := sigRun(20, fillSig(0), at)
		shots, actions := PlanFaceSamples(0, 20, 5, sigs, times, nil)
		assertActions(t, actions, 4)
		assertSame(t, actions, []SampleAction{
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionCopy, Source: 0},
			{Kind: ActionCopy, Source: 0},
		})
		if len(shots) != 3 || shots[0].Setup != 0 || shots[1].Setup != 1 || shots[2].Setup != 0 {
			t.Fatalf("shots %+v", shots)
		}
	})
	t.Run("seat change", func(t *testing.T) {
		changed := fillSig(20)
		changed[24] = 20 + 48
		at := map[int]BlockSig{}
		for i := 10; i < 20; i++ {
			at[i] = changed
		}
		sigs, times := sigRun(20, fillSig(20), at)
		_, actions := PlanFaceSamples(0, 20, 5, sigs, times, nil)
		assertActions(t, actions, 4)
		assertSame(t, actions, []SampleAction{
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionCopy, Source: 0},
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionCopy, Source: 2},
		})
	})
	t.Run("block under cut copies", func(t *testing.T) {
		changed := fillSig(20)
		changed[24] = 20 + 47
		at := map[int]BlockSig{}
		for i := 10; i < 20; i++ {
			at[i] = changed
		}
		sigs, times := sigRun(20, fillSig(20), at)
		_, actions := PlanFaceSamples(0, 20, 5, sigs, times, nil)
		assertSame(t, actions, []SampleAction{
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionCopy, Source: 0},
			{Kind: ActionCopy, Source: 0},
			{Kind: ActionCopy, Source: 0},
		})
	})
	t.Run("upper half motion", func(t *testing.T) {
		step := paintSig(fillSig(40), 0, 16, 46)
		more := paintSig(fillSig(40), 0, 16, 50)
		at := map[int]BlockSig{}
		for i := 5; i < 10; i++ {
			at[i] = step
		}
		for i := 10; i < 20; i++ {
			at[i] = more
		}
		sigs, times := sigRun(20, fillSig(40), at)
		shots, actions := PlanFaceSamples(0, 20, 5, sigs, times, nil)
		assertActions(t, actions, 4)
		assertSame(t, actions, []SampleAction{
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionCopy, Source: 0},
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionCopy, Source: 2},
		})
		if len(shots) != 1 || shots[0].Setup != 0 {
			t.Fatalf("shots %+v", shots)
		}
	})
	t.Run("upper noise copies", func(t *testing.T) {
		noisy := paintSig(fillSig(40), 0, 16, 49)
		at := map[int]BlockSig{}
		for i := 10; i < 20; i++ {
			at[i] = noisy
		}
		sigs, times := sigRun(20, fillSig(40), at)
		_, actions := PlanFaceSamples(0, 20, 5, sigs, times, nil)
		assertSame(t, actions, []SampleAction{
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionCopy, Source: 0},
			{Kind: ActionCopy, Source: 0},
			{Kind: ActionCopy, Source: 0},
		})
	})
	t.Run("skip zone", func(t *testing.T) {
		sigs, times := sigRun(25, fillSig(8), nil)
		zones := []deadzone.Span{{Start: 10, End: 20}}
		_, actions := PlanFaceSamples(0, 25, 5, sigs, times, zones)
		assertActions(t, actions, 5)
		assertSame(t, actions, []SampleAction{
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionCopy, Source: 0},
			{Kind: ActionSkip, Source: -1},
			{Kind: ActionSkip, Source: -1},
			{Kind: ActionCopy, Source: 0},
		})
		for i, action := range actions {
			if action.Kind == ActionCopy && (i == 2 || i == 3 || action.Source == 2 || action.Source == 3) {
				t.Fatalf("copied into skip: %+v", actions)
			}
		}
	})
	t.Run("skip then different picture", func(t *testing.T) {
		at := map[int]BlockSig{}
		for i := 13; i < 20; i++ {
			at[i] = fillSig(90)
		}
		sigs, times := sigRun(20, fillSig(8), at)
		zones := []deadzone.Span{{Start: 5, End: 15}}
		_, actions := PlanFaceSamples(0, 20, 5, sigs, times, zones)
		assertSame(t, actions, []SampleAction{
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionSkip, Source: -1},
			{Kind: ActionSkip, Source: -1},
			{Kind: ActionDetect, Source: -1},
		})
	})
	t.Run("skip at start", func(t *testing.T) {
		sigs, times := sigRun(15, fillSig(4), nil)
		zones := []deadzone.Span{{Start: 0, End: 5}}
		_, actions := PlanFaceSamples(0, 15, 5, sigs, times, zones)
		assertSame(t, actions, []SampleAction{
			{Kind: ActionSkip, Source: -1},
			{Kind: ActionDetect, Source: -1},
			{Kind: ActionCopy, Source: 1},
		})
	})
}

func TestShotBlockSignature(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 320, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 320; x++ {
			c := color.RGBA{A: 255}
			if x >= 160 {
				c = color.RGBA{R: 255, G: 255, B: 255, A: 255}
			} else if y < 45 {
				c = color.RGBA{R: 10, G: 10, B: 10, A: 255}
			}
			img.Set(x, y, c)
		}
	}
	left, err := blockSignature(img, image.Rect(0, 0, 160, 90))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 16; i++ {
		if left[i] != 10 {
			t.Fatalf("upper block %d = %d", i, left[i])
		}
	}
	for i := 16; i < 32; i++ {
		if left[i] != 0 {
			t.Fatalf("lower block %d = %d", i, left[i])
		}
	}
	right, err := blockSignature(img, image.Rect(160, 0, 320, 90))
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range right {
		if v != 255 {
			t.Fatalf("block %d = %d", i, v)
		}
	}
	ycb := image.NewYCbCr(image.Rect(0, 0, 160, 90), image.YCbCrSubsampleRatio420)
	for i := range ycb.Y {
		ycb.Y[i] = 200
	}
	got, err := blockSignature(ycb, ycb.Bounds())
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range got {
		if v != 200 {
			t.Fatalf("ycbcr block %d = %d", i, v)
		}
	}
}

func TestFineSheetSkipsShotPlan(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	actions, ok, err := shotActions(frames.Asset{Directory: dir, Duration: 30}, 0, 30, 5, nil)
	if err != nil || ok || actions != nil {
		t.Fatalf("missing sheet ok=%v err=%v actions=%v", ok, err, actions)
	}
	writeFineJPEG(t, dir, 1)
	actions, ok, err = shotActions(frames.Asset{Directory: dir, Duration: 100}, 0, 100, 5, nil)
	if err != nil || ok || actions != nil {
		t.Fatalf("short sheet ok=%v err=%v actions=%v", ok, err, actions)
	}
	actions, ok, err = shotActions(frames.Asset{Directory: dir, Duration: 100}, 0, 100, 5, nil)
	if err != nil || ok || actions != nil {
		t.Fatalf("cached short sheet ok=%v err=%v actions=%v", ok, err, actions)
	}
}

func TestFineSheetPlansFromCells(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFineJPEG(t, dir, 1)
	asset := frames.Asset{Directory: dir, Duration: 1}
	actions, ok, err := shotActions(asset, 0, 1, 5, nil)
	if err != nil || !ok || len(actions) != 1 || actions[0].Kind != ActionDetect {
		t.Fatalf("ok=%v err=%v actions=%v", ok, err, actions)
	}
	again, ok, err := shotActions(asset, 0, 1, 5, nil)
	if err != nil || !ok || len(again) != 1 {
		t.Fatalf("cached ok=%v err=%v actions=%v", ok, err, again)
	}
}

func sigRun(n int, base BlockSig, at map[int]BlockSig) ([]BlockSig, []float64) {
	sigs := make([]BlockSig, n)
	times := make([]float64, n)
	for i := 0; i < n; i++ {
		sigs[i] = base
		if at != nil {
			if sig, ok := at[i]; ok {
				sigs[i] = sig
			}
		}
		times[i] = float64(i)
	}
	return sigs, times
}

func fillSig(v byte) BlockSig {
	var sig BlockSig
	for i := range sig {
		sig[i] = v
	}
	return sig
}

func paintSig(sig BlockSig, from, to int, v byte) BlockSig {
	for i := from; i < to && i < len(sig); i++ {
		sig[i] = v
	}
	return sig
}

func assertActions(t *testing.T, actions []SampleAction, n int) {
	t.Helper()
	if len(actions) != n {
		t.Fatalf("len %d, want %d: %+v", len(actions), n, actions)
	}
	for i, action := range actions {
		switch action.Kind {
		case ActionDetect, ActionSkip:
			if action.Source != -1 {
				t.Fatalf("index %d %+v", i, action)
			}
		case ActionCopy:
			if action.Source < 0 || action.Source >= i || actions[action.Source].Kind != ActionDetect {
				t.Fatalf("index %d copies %+v", i, action)
			}
		default:
			t.Fatalf("index %d kind %q", i, action.Kind)
		}
	}
}

func assertSame(t *testing.T, got, want []SampleAction) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %+v want %+v", got, want)
		}
	}
}

func writeFineJPEG(t *testing.T, dir string, cues int) {
	t.Helper()
	root := filepath.Join(dir, "seek")
	sheet := filepath.Join(root, "levels", "fine")
	if err := os.MkdirAll(sheet, 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 160, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 160; x++ {
			img.Set(x, y, color.RGBA{G: 80, A: 255})
		}
	}
	f, err := os.Create(filepath.Join(sheet, "seek-000.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if err = jpeg.Encode(f, img, &jpeg.Options{Quality: 90}); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	vtt := "WEBVTT\n\n"
	for i := 0; i < cues; i++ {
		vtt += vttCue(float64(i), float64(i+1))
	}
	if err = os.WriteFile(filepath.Join(sheet, "seek.vtt"), []byte(vtt), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"format":"rewind-seek-v1","levels":[{"name":"fine","interval_seconds":1,"thumb_width":160,"thumb_height":90,"vtt_path":"levels/fine/seek.vtt"}]}`
	if err = os.WriteFile(filepath.Join(root, "seek.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
}

func vttCue(start, end float64) string {
	return clock(start) + " --> " + clock(end) + "\nseek-000.jpg#xywh=0,0,160,90\n\n"
}

func clock(seconds float64) string {
	whole := int(seconds)
	h := whole / 3600
	m := (whole % 3600) / 60
	s := seconds - float64(h*3600+m*60)
	return sprintfClock(h, m, s)
}

func sprintfClock(h, m int, s float64) string {
	return fmt.Sprintf("%02d:%02d:%06.3f", h, m, s)
}
