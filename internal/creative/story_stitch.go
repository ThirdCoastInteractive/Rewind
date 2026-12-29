package creative

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/stitch"
)

func storyBranch(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	var in struct {
		ID       string `json:"board_id"`
		Name     string `json:"name"`
		Freeze   bool   `json:"freeze"`
		Revision int64  `json:"expected_revision"`
		Key      string `json:"operation_key"`
	}
	if err := storyRead(a, &in); err != nil {
		return Result{}, err
	}
	if in.Revision < 1 || in.Name == "" || in.Key == "" {
		return Result{}, fmt.Errorf("name, expected_revision and operation_key required")
	}
	if p.Revision != in.Revision {
		old, err := s.Read(ctx, p.ID, in.Revision)
		if err != nil {
			return Result{}, err
		}
		p = old
	}
	q, err := resolveStory(p, in.ID)
	if err != nil {
		return Result{}, err
	}
	seed := uuid.NewSHA1(s.UserID.Bytes, []byte("story/"+p.ID+"/"+in.Key))
	b := p.Items[in.ID]
	b.Data = maps.Clone(b.Data)
	b.ID = seed.String()
	b.Status = "draft"
	b.Name = in.Name
	ids := slices.Clone(q.Board.ShotIDs)
	if in.Freeze {
		ids = nil
		for _, e := range q.Shots {
			ids = append(ids, e.ID)
		}
	}
	c := Change{ExpectedRevision: in.Revision, OperationKey: in.Key, Summary: "Branch " + in.Name}
	b.Refs = []string{in.ID}
	for n, id := range ids {
		i := p.Items[id]
		if i.Kind == "shot" {
			i.Data = maps.Clone(i.Data)
			i.Data["branch_of"] = i.ID
			i.ID = uuid.NewSHA1(seed, []byte(fmt.Sprint(n))).String()
			i.Status = "draft"
			c.Put = append(c.Put, i)
			ids[n] = i.ID
		}
		b.Refs = append(b.Refs, ids[n])
	}
	b.Data["shot_ids"] = ids
	b.Data["branch_of"] = in.ID
	c.Put = append(c.Put, b)
	saved, err := s.Apply(ctx, p.ID, c)
	if err != nil {
		return Result{}, err
	}
	return Result{Value: map[string]any{"board_id": b.ID, "revision": saved.Revision}}, nil
}

// Build a piecewise linear envelope on speech spans. Merge neighboring
// spans when there would be no time to release between them.
func storyDucking(q storySequence) []stitch.AutomationPoint {
	if len(q.Board.Envelope) > 0 {
		return q.Board.Envelope
	}
	if q.Board.DuckDB == 0 {
		return nil
	}
	type span struct{ lo, hi int64 }
	var speech []span
	for _, e := range q.Shots {
		x := e.shot
		if x.Protect || x.Dialogue == "" && x.Narration == "" && x.Voice == "" {
			continue
		}
		speech = append(speech, span{e.Start, e.End})
	}
	for _, m := range q.Markers {
		if (m.Kind == "speech" || m.Kind == "dialogue") && m.End > m.Time {
			if slices.ContainsFunc(q.Shots, func(e storyEntry) bool { return e.shot.Protect && e.Start < m.End && e.End > m.Time }) {
				continue
			}
			speech = append(speech, span{m.Time, min(m.End, q.Duration)})
		}
	}
	slices.SortFunc(speech, func(x, y span) int { return int(x.lo - y.lo) })
	var merged []span
	for _, s := range speech {
		if n := len(merged); n > 0 && merged[n-1].hi+360000 >= s.lo {
			merged[n-1].hi = max(merged[n-1].hi, s.hi)
		} else {
			merged = append(merged, s)
		}
	}
	var pts []stitch.AutomationPoint
	add := func(t int64, val float64) {
		pts = append(pts, stitch.AutomationPoint{TimeUS: t, Value: val})
	}
	for _, s := range merged {
		if s.lo > 0 {
			add(max(0, s.lo-100000), 0)
		}
		add(s.lo, -q.Board.DuckDB)
		add(s.hi, -q.Board.DuckDB)
		if s.hi < q.Duration {
			add(min(q.Duration, s.hi+260000), 0)
		}
	}
	return pts
}

