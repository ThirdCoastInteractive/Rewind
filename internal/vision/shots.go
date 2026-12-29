package vision

import (
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/frames"
)

const (
	// shotMeanCut is the mean absolute block delta that starts a shot.
	shotMeanCut = 18
	// shotBlockCut is a single-block delta that starts a shot.
	shotBlockCut = 48
	// shotUpperMotion is the upper-half mean delta that forces another detect.
	shotUpperMotion = 10
	// shotSetupSlack is the per-block delta allowed when reusing a camera setup.
	shotSetupSlack = 12
)

// BlockSig is the mean luma of an 8 by 4 grid over a fine cell.
// Index row*8+col starts at the top left. Values are 0 through 255.
type BlockSig [32]uint8

// SampleAction is the plan for one grid index.
// Source is the detect grid index when Kind is ActionCopy, and -1 otherwise.
type SampleAction struct {
	Kind   string
	Source int
}

const (
	// ActionDetect runs the model on this grid sample.
	ActionDetect = "detect"
	// ActionCopy repeats the source sample's boxes or embedding.
	ActionCopy = "copy"
	// ActionSkip is inside a manual skip range. Nothing is stored.
	ActionSkip = "skip"
)

// Shot is one hold between visual cuts.
// Start and End are fine-cell indexes, half-open.
// Setup is the camera setup of the latest live sample, or -1 when the shot has none.
type Shot struct {
	Start int
	End   int
	Setup int
}

type setupMem struct {
	sig    BlockSig
	sample int
}

// PlanFaceSamples chooses detects, copies, and skips on the uniform sample grid.
// sigs[i] is the fine cell that starts at sigTimes[i]. sigTimes is nondecreasing.
// The returned actions has one entry per grid index from start to end.
func PlanFaceSamples(start, end, interval float64, sigs []BlockSig, sigTimes []float64, zones []deadzone.Span) ([]Shot, []SampleAction) {
	shots := segmentShots(sigs, sigTimes)
	n := gridCount(start, end, interval)
	actions := make([]SampleAction, n)
	for i := range actions {
		actions[i].Source = -1
	}
	var setups []setupMem
	var refSig BlockSig
	refSample := -1
	refShot := -1
	haveRef := false
	seen := false
	for i := 0; i < n; i++ {
		t := start + float64(i)*interval
		if deadzone.PointInside(t, zones) {
			actions[i].Kind = ActionSkip
			continue
		}
		cell := cellAt(sigTimes, t)
		sigOK := cell >= 0 && cell < len(sigs)
		var sig BlockSig
		shot := -1
		if sigOK {
			sig = sigs[cell]
			shot = shotAt(shots, cell)
		}
		if !seen {
			noteDetect(&setups, shots, actions, i, shot, sig, sigOK)
			if sigOK {
				refSig, refSample, refShot, haveRef = sig, i, shot, true
			}
			seen = true
			continue
		}
		same := haveRef && sigOK && shot >= 0 && shot == refShot && !skippedBefore(actions, i)
		if same && !upperMoved(sig, refSig) {
			actions[i].Kind = ActionCopy
			actions[i].Source = refSample
			continue
		}
		if same {
			noteMotion(&setups, shots, actions, i, shot, sig)
			refSig, refSample = sig, i
			continue
		}
		if sigOK {
			if id := matchSetup(setups, sig); id >= 0 {
				actions[i].Kind = ActionCopy
				actions[i].Source = setups[id].sample
				if shot >= 0 {
					shots[shot].Setup = id
				}
				refSig, refSample, refShot, haveRef = setups[id].sig, setups[id].sample, shot, true
				continue
			}
		}
		noteDetect(&setups, shots, actions, i, shot, sig, sigOK)
		if sigOK {
			refSig, refSample, refShot, haveRef = sig, i, shot, true
			continue
		}
		haveRef = false
	}
	return shots, actions
}

func noteDetect(setups *[]setupMem, shots []Shot, actions []SampleAction, grid, shot int, sig BlockSig, ok bool) {
	actions[grid].Kind = ActionDetect
	actions[grid].Source = -1
	if !ok || shot < 0 {
		return
	}
	shots[shot].Setup = len(*setups)
	*setups = append(*setups, setupMem{sig: sig, sample: grid})
}

