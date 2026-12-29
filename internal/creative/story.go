package creative

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"thirdcoast.systems/rewind/internal/stitch"
)

func init() {
	validators = append(validators, validateStories)
	register("story_plan", "Resolve {board_id} into numbered shots, endpoints, approval, script alignment, pacing and continuity notes. Optional {near_us,radius_us,modes:[beat,hit,section,scene,word,pause]} ranks snap points. compare_id compares another branch.", false, storyPlan)
	register("story_stitch", "Build a new Stitch project from {board_id,expected_revision}. animatic:true allows drafts. Archive sound stays attached. Generated takes and shots with separate_audio:true get editable audio lanes. Replays open the existing cut. Optional branch (string) names a distinct cut.", true, storyStitch)
	register("story_replace", "Preview or apply a shot replacement in Stitch. {stitch_id,segment_id,video_id,source_in_us,stitch_revision}. Defaults to preview. To commit add commit:true and operation_key. Keeps timing and existing audio lanes. Optional separate_audio:true isolates source sound.", true, storyReplace)
	register("story_branch", "Clone a storyboard and shots as drafts for editing. {board_id,name,expected_revision,operation_key}. Optional freeze:true expands reusable sequences. Original stays intact.", true, storyBranch)
}

type storyBoard struct {
	ShotIDs  []string                 `json:"shot_ids"`
	LyricIDs []string                 `json:"lyric_ids"`
	MusicID  string                   `json:"music_id"`
	MapID    string                   `json:"map_id"`
	MusicIn  int64                    `json:"music_in_us"`
	FPS      float64                  `json:"fps"`
	Width    int                      `json:"width"`
	Height   int                      `json:"height"`
	DuckDB   float64                  `json:"duck_db"`
	Style    stitch.CaptionStyle      `json:"caption_style"`
	Envelope []stitch.AutomationPoint `json:"envelope"`
}
type storyCast struct {
	Character   string `json:"character_id"`
	Skin        string `json:"skin_id"`
	Expression  string `json:"expression_id"`
	Position    string `json:"position"`
	Clothing    string `json:"clothing"`
	Makeup      string `json:"makeup"`
	Accessories string `json:"accessories"`
	Pose        string `json:"pose"`
	Blocking    string `json:"blocking"`
	Performance string `json:"performance"`
}
type storyShot struct {
	Duration      int64                    `json:"duration_us"`
	In            int64                    `json:"source_in_us"`
	Video         string                   `json:"video_id"`
	TakeID        string                   `json:"take_id"`
	SeparateAudio bool                     `json:"separate_audio"`
	StartFrame    string                   `json:"start_frame_id"`
	EndFrame      string                   `json:"end_frame_id"`
	Transition    string                   `json:"transition_in"`
	Out           string                   `json:"transition_out"`
	TransitionUS  int64                    `json:"transition_us"`
	Cast          []storyCast              `json:"cast"`
	Props         []string                 `json:"prop_ids"`
	Refs          []string                 `json:"reference_ids"`
	Scene         string                   `json:"scene"`
	Location      string                   `json:"location_id"`
	Lighting      string                   `json:"lighting"`
	Environment   string                   `json:"environment"`
	Palette       string                   `json:"palette"`
	Style         string                   `json:"style_id"`
	Dialogue      string                   `json:"dialogue"`
	Narration     string                   `json:"narration"`
	Lyrics        string                   `json:"lyrics"`
	Caption       *stitch.CaptionStyle     `json:"caption_style"`
	LyricIDs      []string                 `json:"lyric_ids"`
	Sound         string                   `json:"sound_id"`
	Music         string                   `json:"music_id"`
	Voice         string                   `json:"voice_id"`
	Protect       bool                     `json:"protect_music"`
	SFXIn         int64                    `json:"sound_in_us"`
	EndCard       string                   `json:"end_card_id"`
	TypeText      string                   `json:"kinetic_text"`
	TypeKeys      []stitch.OverlayKeyframe `json:"text_keyframes"`
	TypeColor     string                   `json:"text_color"`
	TypeSize      float64                  `json:"text_size"`
}
type storyEntry struct {
	ID        string         `json:"id"`
	SegmentID string         `json:"segment_id"`
	Number    int            `json:"number"`
	Name      string         `json:"name"`
	Start     int64          `json:"start_us"`
	End       int64          `json:"end_us"`
	Duration  int64          `json:"duration_us"`
	Overlap   int64          `json:"overlap_us"`
	Spec      map[string]any `json:"spec"`
	shot      storyShot
}
type storyNote struct {
	Shot    int    `json:"shot,omitempty"`
	Field   string `json:"field"`
	Message string `json:"message"`
}
type storyLine struct {
	ID    string        `json:"id"`
	Text  string        `json:"text"`
	Start int64         `json:"start_us"`
	End   int64         `json:"end_us"`
	Words []stitch.Word `json:"words,omitempty"`
}
type storyPoint struct {
	Time       int64   `json:"time_us"`
	End        int64   `json:"end_us,omitempty"`
	Kind       string  `json:"kind"`
	Label      string  `json:"label,omitempty"`
	Confidence float64 `json:"confidence"`
	Value      float64 `json:"value,omitempty"`
}
type storySequence struct {
	Shots    []storyEntry             `json:"shots"`
	Duration int64                    `json:"duration_us"`
	Notes    []storyNote              `json:"notes"`
	Approved bool                     `json:"approved"`
	Lines    []storyLine              `json:"lines"`
	Markers  []storyPoint             `json:"markers,omitempty"`
	Snap     []storyPoint             `json:"snap,omitempty"`
	Changes  []map[string]any         `json:"changes,omitempty"`
	Board    storyBoard               `json:"board"`
	Ducking  []stitch.AutomationPoint `json:"ducking,omitempty"`
}