func storyVideo(p Project, id string) (string, error) {
	id, err := musicSource(p, id)
	if err != nil {
		return "", err
	}
	if item, ok := p.Items[id]; ok {
		if vid := storyText(item.Data, "video_id"); vid != "" {
			return vid, nil
		}
		return "", fmt.Errorf("add %q to the archive before sending to Stitch", item.Name)
	}
	return id, nil
}

func storyAudio(p Project, d *stitch.Document, label, id, clipID string, start, duration, offset int64, volume []stitch.AutomationPoint) error {
	if id == "" {
		return nil
	}
	source, err := storyVideo(p, id)
	if err != nil {
		return err
	}
	var data struct {
		Duration int64 `json:"duration_us"`
		Start    int64 `json:"start_us"`
		End      int64 `json:"end_us"`
	}
	if item, ok := p.Items[id]; ok {
		if err := storyRead(item.Data, &data); err != nil {
			return err
		}
		if data.End > data.Start {
			data.Duration = data.End - data.Start
		}
		if data.Duration > 0 {
			duration = min(duration, data.Duration-offset)
		}
		if duration <= 0 {
			return fmt.Errorf("trim starts past end of %s", item.Name)
		}
		offset += data.Start
	}
	clip := stitch.TrackClip{ID: clipID, StartUS: start, VideoID: source, DurationUS: duration, SourceInUS: offset}
	for _, pt := range volume {
		if pt.TimeUS <= duration {
			clip.Volume = append(clip.Volume, pt)
		}
	}
	if len(clip.Volume) > 64 {
		return fmt.Errorf("music has over 64 volume points; simplify the envelope or split the sequence")
	}
	for i := range d.Tracks {
		t := &d.Tracks[i]
		if t.Name == label && (len(t.Clips) == 0 || t.Clips[len(t.Clips)-1].StartUS+t.Clips[len(t.Clips)-1].DurationUS <= start) {
			t.Clips = append(t.Clips, clip)
			return nil
		}
	}
	d.Tracks = append(d.Tracks, stitch.Track{Kind: "audio", Name: label, ID: "track~" + clipID, Clips: []stitch.TrackClip{clip}})
	return nil
}