func noteMotion(setups *[]setupMem, shots []Shot, actions []SampleAction, grid, shot int, sig BlockSig) {
	actions[grid].Kind = ActionDetect
	actions[grid].Source = -1
	if shot < 0 || shots[shot].Setup < 0 || shots[shot].Setup >= len(*setups) {
		noteDetect(setups, shots, actions, grid, shot, sig, true)
		return
	}
	(*setups)[shots[shot].Setup] = setupMem{sig: sig, sample: grid}
}

func segmentShots(sigs []BlockSig, times []float64) []Shot {
	if len(sigs) == 0 {
		return nil
	}
	shots := []Shot{{Start: 0, End: len(sigs), Setup: -1}}
	for i := 1; i < len(sigs); i++ {
		gap := i < len(times) && times[i]-times[i-1] > 1.5
		if !gap && !shotCut(sigs[i-1], sigs[i]) {
			continue
		}
		shots[len(shots)-1].End = i
		shots = append(shots, Shot{Start: i, End: len(sigs), Setup: -1})
	}
	return shots
}

func shotAt(shots []Shot, cell int) int {
	for i := range shots {
		if cell >= shots[i].Start && cell < shots[i].End {
			return i
		}
	}
	return -1
}

func cellAt(times []float64, t float64) int {
	i := sort.Search(len(times), func(n int) bool { return times[n] > t }) - 1
	if i < 0 || t >= times[i]+1 {
		return -1
	}
	return i
}

func gridCount(start, end, interval float64) int {
	if interval < 1 || !(end > start) || math.IsNaN(start) || math.IsNaN(end) || math.IsNaN(interval) {
		return 0
	}
	max := int(math.Ceil((end - start) / interval))
	if max < 1 {
		return 0
	}
	return len(sampleTimes(start, end, interval, 0, max))
}

func skippedBefore(actions []SampleAction, i int) bool {
	return i > 0 && actions[i-1].Kind == ActionSkip
}

func shotCut(prev, curr BlockSig) bool {
	sum, maxD := 0, 0
	for i := range prev {
		d := absInt(int(curr[i]) - int(prev[i]))
		sum += d
		if d > maxD {
			maxD = d
		}
	}
	return maxD >= shotBlockCut || sum >= len(prev)*shotMeanCut
}

func upperMoved(curr, ref BlockSig) bool {
	sum := 0
	for i := 0; i < 16; i++ {
		sum += absInt(int(curr[i]) - int(ref[i]))
	}
	return sum >= 16*shotUpperMotion
}

func matchSetup(setups []setupMem, sig BlockSig) int {
	best := -1
	bestMax, bestSum := 0, 0
	for i, setup := range setups {
		maxD, sum, ok := withinSetup(sig, setup.sig)
		if !ok {
			continue
		}
		if best == -1 || maxD < bestMax || (maxD == bestMax && sum < bestSum) || (maxD == bestMax && sum == bestSum && setup.sample > setups[best].sample) {
			best, bestMax, bestSum = i, maxD, sum
		}
	}
	return best
}

func withinSetup(a, b BlockSig) (maxD, sum int, ok bool) {
	ok = true
	for i := range a {
		d := absInt(int(a[i]) - int(b[i]))
		sum += d
		if d > maxD {
			maxD = d
		}
		if d > shotSetupSlack {
			ok = false
		}
	}
	return maxD, sum, ok
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

type fineSigEntry struct {
	size     int64
	mod      time.Time
	duration float64
	sigs     []BlockSig
	times    []float64
	complete bool
}

var fineSigCache struct {
	sync.Mutex
	entries map[string]fineSigEntry
}

func shotActions(asset frames.Asset, start, end, interval float64, zones []deadzone.Span) ([]SampleAction, bool, error) {
	sigs, times, complete, err := fineBlockSignatures(asset)
	if err != nil || !complete {
		return nil, false, err
	}
	_, actions := PlanFaceSamples(start, end, interval, sigs, times, zones)
	if len(actions) == 0 {
		return nil, false, nil
	}
	return actions, true, nil
}

// fineBlockSignatures returns cached 8 by 4 luma signatures for the fine sheet.
// The key is the seek directory plus seek.json size and modification time.
func fineBlockSignatures(asset frames.Asset) ([]BlockSig, []float64, bool, error) {
	root := filepath.Join(asset.Directory, "seek")
	manifest := filepath.Join(root, "seek.json")
	info, err := os.Stat(manifest)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, false, nil
		}
		return nil, nil, false, err
	}
	if sigs, times, complete, ok := cachedFineSigs(root, info, asset.Duration); ok {
		return sigs, times, complete, nil
	}
	cells, complete, err := frames.LoadFineCells(asset)
	if err != nil {
		return nil, nil, false, err
	}
	var sigs []BlockSig
	var times []float64
	if complete {
		sigs, times, err = signaturesFromCells(cells)
		if err != nil {
			complete = false
			sigs, times = nil, nil
		}
	}
	storeFineSigs(root, info, asset.Duration, sigs, times, complete)
	return sigs, times, complete, nil
}