func storyRead(data map[string]any, target any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, target)
}
func storyText(data map[string]any, key string) string { v, _ := data[key].(string); return v }
func storyApproved(i Item) bool                        { return i.Status == "approved" || i.Status == "locked" }
func validateStories(p Project) error {
	boards := map[string][]string{}
	for _, i := range p.Items {
		switch i.Kind {
		case "storyboard":
			var b storyBoard
			if err := storyRead(i.Data, &b); err != nil {
				return fmt.Errorf("%s: %w", i.Name, err)
			}
			if b.MusicIn < 0 || b.DuckDB < 0 || b.DuckDB > 60 || b.FPS < 0 || b.FPS > 120 || b.Width < 0 || b.Height < 0 || b.Width > 8192 || b.Height > 8192 || b.Width%2 != 0 || b.Height%2 != 0 {
				return fmt.Errorf("%s: invalid canvas, fps, trim or duck depth", i.Name)
			}
			if err := stitch.ValidateCaptionStyle(b.Style); err != nil {
				return err
			}
			if err := checkStoryEnvelope(b); err != nil {
				return err
			}
			if len(b.ShotIDs) > 1000 || len(b.LyricIDs) > 3000 {
				return fmt.Errorf("%s exceeds 1000 shots or 3000 lines", i.Name)
			}
			boards[i.ID] = b.ShotIDs
			for _, id := range b.ShotIDs {
				if k := p.Items[id].Kind; k != "shot" && k != "storyboard" {
					return fmt.Errorf("%s: missing shot or sequence %s", i.Name, id)
				}
			}
			if b.MapID != "" && p.Items[b.MapID].Kind != "audio_map" {
				return fmt.Errorf("missing audio map %s", b.MapID)
			}
			seen := map[string]bool{}
			for _, id := range b.LyricIDs {
				if seen[id] || p.Items[id].ID == "" {
					return fmt.Errorf("%s: missing line %s", i.Name, id)
				}
				seen[id] = true
			}
		case "shot":
			var x storyShot
			if err := storyRead(i.Data, &x); err != nil {
				return fmt.Errorf("%s: %w", i.Name, err)
			}
			if x.Duration < 1000 || x.Duration > 86_400_000_000 || x.In < 0 || x.SFXIn < 0 || x.TransitionUS < 0 {
				return fmt.Errorf("%s needs duration_us from 1 ms to 24 hours and nonnegative trims", i.Name)
			}
			for _, key := range []string{"camera", "framing", "lens", "movement", "lip_sync", "prompt", "negative_prompt", "sound_effects", "music", "model", "production_status", "start_description", "end_description"} {
				if v, ok := i.Data[key]; ok {
					if _, ok := v.(string); !ok {
						return fmt.Errorf("%s needs text for %s", i.Name, key)
					}
				}
			}
			if x.Caption != nil {
				if err := stitch.ValidateCaptionStyle(*x.Caption); err != nil {
					return err
				}
			}
			if len(x.Cast) > 64 || len(x.LyricIDs) > 3000 || len(x.TypeKeys) > 32 || x.TypeSize < 0 || x.TypeSize > 512 {
				return fmt.Errorf("%s: cast, lyrics or text animation exceeds limits", i.Name)
			}
			if x.EndCard != "" && p.Items[x.EndCard].Kind != "end_card" {
				return fmt.Errorf("missing end card %s", x.EndCard)
			}
			if err := stitch.ValidateCaptionStyle(stitch.CaptionStyle{Color: x.TypeColor}); err != nil {
				return err
			}
			for j, k := range x.TypeKeys {
				if k.AtUS < 0 || k.AtUS >= x.Duration || j > 0 && k.AtUS <= x.TypeKeys[j-1].AtUS || k.X < 0 || k.Y < 0 || k.X > 8192 || k.Y > 8192 {
					return fmt.Errorf("%s: text keyframes need increasing times within the shot and nonnegative canvas coordinates", i.Name)
				}
			}
			for _, kind := range []string{x.Transition, x.Out} {
				if kind != "" && kind != "cut" && !slices.Contains(stitch.TransitionKinds(), kind) {
					return fmt.Errorf("%s: unsupported transition %s", i.Name, kind)
				}
			}
			for _, id := range slices.Concat(x.Props, x.Refs, x.LyricIDs, []string{x.StartFrame, x.EndFrame, x.Style, x.Location}) {
				if id != "" && p.Items[id].ID == "" {
					return fmt.Errorf("%s: missing asset %s", i.Name, id)
				}
			}
			for _, a := range x.Cast {
				if p.Items[a.Character].Kind != "character" {
					return fmt.Errorf("%s: unknown character", i.Name)
				}
				for kind, id := range map[string]string{"skin": a.Skin, "expression": a.Expression} {
					if id == "" {
						continue
					}
					asset := p.Items[id]
					if owner := storyText(asset.Data, "character_id"); asset.Kind != kind || owner != "" && owner != a.Character {
						return fmt.Errorf("%s: %s does not match cast", i.Name, kind)
					}
				}
			}
		}
	}
	// Memoize subtree size and depth so a cycle or exponentially repeated
	// reference cannot exhaust the planner before the shot limit is reached.
	type size struct{ nodes, depth int }
	done := map[string]size{}
	active := map[string]bool{}
	var visit func(string, int) (size, error)
	visit = func(id string, depth int) (size, error) {
		if active[id] || depth > 8 {
			return size{}, fmt.Errorf("sequence cycle or nesting exceeds eight levels")
		}
		if v, ok := done[id]; ok {
			return v, nil
		}
		active[id] = true
		v := size{1, 1}
		for _, child := range boards[id] {
			sub, e := visit(child, depth+1)
			if e != nil {
				return v, e
			}
			v.nodes += sub.nodes
			v.depth = max(v.depth, sub.depth+1)
			if v.nodes > 2001 || v.depth > 9 {
				return v, fmt.Errorf("sequence exceeds 2000 entries or eight levels")
			}
		}
		delete(active, id)
		done[id] = v
		return v, nil
	}
	for id := range boards {
		if _, err := visit(id, 0); err != nil {
			return err
		}
	}
	return nil
}