func storyDocument(p Project, id string, q storySequence) (stitch.Document, error) {
	b := q.Board
	d := stitch.Document{Version: stitch.CurrentVersion, Title: p.Items[id].Name, FPS: b.FPS, Width: b.Width, Height: b.Height, Settings: stitch.Settings{Format: "mp4", Quality: "high", CaptionMode: "none"}}
	if len(q.Shots) == 0 {
		return d, fmt.Errorf("add a shot first")
	}
	if d.Width == 0 {
		d.Width = 1920
	}
	if d.Height == 0 {
		d.Height = 1080
	}
	if d.FPS == 0 {
		d.FPS = 30
	}
	if err := storyAudio(p, &d, "Music", b.MusicID, "score~"+id, 0, q.Duration, b.MusicIn, storyDucking(q)); err != nil {
		return d, err
	}
	for _, e := range q.Shots {
		shot := e.shot
		seg := stitch.Segment{ID: e.SegmentID, Type: "gap", StartUS: e.Start, DurationUS: e.Duration}
		if e.Overlap > 0 {
			seg.Transition = &stitch.Transition{Kind: shot.Transition, DurationUS: e.Overlap}
			if shot.Transition == "fade_black" && e.Overlap >= 2 {
				seg.Transition.InUS = e.Overlap / 2
				seg.Transition.OutUS = e.Overlap - seg.Transition.InUS
			}
		}
		if shot.Video != "" {
			source, err := storyVideo(p, shot.Video)
			if err != nil {
				return d, err
			}
			seg.Type = "video"
			seg.VideoID = source
			seg.SourceInUS = shot.In
			// Archive footage must pass through Stitch's primary sound path,
			// where source censoring and picture transitions are applied.
			if shot.SeparateAudio || shot.TakeID != "" || p.Items[shot.Video].Kind == "take" {
				seg.GainDB = -60
				if _, err := stitch.PlaceShotSound(&d, seg); err != nil {
					return d, err
				}
			}
		} else {
			still := func(key, id string, from, to int64) {
				if id != "" {
					d.Overlays = append(d.Overlays, stitch.Overlay{ID: key + "~" + seg.ID, Kind: "image", AssetID: id, StartUS: from, EndUS: to, Width: float64(d.Width), Height: float64(d.Height), Visible: true, Opacity: 1})
				}
			}
			if shot.StartFrame != "" && shot.EndFrame != "" && shot.StartFrame != shot.EndFrame {
				mid := e.Start + e.Duration/2
				still("in", shot.StartFrame, e.Start, mid)
				still("out", shot.EndFrame, mid, e.End)
			} else if shot.StartFrame != "" {
				still("in", shot.StartFrame, e.Start, e.End)
			} else {
				still("out", shot.EndFrame, e.Start, e.End)
			}
		}
		// Attaching a design to footage does not make that footage disposable.
		// Only mark an actual rendered card used as the shot's picture.
		if shot.EndCard != "" && seg.VideoID != "" {
			a := projectAsset(p, p.Items[shot.EndCard])
			if a.Render != nil && a.Render.VideoID == seg.VideoID {
				seg.Branding = &stitch.BrandingRef{Role: "end_card", ProjectID: p.ID, ItemID: shot.EndCard, Version: p.Revision, AudioMode: a.AudioMode}
			}
		}
		d.Segments = append(d.Segments, seg)
		d.AudioMarkers = append(d.AudioMarkers, stitch.AudioMarker{ID: "shot~" + seg.ID, Kind: "section", TimeUS: e.Start, EndUS: e.End, Label: fmt.Sprintf("%02d · %s", e.Number, e.Name)})
		if err := storyAudio(p, &d, "Effects", shot.Sound, "sfx~"+seg.ID, e.Start, e.Duration, shot.SFXIn, nil); err != nil {
			return d, err
		}
		if err := storyAudio(p, &d, "Dialogue", shot.Voice, "voice~"+seg.ID, e.Start, e.Duration, 0, nil); err != nil {
			return d, err
		}
		if err := storyAudio(p, &d, "Cue", shot.Music, "cue~"+seg.ID, e.Start, e.Duration, 0, nil); err != nil {
			return d, err
		}
		if shot.EndCard != "" {
			card := p.Items[shot.EndCard]
			if !storyApproved(card) {
				return d, fmt.Errorf("approve %s before attaching it to the cut", card.Name)
			}
			if graphic := storyText(card.Data, "image_id"); graphic != "" && seg.Branding == nil {
				d.Overlays = append(d.Overlays, stitch.Overlay{ID: "card~" + seg.ID, Kind: "image", AssetID: graphic, StartUS: e.Start, EndUS: e.End, Width: float64(d.Width), Height: float64(d.Height), Visible: true, Opacity: 1, Z: 1})
			}
			if seg.Branding == nil || seg.Branding.AudioMode != "included" {
				if err := storyAudio(p, &d, "End card", storyText(card.Data, "music_id"), "cardmusic~"+seg.ID, e.Start, e.Duration, 0, nil); err != nil {
					return d, err
				}
			}
			if seg.Branding == nil {
				if err := applyEndCard(p, shot.EndCard, e.Start, e.End, &d); err != nil {
					return d, err
				}
			}
		}
		if shot.TypeText != "" {
			o := stitch.Overlay{ID: "type~" + seg.ID, Kind: "text", Text: shot.TypeText, StartUS: e.Start, EndUS: e.End, Visible: true, Opacity: 1, Color: shot.TypeColor, FontSize: shot.TypeSize, Z: 5}
			if o.Color == "" {
				o.Color = "#ffffff"
			}
			if o.FontSize == 0 {
				o.FontSize = 50
			}
			// Stitch's interpolated keyframes are reserved for picture censors.
			// Emit independent holds for text so every pose stays editable.
			if len(shot.TypeKeys) == 0 {
				d.Overlays = append(d.Overlays, o)
			}
			for j, k := range shot.TypeKeys {
				pose := o
				pose.ID += fmt.Sprintf("~%d", j)
				pose.StartUS = e.Start + k.AtUS
				if j+1 < len(shot.TypeKeys) {
					pose.EndUS = e.Start + shot.TypeKeys[j+1].AtUS
				}
				pose.X, pose.Y = k.X, k.Y
				d.Overlays = append(d.Overlays, pose)
			}
		}
		text := strings.TrimSpace(strings.Join([]string{shot.Dialogue, shot.Narration, shot.Lyrics}, "\n"))
		if text != "" && len(shot.LyricIDs) == 0 {
			style := b.Style
			if shot.Caption != nil {
				style = *shot.Caption
			}
			style.WordHighlight = false
			d.Captions = append(d.Captions, stitch.Caption{ID: "caption~" + seg.ID, SegmentID: seg.ID, Text: text, StartUS: e.Start, EndUS: e.End, Style: style})
		}
	}
	for _, l := range q.Lines {
		if l.Start < 0 || l.End > q.Duration || l.End <= l.Start || l.Text == "" {
			continue
		}
		c := stitch.Caption{ID: "line~" + l.ID, Text: l.Text, StartUS: l.Start, EndUS: l.End, Style: b.Style, Words: l.Words}
		if len(l.Words) > 0 {
			c.Alignment = "valid"
		} else {
			c.Style.WordHighlight = false
		}
		d.Captions = append(d.Captions, c)
	}
	for j, m := range q.Markers {
		if len(d.AudioMarkers) == 4000 {
			break
		}
		kind := m.Kind
		switch kind {
		case "beat", "downbeat", "section", "loudness", "hit":
		default:
			kind = "hit"
		}
		end := min(m.End, q.Duration)
		if end <= m.Time {
			end = 0
		}
		d.AudioMarkers = append(d.AudioMarkers, stitch.AudioMarker{ID: fmt.Sprintf("map~%d", j), Kind: kind, Label: m.Label, TimeUS: m.Time, EndUS: end, Value: m.Value})
	}
	return d, stitch.Validate(d)
}