func cachedFineSigs(root string, info os.FileInfo, duration float64) ([]BlockSig, []float64, bool, bool) {
	fineSigCache.Lock()
	defer fineSigCache.Unlock()
	entry, ok := fineSigCache.entries[root]
	if !ok || entry.size != info.Size() || !entry.mod.Equal(info.ModTime()) || entry.duration != duration {
		return nil, nil, false, false
	}
	return entry.sigs, entry.times, entry.complete, true
}

func storeFineSigs(root string, info os.FileInfo, duration float64, sigs []BlockSig, times []float64, complete bool) {
	fineSigCache.Lock()
	defer fineSigCache.Unlock()
	if fineSigCache.entries == nil {
		fineSigCache.entries = map[string]fineSigEntry{}
	}
	fineSigCache.entries[root] = fineSigEntry{size: info.Size(), mod: info.ModTime(), duration: duration, sigs: sigs, times: times, complete: complete}
}

func signaturesFromCells(cells []frames.FineCell) ([]BlockSig, []float64, error) {
	var img image.Image
	var currentPath string
	sigs := make([]BlockSig, len(cells))
	times := make([]float64, len(cells))
	for i, cell := range cells {
		if cell.Path != currentPath {
			loaded, err := decodeSprite(cell.Path)
			if err != nil {
				return nil, nil, err
			}
			img = loaded
			currentPath = cell.Path
		}
		sig, err := blockSignature(img, cell.Rect)
		if err != nil {
			return nil, nil, err
		}
		sigs[i] = sig
		times[i] = cell.Start
	}
	return sigs, times, nil
}

func decodeSprite(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > 64_000_000 {
		return nil, fmt.Errorf("invalid fine sprite")
	}
	if _, err = f.Seek(0, 0); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	return img, nil
}

func blockSignature(img image.Image, rect image.Rectangle) (BlockSig, error) {
	if rect.Dx() != 160 || rect.Dy() != 90 || !rect.In(img.Bounds()) {
		return BlockSig{}, fmt.Errorf("fine cell is outside the sheet")
	}
	var sig BlockSig
	ycb, _ := img.(*image.YCbCr)
	for row := 0; row < 4; row++ {
		y0 := rect.Min.Y + row*rect.Dy()/4
		y1 := rect.Min.Y + (row+1)*rect.Dy()/4
		for col := 0; col < 8; col++ {
			x0 := rect.Min.X + col*rect.Dx()/8
			x1 := rect.Min.X + (col+1)*rect.Dx()/8
			sum, n := 0, 0
			for y := y0; y < y1; y++ {
				if ycb != nil {
					base := ycb.YOffset(x0, y)
					rowPix := ycb.Y[base : base+(x1-x0)]
					for _, pix := range rowPix {
						sum += int(pix)
					}
					n += x1 - x0
					continue
				}
				for x := x0; x < x1; x++ {
					r, g, b, _ := img.At(x, y).RGBA()
					sum += (299*int(r>>8) + 587*int(g>>8) + 114*int(b>>8) + 500) / 1000
					n++
				}
			}
			if n == 0 {
				return BlockSig{}, fmt.Errorf("empty fine block")
			}
			sig[row*8+col] = uint8((sum + n/2) / n)
		}
	}
	return sig, nil
}