func (q *storySequence) note(n int, field, message string) {
	if len(q.Notes) < 1000 {
		q.Notes = append(q.Notes, storyNote{n, field, message})
	}
}
func (q *storySequence) continuity(a, b storyEntry) {
	x, y := a.shot, b.shot
	if x.Scene != y.Scene || x.Location != y.Location {
		return
	}
	check := func(field, from, to string) {
		if from != to {
			q.note(b.Number, field, fmt.Sprintf("Changed from %q to %q. Match shot %d or mark a scene change.", from, to, a.Number))
		}
	}
	check("lighting", x.Lighting, y.Lighting)
	check("palette", x.Palette, y.Palette)
	check("environment", x.Environment, y.Environment)
	ax, bx := slices.Clone(x.Props), slices.Clone(y.Props)
	slices.Sort(ax)
	slices.Sort(bx)
	check("props", strings.Join(ax, ", "), strings.Join(bx, ", "))
	for _, u := range x.Cast {
		for _, v := range y.Cast {
			if u.Character != v.Character {
				continue
			}
			prefix := u.Character + " · "
			check(prefix+"skin", u.Skin, v.Skin)
			check(prefix+"clothing", u.Clothing, v.Clothing)
			check(prefix+"makeup", u.Makeup, v.Makeup)
			check(prefix+"accessories", u.Accessories, v.Accessories)
			check(prefix+"screen position", u.Position, v.Position)
		}
	}
}