func storyStitch(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	var in struct {
		ID       string `json:"board_id"`
		Revision int64  `json:"expected_revision"`
		Animatic bool   `json:"animatic"`
		Branch   string `json:"branch"`
	}
	if err := storyRead(a, &in); err != nil {
		return Result{}, err
	}
	if in.Revision != p.Revision {
		return Result{}, ErrConflict
	}
	q, err := resolveStory(p, in.ID)
	if err != nil {
		return Result{}, err
	}
	if !q.Approved && !in.Animatic {
		return Result{}, fmt.Errorf("approve the board and each shot first, or request an animatic")
	}
	d, err := storyDocument(p, in.ID, q)
	if err != nil {
		return Result{}, err
	}
	if in.Animatic {
		d.Title += " · Animatic"
	}
	if in.Branch != "" {
		d.Title += " · " + in.Branch
	}
	images := map[string][]byte{}
	total := 0
	for _, o := range d.Overlays {
		if o.Kind != "image" || images[o.AssetID] != nil {
			continue
		}
		data, e := visualImage(ctx, s, p, o.AssetID)
		if e != nil {
			return Result{}, fmt.Errorf("shot guide %s: %w", o.ID, e)
		}
		total += len(data)
		if total > 128<<20 {
			return Result{}, fmt.Errorf("stills exceed 128 MiB; split this board into scenes")
		}
		images[o.AssetID] = data
	}
	return saveStoryDocument(ctx, s, p, d, images, in.ID, q.Notes)
}
func saveStoryDocument(ctx context.Context, s Service, p Project, d stitch.Document, images map[string][]byte, key string, notes []storyNote) (Result, error) {
	if len(d.Title) > 200 {
		return Result{}, fmt.Errorf("Stitch title exceeds 200 bytes")
	}
	dir := poster.ExportsDir()
	if s.AllowVideo != nil {
		for _, seg := range d.Segments {
			if seg.VideoID != "" && !s.AllowVideo(seg.VideoID) {
				return Result{}, ErrMissing
			}
		}
		for _, track := range d.Tracks {
			for _, c := range track.Clips {
				if !s.AllowVideo(c.VideoID) {
					return Result{}, ErrMissing
				}
			}
		}
	}
	recipe, err := json.Marshal([]any{"production", p.ID, key, p.Revision, d})
	if err != nil {
		return Result{}, err
	}
	id := pgtype.UUID{Bytes: uuid.NewSHA1(s.UserID.Bytes, recipe), Valid: true}
	snap, err := stitch.NewStore(s.DB).CreateProduction(ctx, s.UserID, id, s.Actor, d, images, dir)
	if err != nil {
		return Result{}, err
	}
	return Result{Value: map[string]any{"stitch_id": id.String(), "stitch_revision": snap.Revision, "web_path": "/stitch/" + id.String(), "duration_us": stitch.DocumentEndUS(snap.Document), "notes": notes}}, nil
}
func storyReplace(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	var in struct {
		ID            string `json:"stitch_id"`
		Segment       string `json:"segment_id"`
		Video         string `json:"video_id"`
		SeparateAudio bool   `json:"separate_audio"`
		SourceIn      int64  `json:"source_in_us"`
		Revision      *int64 `json:"stitch_revision"`
		Commit        bool   `json:"commit"`
		Key           string `json:"operation_key"`
	}
	if err := storyRead(a, &in); err != nil {
		return Result{}, err
	}
	if in.Video == "" || in.Segment == "" || in.Revision == nil || in.Commit && (in.Key == "" || len(in.Key) > 200) {
		return Result{}, fmt.Errorf("segment_id, video_id and stitch_revision required; add operation_key to commit")
	}
	id, err := projectID(in.ID)
	if err != nil {
		return Result{}, err
	}
	source, err := storyVideo(p, in.Video)
	if err != nil {
		return Result{}, err
	}
	if s.AllowVideo != nil && !s.AllowVideo(source) {
		return Result{}, ErrMissing
	}
	ops := []stitch.Operation{{Type: "conform_shot", TargetID: in.Segment, Segment: &stitch.Segment{VideoID: source, SourceInUS: in.SourceIn}}}
	shotID, _, _ := strings.Cut(in.Segment, "~")
	var shot storyShot
	_ = storyRead(p.Items[shotID].Data, &shot)
	if in.SeparateAudio || p.Items[in.Video].Kind == "take" || (shot.Video == in.Video && (shot.SeparateAudio || shot.TakeID != "")) {
		ops[0].Kind = "separate_audio"
	}
	store := stitch.NewStore(s.DB)
	var r stitch.Result
	if in.Commit {
		r, err = store.Commit(ctx, s.UserID, id, *in.Revision, in.Key, s.Actor, "Replace storyboard footage", ops)
	} else {
		r, err = store.DryRun(ctx, s.UserID, id, *in.Revision, ops)
	}
	if err != nil {
		return Result{}, err
	}
	out := map[string]any{"changed_ids": r.ChangedIDs, "committed": in.Commit, "duration_us": stitch.DocumentEndUS(r.Document), "web_path": "/stitch/" + id.String()}
	if in.Commit {
		out["stitch_revision"] = r.Revision
	} else {
		out["stitch_revision"] = *in.Revision
	}
	for _, seg := range r.Document.Segments {
		if seg.ID == in.Segment {
			out["segment"] = seg
		}
	}
	return Result{Value: out}, nil
}
