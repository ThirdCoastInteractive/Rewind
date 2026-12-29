package creative

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/internal/stitch"
)

func init() {
	register("bumper_suggest", "Find up to 12 distinct passages by attack, tail and meter. source, optional start_us, duration_us (scan up to 600s), length_us (desired 0.5–120s).", false, suggestCuts)
	register("bumper_extract", "Prepare a bumper or sample for put. source, name, start_us, duration_us, optional kind, family, show, mood, speaker, vocals, energy, fit_us, weight, cooldown. Returns a new independent audio excerpt with source times.", true, extractCut)
	register("brand_attach", "Select and attach an approved bumper to a shot in one revision. Includes brand_select parameters plus shot_id, optional end_card_id, expected_revision, operation_key, dry_run. A new cue requires a shot with no existing music. Records rotation and returns the shot to draft.", true, brandAttach)
	register("brand_select", "Select an approved bumper with cooldowns, weighting and exclusions. Optional show, family, mood, vocals, length_us, exclude (IDs), seed, brand_id. Put the returned rotation record when used.", false, brandSelect)
	register("end_card_check", "Check recommendation, subscribe and title placement. Pass id of end_card or data={title,video:[x,y,w,h],subscribe:[...],heading:[...],color,music_id,image_id,motion} in fractional canvas units. motion can be glitch, fade or none.", false, checkCard)
	validators = append(validators, func(p Project) error {
		for _, i := range p.Items {
			if i.Kind == "end_card" && accepted(i) {
				if _, err := cardBoxes(i.Data); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

type passage struct {
	Start    int64   `json:"start_us"`
	Duration int64   `json:"duration_us"`
	Score    float64 `json:"score"`
	Energy   float64 `json:"energy"`
}

func suggestCuts(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	var w audioWindow
	if err := audioDecode(a, &w); err != nil {
		return Result{}, err
	}
	target := int64(vnum(a, "length_us"))
	if target == 0 {
		target = 10e6
	}
	if target < 500000 || target > 120e6 {
		return Result{}, errors.New("choose a length between 0.5 and 120 seconds")
	}
	r, e := w.analyze(ctx, s, p)
	if e != nil {
		return Result{}, e
	}
	return Result{Value: rankCuts(r, target)}, nil
}
func rankCuts(r audioReport, target int64) []passage {
	n := int(target / 10000)
	candidates := []passage{}
	grid := map[int]float64{0: 0.4}
	for _, m := range r.Markers {
		j := int((m.Time - r.Start) / 10000)
		if m.Kind == "downbeat" || m.Kind == "beat" || m.Kind == "hit" || m.Kind == "section" {
			grid[j] = max(grid[j], m.Confidence)
		}
	}
	sum := make([]float64, len(r.frames)+1)
	for j, f := range r.frames {
		sum[j+1] = sum[j] + f.rms
	}
	for j := 0; j+n <= len(r.frames); j++ {
		if j%10 != 0 && grid[j] == 0 {
			continue
		}
		start := max(0, j-2)
		// Leave a short lead-in and finish on the quietest nearby decay.
		end := start + n
		tail := math.Inf(1)
		for k := end - min(30, n/12); k <= min(len(r.frames), start+n+min(30, n/12)); k++ {
			cost := r.frames[k-1].peak + math.Abs(float64(k-start-n))*.003
			if cost < tail {
				end = k
				tail = cost
			}
		}
		level := (sum[end] - sum[start]) / float64(end-start)
		if level < .001 {
			continue
		}
		attack := (sum[min(end, j+8)] - sum[j]) / float64(min(end, j+8)-j)
		score := (attack + .2*level) * (1 + grid[j]) / (.08 + tail + r.frames[start].peak*.3)
		candidates = append(candidates, passage{r.Start + int64(start)*10000, int64(end-start) * 10000, audioRound(score), audioRound(level)})
	}
	slices.SortStableFunc(candidates, func(a, b passage) int {
		if a.Score > b.Score {
			return -1
		}
		if a.Score < b.Score {
			return 1
		}
		return 0
	})
	best := []passage{}
	for _, c := range candidates {
		if !slices.ContainsFunc(best, func(b passage) bool { return c.Start < b.Start+b.Duration && b.Start < c.Start+c.Duration }) {
			best = append(best, c)
		}
		if len(best) == 12 {
			break
		}
	}
	return best
}
func extractCut(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	var w audioWindow
	if err := audioDecode(a, &w); err != nil {
		return Result{}, err
	}
	fit := int64(vnum(a, "fit_us"))
	if fit == 0 {
		fit = w.Duration
	}
	if w.Start < 0 || w.Start > 7*86400e6 || w.Duration < 100000 || w.Duration > 120e6 || fit < 100000 || fit > 120e6 {
		return Result{}, errors.New("cut and target must be 0.1–120 seconds")
	}
	path, e := s.Source(ctx, p, w.Source)
	if e != nil {
		return Result{}, e
	}
	// Fit by repeating complete phrases or trimming, with short fades at both boundaries.
	fade := min(int64(180000), fit/6)
	filter := fmt.Sprintf("aresample=48000,atrim=duration=%s,asetpts=PTS-STARTPTS", audioSeconds(w.Duration))
	if fit > w.Duration {
		filter += fmt.Sprintf(",aloop=loop=-1:size=%d", w.Duration*48/1000)
	}
	filter += ",atrim=duration=" + audioSeconds(fit) + ",afade=t=in:d=0.005,afade=t=out:st=" + audioSeconds(fit-fade) + ":d=" + audioSeconds(fade)
	args := append(audioInput(path, w.Start, w.Duration), "-vn", "-af", filter, "-t", audioSeconds(fit), "-ac", "2", "-b:a", "192k", "-f", "mp3")
	data, e := renderExcerpt(ctx, args)
	if e != nil {
		return Result{}, e
	}
	if int64(len(data))*1000000 < fit*23500 {
		return Result{}, errors.New("cut extends beyond available audio")
	}
	blob, e := s.SaveBlob(ctx, data, "audio/mpeg")
	if e != nil {
		return Result{}, e
	}
	kind := "bumper"
	if a["kind"] == "sample" {
		kind = "sample"
	}
	name := vstr(a, "name")
	if name == "" {
		name = fmt.Sprintf("%s · %.2fs", kind, float64(fit)/1e6)
	}
	i := Item{ID: uuid.NewString(), Kind: kind, Name: name, Status: "draft", Data: map[string]any{"source_id": w.Source, "source_in_us": w.Start, "source_duration_us": w.Duration, "duration_us": fit, "blob": blob, "mime": "audio/mpeg", "fade_out_us": fade}}
	if _, ok := p.Items[w.Source]; ok {
		i.Refs = []string{w.Source}
	}
	for _, k := range []string{"family", "show", "mood", "speaker", "vocals", "energy", "weight", "cooldown", "role"} {
		if v, ok := a[k]; ok {
			i.Data[k] = v
		}
	}
	return Result{Value: i}, nil
}
func brandSelect(_ context.Context, _ Service, p Project, a map[string]any) (Result, error) {
	show := vstr(a, "show")
	exclude := vlist[string](a["exclude"])
	seq := 0
	last := map[string]int{}
	var choice, brand Item
	for _, id := range sortedItemIDs(p) {
		i := p.Items[id]
		if i.Kind == "rotation" && vstr(i.Data, "show") == show {
			n := int(vnum(i.Data, "sequence"))
			seq = max(seq, n)
			k := vstr(i.Data, "bumper_id")
			last[k] = max(last[k], n)
		}
		if i.Kind == "brand" && accepted(i) && ((vstr(a, "brand_id") == "" && vstr(i.Data, "show") == show) || vstr(a, "brand_id") == id) {
			brand = i
		}
	}
	if vstr(a, "brand_id") != "" && brand.ID == "" {
		return Result{}, errors.New("choose an approved brand")
	}
	score := math.Inf(1)
	for _, id := range sortedItemIDs(p) {
		i := p.Items[id]
		if i.Kind != "bumper" || !accepted(i) || i.Data["exclude"] == true || slices.Contains(exclude, id) {
			continue
		}
		if brand.ID != "" && len(brand.Refs) > 0 && !slices.Contains(brand.Refs, id) {
			continue
		}
		match := true
		for _, k := range []string{"show", "mood", "family", "vocals", "role"} {
			if request := vstr(a, k); request != "" && !strings.EqualFold(request, vstr(i.Data, k)) {
				match = false
			}
		}
		if !match || last[id] > 0 && seq-last[id] < int(vnum(i.Data, "cooldown")) {
			continue
		}
		if want := vnum(a, "length_us"); want > 0 && math.Abs(want-vnum(i.Data, "duration_us")) > max(100000, want*.05) {
			continue
		}
		weight := vnum(i.Data, "weight")
		if weight <= 0 {
			weight = 1
		}
		if i.Data["favorite"] == true {
			weight *= 2
		}
		hash := sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s/%s", p.ID, seq, vstr(a, "seed"), id)))
		rank := -math.Log((float64(binary.BigEndian.Uint64(hash[:8]))+1)/math.Exp2(64)) / weight
		if rank < score {
			choice = i
			score = rank
		}
	}
	if choice.ID == "" {
		return Result{}, errors.New("no approved bumper matches these filters and cooldowns")
	}
	record := Item{ID: uuid.NewString(), Name: choice.Name, Status: "approved", Kind: "rotation", Refs: []string{choice.ID}, Data: map[string]any{"show": show, "bumper_id": choice.ID, "sequence": seq + 1}}
	return Result{Value: map[string]any{"selected": choice, "brand": brand, "record": record}}, nil
}
func brandAttach(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	shot := p.Items[vstr(a, "shot_id")]
	if shot.Kind != "shot" || shot.Status == "locked" || vstr(shot.Data, "music_id") != "" {
		return Result{}, errors.New("choose an unlocked shot without a music cue")
	}
	shot.Data = maps.Clone(shot.Data)
	shot.Refs = slices.Clone(shot.Refs)
	if id := vstr(a, "end_card_id"); id != "" {
		if old := vstr(shot.Data, "end_card_id"); old != "" && old != id {
			return Result{}, errors.New("clear the existing end card before changing it")
		}
		shot.Data["end_card_id"] = id
		shot.Refs = vadd(shot.Refs, id)
	}
	if id := vstr(shot.Data, "end_card_id"); id != "" {
		card := p.Items[id]
		if card.Kind != "end_card" || !accepted(card) || vstr(card.Data, "music_id") != "" {
			return Result{}, errors.New("use an approved end card with no fixed music")
		}
	}
	filters := maps.Clone(a)
	if vstr(filters, "show") == "" {
		filters["show"] = vstr(shot.Data, "show")
	}
	if vnum(filters, "length_us") == 0 {
		filters["length_us"] = vnum(shot.Data, "duration_us")
	}
	pick, err := brandSelect(ctx, s, p, filters)
	if err != nil {
		return Result{}, err
	}
	v := pick.Value.(map[string]any)
	bumper := v["selected"].(Item)
	rec := v["record"].(Item)
	rec.Data["shot_id"] = shot.ID
	rec.Refs = append(rec.Refs, shot.ID)
	rec.ID = uuid.NewSHA1(s.UserID.Bytes, []byte(p.ID+"/rotation/"+vstr(a, "operation_key"))).String()
	shot.Status = "draft"
	shot.Data["music_id"] = bumper.ID
	shot.Refs = vadd(shot.Refs, bumper.ID)
	return applySelection(ctx, s, p, a, []Item{shot, rec}, "Rotate bumper on "+shot.Name)
}
func sortedItemIDs(p Project) []string {
	ids := make([]string, 0, len(p.Items))
	for id := range p.Items {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func cardBoxes(d map[string]any) ([][]float64, error) {
	switch vstr(d, "motion") {
	case "", "glitch", "fade", "none":
	default:
		return nil, errors.New("choose glitch, fade or none for title motion")
	}
	boxes := [][]float64{}
	for _, k := range []string{"video", "subscribe", "heading"} {
		b := vlist[float64](d[k])
		if len(b) != 4 || b[0] < 0 || b[1] < 0 || b[2] <= 0 || b[3] <= 0 || b[0]+b[2] > 1 || b[1]+b[3] > 1 {
			return nil, fmt.Errorf("%s must fit inside the canvas", k)
		}
		for _, other := range boxes {
			if b[0] < other[0]+other[2] && b[1] < other[1]+other[3] && other[0] < b[0]+b[2] && other[1] < b[1]+b[3] {
				return nil, fmt.Errorf("%s overlaps another end-card element", k)
			}
		}
		boxes = append(boxes, b)
	}
	return boxes, nil
}
func checkCard(_ context.Context, _ Service, p Project, a map[string]any) (Result, error) {
	d, ok := a["data"].(map[string]any)
	if !ok {
		d = p.Items[vstr(a, "id")].Data
	}
	b, e := cardBoxes(d)
	return Result{Value: b}, e
}
func applyEndCard(p Project, id string, start, end int64, d *stitch.Document) error {
	card := p.Items[id]
	if card.Kind != "end_card" || !accepted(card) {
		return errors.New("choose an approved end card")
	}
	boxes, e := cardBoxes(card.Data)
	if e != nil {
		return e
	}
	b := boxes[2]
	width, height := float64(d.Width), float64(d.Height)
	text := strings.TrimSpace(vstr(card.Data, "title"))
	if text == "" {
		return nil
	}
	size := min(b[3]*height*.75, width*b[2]/float64(len([]rune(text))))
	overlay := stitch.Overlay{ID: fmt.Sprintf("brand~%d", start), Kind: "text", Text: text, StartUS: start, EndUS: end, Visible: true, Opacity: 1, Z: 4, X: b[0] * width, Y: b[1] * height, Width: b[2] * width, Height: b[3] * height, Color: vstr(card.Data, "color"), Font: vstr(card.Data, "font"), FontSize: size}
	motion := vstr(card.Data, "motion")
	if motion == "" && card.Data["animate"] == true {
		motion = "fade"
	}
	if (motion == "fade" || motion == "glitch") && end-start > 500000 {
		// Discrete offsets keep the discontinuities when the cut is reopened
		// in Stitch. Limit travel to the gap between the title and the guides.
		travel := min(.012, b[0], 1-b[0]-b[2])
		for _, guide := range boxes[:2] {
			if b[1] < guide[1]+guide[3] && guide[1] < b[1]+b[3] {
				travel = min(travel, max(guide[0]-b[0]-b[2], b[0]-guide[0]-guide[2]))
			}
		}
		offset := [...]float64{0, 1, -.5, .25, -.25, 0}
		for j := 0; j < 6; j++ {
			o := overlay
			o.StartUS = start + int64(j)*60000
			o.EndUS = o.StartUS + 60000
			o.ID += fmt.Sprintf("~%d", j)
			if motion == "glitch" {
				o.X += offset[j] * max(0, travel) * width
			} else {
				o.Opacity = float64(j+1) / 7
			}
			d.Overlays = append(d.Overlays, o)
		}
		overlay.StartUS += 360000
	}
	d.Overlays = append(d.Overlays, overlay)
	return nil
}