func resolveStory(p Project, id string) (storySequence, error) {
	q := storySequence{Shots: []storyEntry{}, Notes: []storyNote{}, Lines: []storyLine{}, Approved: true}
	if p.Items[id].Kind != "storyboard" {
		return q, fmt.Errorf("board_id must name a storyboard")
	}
	if err := validateStories(p); err != nil {
		return q, err
	}
	_ = storyRead(p.Items[id].Data, &q.Board)
	occurrences := map[string]int{}
	expandedBytes := 0
	var appendItem func(string) error
	appendItem = func(key string) error {
		i := p.Items[key]
		if !storyApproved(i) {
			q.Approved = false
		}
		if i.Kind == "storyboard" {
			var b storyBoard
			_ = storyRead(i.Data, &b)
			if key != id && (b.MusicID != "" || len(b.LyricIDs) > 0) {
				q.note(len(q.Shots)+1, "sequence", "Linked sequences use the parent soundtrack and script. Shot-level audio and lines stay attached.")
			}
			for _, child := range b.ShotIDs {
				if e := appendItem(child); e != nil {
					return e
				}
			}
			return nil
		}
		var x storyShot
		raw, _ := json.Marshal(i.Data)
		expandedBytes += len(raw)
		if expandedBytes > 8<<20 {
			return fmt.Errorf("expanded storyboard exceeds 8 MiB")
		}
		_ = storyRead(i.Data, &x)
		occurrences[key]++
		seg := key
		if occurrences[key] > 1 {
			seg += fmt.Sprintf("~%d", occurrences[key])
		}
		n := len(q.Shots) + 1
		if n > 1000 {
			return fmt.Errorf("maximum 1000 shots per composition")
		}
		if n > 1 {
			prev := q.Shots[n-2]
			if x.Transition == "" {
				x.Transition = prev.shot.Out
			}
			if prev.shot.Out != "" && x.Transition != prev.shot.Out {
				q.note(n, "transition", "Incoming transition overrides the outgoing choice.")
			}
		} else if x.Transition != "" && x.Transition != "cut" {
			q.note(n, "transition", "The first shot starts on a cut.")
			x.Transition = ""
		}
		overlap := int64(0)
		if x.Transition != "" && x.Transition != "cut" {
			overlap = x.TransitionUS
			if overlap == 0 {
				overlap = 250000
			}
			prev := q.Shots[n-2]
			if overlap >= x.Duration || overlap+prev.Overlap >= prev.Duration {
				return fmt.Errorf("shot %d: shorten transition to avoid a triple overlap or empty shot", n)
			}
		}
		start := q.Duration - overlap
		entry := storyEntry{ID: key, SegmentID: seg, Number: n, Name: i.Name, Start: start, End: start + x.Duration, Duration: x.Duration, Overlap: overlap, Spec: i.Data, shot: x}
		if n > 1 {
			q.continuity(q.Shots[n-2], entry)
		}
		if x.Duration-overlap < 300000 {
			q.note(n, "pacing", "Under 0.3 seconds of clear screen time. Check legibility.")
		}
		if x.Duration > 12000000 && x.Video == "" {
			q.note(n, "pacing", "Long still. Consider a cutaway or camera movement.")
		}
		if x.Video == "" && x.StartFrame == "" && x.EndFrame == "" {
			q.note(n, "picture", "Add a keyframe or video. This shot will show a blank placeholder.")
		}
		if x.Dialogue != "" && float64(len(strings.Fields(x.Dialogue)))*1e6 > float64(x.Duration)*3.5 {
			q.note(n, "dialogue", "More than 3.5 words per second. Allow more time.")
		}
		q.Shots = append(q.Shots, entry)
		q.Duration = entry.End
		return nil
	}
	if err := appendItem(id); err != nil {
		return q, err
	}
	if q.Duration > 604800000000 {
		return q, fmt.Errorf("story exceeds seven days")
	}
	if q.Board.MapID != "" {
		var m struct {
			Markers []storyPoint `json:"markers"`
		}
		if err := storyRead(p.Items[q.Board.MapID].Data, &m); err != nil {
			return q, err
		}
		for _, pt := range m.Markers {
			pt.Time -= q.Board.MusicIn
			if pt.End > 0 {
				pt.End = max(0, pt.End-q.Board.MusicIn)
			}
			if pt.Time >= 0 && pt.Time < q.Duration {
				q.Markers = append(q.Markers, pt)
			}
		}
	}
	assigned := map[string][]storyEntry{}
	lineIDs := slices.Clone(q.Board.LyricIDs)
	for _, e := range q.Shots {
		for _, lid := range e.shot.LyricIDs {
			if !slices.Contains(lineIDs, lid) {
				lineIDs = append(lineIDs, lid)
			}
			assigned[lid] = append(assigned[lid], e)
		}
	}
	for _, lid := range lineIDs {
		var l storyLine
		if err := storyRead(p.Items[lid].Data, &l); err != nil {
			return q, err
		}
		l.ID = lid
		l.Start -= q.Board.MusicIn
		l.End -= q.Board.MusicIn
		if l.End <= l.Start && len(assigned[lid]) == 1 {
			e := assigned[lid][0]
			l.Start = e.Start
			l.End = e.End
		}
		for j := range l.Words {
			l.Words[j].StartUS -= q.Board.MusicIn
			l.Words[j].EndUS -= q.Board.MusicIn
		}
		q.Lines = append(q.Lines, l)
		if l.Start < 0 || l.End > q.Duration || l.End <= l.Start {
			q.note(0, "uncovered", l.Text+" · outside the cut or missing timing.")
		}
		if len(assigned[lid]) > 0 {
			through := l.Start
			for _, e := range assigned[lid] {
				if e.Start <= through {
					through = max(through, e.End)
				}
			}
			if through < l.End {
				q.note(0, "uncovered", l.Text+" · assigned shots do not cover this line.")
			}
		}
		for _, e := range q.Shots {
			if e.Start > l.Start && e.Start < l.End && e.Overlap > 0 {
				q.note(e.Number, "timing", "Transition crosses “"+l.Text+"”. Check the line ending.")
			}
		}
	}
	q.Ducking = storyDucking(q)
	return q, nil
}

func storyPlan(_ context.Context, _ Service, p Project, a map[string]any) (Result, error) {
	var in struct {
		ID      string   `json:"board_id"`
		Near    *int64   `json:"near_us"`
		Radius  int64    `json:"radius_us"`
		Modes   []string `json:"modes"`
		Compare string   `json:"compare_id"`
	}
	if e := storyRead(a, &in); e != nil {
		return Result{}, e
	}
	q, e := resolveStory(p, in.ID)
	if e != nil {
		return Result{}, e
	}
	if in.Near != nil {
		if *in.Near < 0 || *in.Near > 604800000000 || in.Radius < 0 || in.Radius > 10000000 {
			return Result{}, fmt.Errorf("invalid snap time or radius over 10 seconds")
		}
		if in.Radius == 0 {
			in.Radius = 500000
		}
		distance := func(t int64) int64 { return max(*in.Near-t, t-*in.Near) }
		add := func(pt storyPoint) {
			if distance(pt.Time) > in.Radius {
				return
			}
			if len(in.Modes) > 0 && !slices.Contains(in.Modes, pt.Kind) && !(pt.Kind == "downbeat" && slices.Contains(in.Modes, "beat")) {
				return
			}
			q.Snap = append(q.Snap, pt)
		}
		for _, pt := range q.Markers {
			add(pt)
		}
		for _, x := range q.Shots {
			add(storyPoint{Kind: "scene", Time: x.Start, Label: x.Name, Confidence: 1})
		}
		for _, line := range q.Lines {
			if len(line.Words) == 0 {
				add(storyPoint{Kind: "line", Time: line.Start, Label: line.Text, Confidence: 1})
			}
			for _, w := range line.Words {
				add(storyPoint{Kind: "word", Time: w.StartUS, Label: w.Text, Confidence: 1})
			}
		}
		slices.SortStableFunc(q.Snap, func(a, b storyPoint) int {
			if d := distance(a.Time) - distance(b.Time); d != 0 {
				return int(d)
			}
			if a.Confidence > b.Confidence {
				return -1
			}
			if a.Confidence < b.Confidence {
				return 1
			}
			return 0
		})
		q.Snap = q.Snap[:min(30, len(q.Snap))]
	}
	if in.Compare != "" {
		prev, err := resolveStory(p, in.Compare)
		if err != nil {
			return Result{}, err
		}
		diff := func(key string, from, to any) {
			if !reflect.DeepEqual(from, to) {
				q.Changes = append(q.Changes, map[string]any{"field": key, "from": from, "to": to})
			}
		}
		diff("board.name", p.Items[in.Compare].Name, p.Items[in.ID].Name)
		compare := func(scope string, a, b map[string]any, skip string) {
			keys := []string{}
			for k := range a {
				keys = append(keys, k)
			}
			for k := range b {
				if _, ok := a[k]; !ok {
					keys = append(keys, k)
				}
			}
			slices.Sort(keys)
			for _, k := range keys {
				if k != skip {
					diff(scope+"."+k, a[k], b[k])
				}
			}
		}
		compare("board", p.Items[in.Compare].Data, p.Items[in.ID].Data, "shot_ids")
		for i := 0; i < max(len(prev.Shots), len(q.Shots)); i++ {
			var x, y storyEntry
			if i < len(prev.Shots) {
				x = prev.Shots[i]
			}
			if i < len(q.Shots) {
				y = q.Shots[i]
			}
			scope := fmt.Sprintf("shot_%d", i+1)
			diff(scope+".name", x.Name, y.Name)
			diff(scope+".status", p.Items[x.ID].Status, p.Items[y.ID].Status)
			compare(scope, x.Spec, y.Spec, "branch_of")
		}
	}
	return Result{Value: q}, nil
}
