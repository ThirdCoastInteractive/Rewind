package encode

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

// canonicalLegacySegments adapts an immutable render snapshot to the legacy
// encoder input.  It deliberately uses only fields in the snapshot; in
// particular, clip IDs are not retained as a cue to reload mutable clip rows.
func canonicalLegacySegments(snapshot stitch.RenderSnapshot) ([]stitchSegmentJSON, error) {
	if len(snapshot.Resolved) == 0 {
		return nil, fmt.Errorf("canonical render snapshot has no segments")
	}
	out := make([]stitchSegmentJSON, 0, len(snapshot.Resolved))
	for i, resolved := range snapshot.Resolved {
		if resolved.DurationUS <= 0 {
			return nil, fmt.Errorf("segment %q has invalid duration", resolved.ID)
		}
		var segment stitchSegmentJSON
		segment.SegmentID = resolved.ID
		segment.TimelineStartUS = resolved.StartUS
		switch resolved.Type {
		case "gap":
			segment = stitchSegmentJSON{Type: "title", Duration: seconds(resolved.DurationUS), BgColor: "#000000", SegmentID: resolved.ID, TimelineStartUS: resolved.StartUS}
		case "title":
			if err := decodeLegacySegment(resolved.Legacy, &segment); err != nil {
				return nil, fmt.Errorf("title segment %q: %w", resolved.ID, err)
			}
			segment.Type = "title"
			segment.Duration = seconds(resolved.DurationUS)
			if strings.TrimSpace(segment.Text) == "" {
				segment.Text = resolved.Text
			}
			if segment.BgColor == "" {
				segment.BgColor = "#000000"
			}
			if segment.TextColor == "" {
				segment.TextColor = "#ffffff"
			}
			if segment.Font == "" {
				segment.Font = "Tomorrow"
			}
			if segment.FontSize <= 0 {
				segment.FontSize = 96
			}
			if segment.Position == "" {
				segment.Position = "center"
			}
		case "clip", "video":
			if resolved.VideoID == "" {
				return nil, fmt.Errorf("segment %q has no video_id", resolved.ID)
			}
			if len(resolved.Legacy) > 0 {
				if err := decodeLegacySegment(resolved.Legacy, &segment); err != nil {
					return nil, fmt.Errorf("clip segment %q: %w", resolved.ID, err)
				}
			}
			segment.Type = "video"
			segment.VideoID = resolved.VideoID
			segment.ClipID = "" // never let the legacy worker reread a mutable clip
			segment.StartTs = seconds(resolved.SourceInUS)
			segment.EndTs = seconds(resolved.SourceInUS + resolved.DurationUS)
			segment.Duration = seconds(resolved.DurationUS)
		case "stitch":
			if err := decodeLegacySegment(resolved.Legacy, &segment); err != nil && len(resolved.Legacy) > 0 {
				return nil, fmt.Errorf("stitch segment %q: %w", resolved.ID, err)
			}
			segment.Type = "stitch"
			segment.ExportJobID = resolved.ExportJobID
			segment.StartTs = seconds(resolved.SourceInUS)
			segment.EndTs = seconds(resolved.SourceInUS + resolved.DurationUS)
			segment.Duration = seconds(resolved.DurationUS)
		default:
			return nil, fmt.Errorf("unsupported canonical segment type %q", resolved.Type)
		}
		if err := applyCanonicalLook(&segment, resolved, snapshot); err != nil {
			return nil, err
		}
		if speed := canonicalSegmentSpeed(snapshot, resolved.ID); speed != 0 && speed != 1 {
			segment.Speed = jsnum.F(speed)
		}
		if resolved.Transition != nil {
			tr, ok := canonicalTransitionJSON(i, snapshot.Resolved)
			if ok {
				raw, err := json.Marshal(tr)
				if err != nil {
					return nil, fmt.Errorf("segment %q transition: %w", resolved.ID, err)
				}
				segment.RawTransition = raw
			}
		}
		segment.Layout = resolved.Layout
		if converted := encoderCrops(resolved.Crops); len(converted) > 0 {
			segment.Crops = converted
		}
		if converted := encoderShots(resolved.Shots); len(converted) > 0 {
			segment.Shots = converted
		}
		segment.ClipStartUS = resolved.ClipStartUS
		// GainDB is canonical state. Always assign it, including unity (zero),
		// so a stale legacy gain cannot override an explicit reset to 0 dB.
		// The project gain is a master trim applied to every segment.
		if resolved.GainDBSet || resolved.GainDB != 0 {
			segment.GainDb = jsnum.F(resolved.GainDB)
		}
		segment.GainDb = jsnum.F(float64(segment.GainDb) + snapshot.Document.Settings.AudioGain)
		applyCanonicalSound(&segment, resolved, snapshot)
		out = append(out, segment)
	}
	return out, nil
}

func decodeLegacySegment(raw json.RawMessage, dst *stitchSegmentJSON) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return err
	}
	var envelope struct {
		Crops       json.RawMessage `json:"crops"`
		FilterStack json.RawMessage `json:"filter_stack"`
	}
	var meta struct {
		Crops       json.RawMessage `json:"crops"`
		FilterStack json.RawMessage `json:"filter_stack"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return err
	}
	if nested, ok := rawObject(raw, "legacy_metadata"); ok {
		if err := json.Unmarshal(nested, &meta); err != nil {
			return fmt.Errorf("legacy_metadata: %w", err)
		}
	}
	if len(meta.Crops) > 0 && string(meta.Crops) != "null" {
		if err := json.Unmarshal(meta.Crops, &dst.Crops); err != nil {
			return fmt.Errorf("crops: %w", err)
		}
	} else if len(envelope.Crops) > 0 && string(envelope.Crops) != "null" {
		if err := json.Unmarshal(envelope.Crops, &dst.Crops); err != nil {
			return fmt.Errorf("crops: %w", err)
		}
	}
	filters := meta.FilterStack
	if len(filters) == 0 || string(filters) == "null" {
		filters = envelope.FilterStack
	}
	if len(filters) > 0 && string(filters) != "null" {
		if err := json.Unmarshal(filters, &dst.Filters); err != nil {
			return fmt.Errorf("filter_stack: %w", err)
		}
	}
	return nil
}

func rawObject(raw json.RawMessage, key string) (json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil, false
	}
	v, ok := obj[key]
	return v, ok
}

func seconds(us int64) jsnum.F { return jsnum.F(float64(us) / 1e6) }

// canonicalTransitionJSON maps a model transition onto the encoder overlap.
// The first segment fades in from black and does not consume an overlap.
// Equal fade_black halves pass Out+In as the xfade duration. A legacy
// fade_black whose overlap is still DurationUS keeps that overlap.
func canonicalTransitionJSON(index int, resolved []stitch.ResolvedRenderSegment) (stitchTransitionJSON, bool) {
	if index < 0 || index >= len(resolved) || resolved[index].Transition == nil {
		return stitchTransitionJSON{}, false
	}
	tr := resolved[index].Transition
	if index == 0 {
		in := tr.FadeInUS()
		if in <= 0 {
			return stitchTransitionJSON{}, false
		}
		return stitchTransitionJSON{Type: tr.Kind, In: seconds(in)}, true
	}
	prev := resolved[index-1]
	over := prev.StartUS + prev.DurationUS - resolved[index].StartUS
	if tr.Kind == stitch.TransitionFadeBlack {
		if tr.OutUS == 0 && tr.InUS == 0 && over == tr.SpanUS() && tr.SpanUS() != tr.DurationUS {
			half := seconds(tr.DurationUS)
			return stitchTransitionJSON{Type: tr.Kind, Duration: seconds(over), Out: half, In: half}, true
		}
		if tr.OutUS > 0 || tr.InUS > 0 {
			span := tr.SpanUS()
			dur := span
			if over == span {
				dur = over
			}
			return stitchTransitionJSON{Type: tr.Kind, Duration: seconds(dur), Out: seconds(tr.FadeOutUS()), In: seconds(tr.FadeInUS())}, true
		}
		dur := tr.DurationUS
		if over == tr.DurationUS {
			dur = over
		}
		return stitchTransitionJSON{Type: tr.Kind, Duration: seconds(dur)}, true
	}
	return stitchTransitionJSON{Type: tr.Kind, Duration: seconds(tr.DurationUS)}, true
}

func canonicalSegmentSpeed(snapshot stitch.RenderSnapshot, id string) float64 {
	for _, segment := range snapshot.Document.Segments {
		if segment.ID == id {
			return segment.Speed
		}
	}
	return 0
}

func segmentSpeedMap(doc stitch.Document) map[string]float64 {
	speeds := make(map[string]float64, len(doc.Segments))
	for _, segment := range doc.Segments {
		if segment.Speed != 0 && segment.Speed != 1 {
			speeds[segment.ID] = segment.Speed
		}
	}
	return speeds
}

// applyCanonicalLook puts the segment grade on that segment's filter list.
// Nil inherits the project look. A present look, including an empty one,
// replaces it. Titles and gaps cannot store a look, so they inherit.
func applyCanonicalLook(segment *stitchSegmentJSON, resolved stitch.ResolvedRenderSegment, snapshot stitch.RenderSnapshot) error {
	if segment == nil {
		return nil
	}
	look := inheritedPictureLook(resolved, snapshot)
	if look == nil {
		return nil
	}
	specs, err := look.Specs()
	if err != nil {
		return fmt.Errorf("segment %q look: %w", resolved.ID, err)
	}
	if len(specs) == 0 {
		return nil
	}
	segment.Filters = append(segment.Filters, specs...)
	return nil
}

func inheritedPictureLook(resolved stitch.ResolvedRenderSegment, snapshot stitch.RenderSnapshot) *stitch.PictureLook {
	if resolved.Type != "title" && resolved.Type != "gap" {
		for _, segment := range snapshot.Document.Segments {
			if segment.ID != resolved.ID {
				continue
			}
			if segment.Look != nil {
				return segment.Look
			}
			break
		}
	}
	return snapshot.Document.Settings.Picture
}

func sliceCanonicalResolved(in []stitch.ResolvedRenderSegment, start, end int64, speeds ...map[string]float64) ([]stitch.ResolvedRenderSegment, error) {
	if end <= start {
		return nil, fmt.Errorf("invalid render range")
	}
	out := make([]stitch.ResolvedRenderSegment, 0, len(in))
	for _, r := range in {
		segEnd := r.StartUS + r.DurationUS
		lo, hi := r.StartUS, segEnd
		if lo < start {
			lo = start
		}
		if hi > end {
			hi = end
		}
		if hi <= lo {
			continue
		}
		copy := r
		if r.AudioSplit {
			split, in, outUS := stitch.ClipSplitAudio(true, r.AudioInUS, r.AudioOutUS, r.SourceInUS, r.StartUS, start, end)
			copy.AudioSplit = split
			copy.AudioInUS = in
			copy.AudioOutUS = outUS
		}
		if r.Type == "clip" || r.Type == "video" || r.Type == "stitch" {
			delta := lo - r.StartUS
			if copy.ClipStartUS == 0 && len(copy.Shots) > 0 {
				copy.ClipStartUS = r.SourceInUS
			}
			speed := 1.0
			if len(speeds) > 0 {
				if v, ok := speeds[0][r.ID]; ok && v > 0 {
					speed = v
				}
			}
			copy.SourceInUS += int64(math.Round(float64(delta) * speed))
		}
		copy.StartUS = lo - start
		copy.DurationUS = hi - lo
		if len(out) == 0 && copy.Transition != nil && r.StartUS != 0 {
			// A later segment whose predecessor fell outside this window is not a fade-in.
			copy.Transition = nil
		} else if len(out) == 0 && copy.Transition != nil && r.StartUS == 0 && lo > r.StartUS {
			fadeEnd := r.StartUS + copy.Transition.FadeInUS()
			if lo >= fadeEnd {
				copy.Transition = nil
			} else {
				remain := fadeEnd - lo
				tr := *copy.Transition
				tr.OutUS = 0
				tr.DurationUS = remain
				if tr.Kind == stitch.TransitionFadeBlack {
					tr.InUS = remain
				}
				copy.Transition = &tr
			}
		}
		if copy.Transition != nil && copy.Transition.DurationUS > copy.DurationUS {
			if len(out) == 0 && r.StartUS == 0 {
				tr := *copy.Transition
				tr.OutUS = 0
				tr.DurationUS = copy.DurationUS
				if tr.Kind == stitch.TransitionFadeBlack {
					tr.InUS = copy.DurationUS
				}
				copy.Transition = &tr
			} else {
				copy.Transition = nil
			}
		}
		out = append(out, copy)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("render range contains no segments")
	}
	return out, nil
}

// Read the entire affected slice for a reverse, hold, or animated treatment,
// then crop the program back to the requested window before drawing captions.
func sliceCanonicalWindow(snapshot *stitch.RenderSnapshot, start, end int64) (int64, int64, error) {
	readStart, readEnd := start, end
	projectEnd := max(snapshot.Timeline.DurationUS, stitch.DocumentEndUS(snapshot.Document))
	for _, e := range snapshot.Document.Effects {
		if e.EndUS > start && e.StartUS < end {
			readStart = min(readStart, e.StartUS)
			readEnd = max(readEnd, min(e.EndUS, projectEnd))
		}
	}
	resolved, err := sliceCanonicalResolved(snapshot.Resolved, readStart, readEnd, segmentSpeedMap(snapshot.Document))
	if err != nil {
		return 0, 0, err
	}
	snapshot.Resolved = resolved
	if readStart != start || readEnd != end {
		snapshot.EffectTrimStartUS = start - readStart
		snapshot.EffectTrimDurationUS = end - start
	}
	graphics := stitch.Document{Captions: snapshot.Document.Captions, Overlays: snapshot.Document.Overlays}
	snapshot.Document.Captions, snapshot.Document.Overlays = nil, nil
	snapshot.Document = rebaseCanonicalDocument(snapshot.Document, readStart, readEnd)
	// Resolve the override on this local copy before clipping. A window
	// entirely between words must not have highlighting forced back on.
	if snapshot.Options.HasWordHighlightOverride() {
		graphics, _ = applyCanonicalWordHighlight(graphics, snapshot.Options)
		snapshot.Options.WordHighlight, snapshot.Options.WordHighlightSet = false, false
	}
	graphics = rebaseCanonicalDocument(graphics, start, end)
	snapshot.Document.Captions, snapshot.Document.Overlays = graphics.Captions, graphics.Overlays
	return readStart, readEnd, nil
}

// windowCaption keeps the edited text intact and only includes measured
// words that overlap both the caption and the requested half-open window.
func windowCaption(c stitch.Caption, start, end int64) (stitch.Caption, bool) {
	lo, hi := max(c.StartUS, start), min(c.EndUS, end)
	if hi <= lo {
		return stitch.Caption{}, false
	}
	hasMeasuredWord := false
	words := make([]stitch.Word, 0, len(c.Words))
	for _, word := range c.Words {
		if word.Text != "" && word.StartUS >= c.StartUS && word.EndUS <= c.EndUS && word.EndUS > word.StartUS {
			hasMeasuredWord = true
		}
		word.StartUS = max(word.StartUS, lo) - start
		word.EndUS = min(word.EndUS, hi) - start
		if word.EndUS > word.StartUS {
			words = append(words, word)
		}
	}
	// During an aligned pause the cue is still visible, but no word is
	// active. Keep genuinely unaligned cues subject to normal validation.
	if len(words) == 0 && c.Alignment == "valid" && hasMeasuredWord {
		c.Style.WordHighlight = false
	}
	c.StartUS, c.EndUS = lo-start, hi-start
	c.Words = words
	return c, true
}

func rebaseCanonicalDocument(d stitch.Document, start, end int64) stitch.Document {
	// A snapshot copy shares its backing arrays with the original project.
	// Limit capacity so appends cannot overwrite later previews or exports.
	effects := d.Effects[:0:0]
	for _, effect := range d.Effects {
		if effect.StartUS >= end || effect.EndUS <= start {
			continue
		}
		effect.StartUS = max(start, effect.StartUS) - start
		effect.EndUS = min(end, effect.EndUS) - start
		effects = append(effects, effect)
	}
	d.Effects = effects
	segments := d.Segments[:0:0]
	for _, segment := range d.Segments {
		segmentEnd := segment.StartUS + segment.DurationUS
		if segmentEnd <= start || segment.StartUS >= end {
			continue
		}
		if segment.AudioSplit {
			split, in, outUS := stitch.ClipSplitAudio(true, segment.AudioInUS, segment.AudioOutUS, segment.SourceInUS, segment.StartUS, start, end)
			segment.AudioSplit = split
			segment.AudioInUS = in
			segment.AudioOutUS = outUS
		}
		if segment.StartUS < start {
			delta := start - segment.StartUS
			speed := segment.Speed
			if speed == 0 {
				speed = 1
			}
			if segment.Type == "video" || ((segment.Type == "clip" || segment.Type == "stitch") && speed != 1) {
				segment.SourceInUS += int64(math.Round(float64(delta) * speed))
			}
			segment.StartUS = start
		}
		if segmentEnd > end {
			segmentEnd = end
		}
		segment.DurationUS = segmentEnd - segment.StartUS
		segment.StartUS -= start
		segments = append(segments, segment)
	}
	d.Segments = segments
	var captions []stitch.Caption
	for _, caption := range d.Captions {
		if clipped, ok := windowCaption(caption, start, end); ok {
			captions = append(captions, clipped)
		}
	}
	d.Captions = captions
	var overlays []stitch.Overlay
	for _, o := range d.Overlays {
		if o.EndUS > start && o.StartUS < end {
			overlays = append(overlays, windowOverlay(o, start, end))
		}
	}
	d.Overlays = overlays
	marks := make([]stitch.CensorMark, 0, len(d.CensorMarks))
	for _, mark := range d.CensorMarks {
		if mark.EndUS <= start || mark.StartUS >= end {
			continue
		}
		if mark.StartUS < start {
			mark.StartUS = start
		}
		if mark.EndUS > end {
			mark.EndUS = end
		}
		mark.StartUS -= start
		mark.EndUS -= start
		if mark.EndUS <= mark.StartUS {
			continue
		}
		marks = append(marks, mark)
	}
	d.CensorMarks = marks
	d.Tracks = clipTracks(d.Tracks, start, end)
	return d
}

func clipTracks(tracks []stitch.Track, start, end int64) []stitch.Track {
	out := make([]stitch.Track, 0, len(tracks))
	for _, track := range tracks {
		clips := make([]stitch.TrackClip, 0, len(track.Clips))
		for _, clip := range track.Clips {
			clipEnd := clip.StartUS + clip.DurationUS
			if clipEnd <= start || clip.StartUS >= end {
				continue
			}
			cut := int64(0)
			if clip.StartUS < start {
				cut = start - clip.StartUS
				clip.SourceInUS += cut
				clip.StartUS = start
			}
			if clipEnd > end {
				clipEnd = end
			}
			newDuration := clipEnd - clip.StartUS
			clip.Volume = stitch.TrimAutomation(clip.Volume, cut, newDuration)
			if clip.EQ != nil {
				eq := *clip.EQ
				eq.Bands = slices.Clone(eq.Bands)
				clip.EQ = &eq
				for i := range clip.EQ.Bands {
					clip.EQ.Bands[i].Gain = stitch.TrimAutomation(clip.EQ.Bands[i].Gain, cut, newDuration)
				}
			}
			clip.DurationUS = newDuration
			clip.StartUS -= start
			clips = append(clips, clip)
		}
		track.Clips = clips
		out = append(out, track)
	}
	return out
}

// applyCanonicalSound copies a split sound range and bakes hand-placed bleeps.
// Tone, pitch, and silence filters are audio-local. Clip mode keeps the uploaded bed
// only when the segment sound is still locked to the picture.
func applyCanonicalSound(segment *stitchSegmentJSON, resolved stitch.ResolvedRenderSegment, snapshot stitch.RenderSnapshot) {
	if segment == nil {
		return
	}
	segment.AudioSplit = false
	segment.AudioStartTs = 0
	segment.AudioEndTs = 0
	segment.AudioAtUS = 0
	segment.ManualCensorSpans = nil
	if resolved.Type == "gap" {
		return
	}
	if resolved.AudioSplit && resolved.AudioOutUS > resolved.AudioInUS {
		segment.AudioSplit = true
		segment.AudioStartTs = seconds(resolved.AudioInUS)
		segment.AudioEndTs = seconds(resolved.AudioOutUS)
		segment.AudioAtUS = resolved.StartUS + (resolved.AudioInUS - resolved.SourceInUS)
	}
	mode, hz, pitch := canonicalCensorChoice(snapshot)
	origin := resolved.StartUS
	windowEnd := resolved.StartUS + resolved.DurationUS
	if segment.AudioSplit {
		origin = segment.AudioAtUS
		windowEnd = origin + (resolved.AudioOutUS - resolved.AudioInUS)
	}
	var spans []censor.Span
	for _, mark := range snapshot.Document.CensorMarks {
		lo, hi := mark.StartUS, mark.EndUS
		if lo < origin {
			lo = origin
		}
		if hi > windowEnd {
			hi = windowEnd
		}
		if hi <= lo {
			continue
		}
		spans = append(spans, censor.Span{Start: float64(lo-origin) / 1e6, End: float64(hi-origin) / 1e6, Word: mark.Label, Kind: "mark"})
	}
	if len(spans) == 0 {
		return
	}
	// Layout keyframes split the picture into pieces. Keep a single sound
	// range so each mark runs once on the original segment clock, including
	// marks that cross a camera change. Preserve explicit audio edits.
	if !segment.AudioSplit && resolved.Layout != nil && len(resolved.Layout.Keyframes) > 0 {
		segment.AudioSplit = true
		segment.AudioStartTs = seconds(resolved.SourceInUS)
		segment.AudioEndTs = seconds(resolved.SourceInUS + resolved.DurationUS)
		segment.AudioAtUS = resolved.StartUS
	}
	if mode == "clip" && !resolved.AudioSplit {
		segment.ManualCensorSpans = spans
		return
	}
	if mode == "silence" {
		if f := censor.SilenceFilter(spans); f != "" {
			segment.AudioFilters = append(segment.AudioFilters, f)
		}
		return
	}
	if mode == "pitch" {
		if f := censor.PitchFilter(spans, pitch); f != "" {
			segment.AudioFilters = append(segment.AudioFilters, f)
		}
		return
	}
	if f := censor.ToneFilter(spans, hz); f != "" {
		segment.AudioFilters = append(segment.AudioFilters, f)
	}
}

func canonicalCensorChoice(snapshot stitch.RenderSnapshot) (string, float64, float64) {
	mode := snapshot.Timeline.CensorMode
	hz := snapshot.Timeline.CensorToneHz
	// The timeline stores the mode and tone. Pitch lives on the options that
	// produced that mode, then on the project settings.
	pitch, havePitch := censorPitch(snapshot.Options.Censor)
	if !havePitch {
		pitch, havePitch = censorPitch(snapshot.Document.Settings.Censor)
	}
	if mode == "" && snapshot.Options.Censor != nil && snapshot.Options.Censor.Enabled {
		mode = snapshot.Options.Censor.Mode
		hz = snapshot.Options.Censor.ToneHz
	}
	if mode == "" && snapshot.Document.Settings.Censor != nil && snapshot.Document.Settings.Censor.Enabled {
		mode = snapshot.Document.Settings.Censor.Mode
		hz = snapshot.Document.Settings.Censor.ToneHz
	}
	if mode == "" {
		mode = "tone"
	}
	if hz <= 0 {
		hz = 1000
	}
	if mode != "pitch" {
		return mode, hz, 0
	}
	if !havePitch || pitch == 0 || math.IsNaN(pitch) || math.IsInf(pitch, 0) || pitch < 0.5 || pitch > 2 {
		pitch = 0.75
	}
	return mode, hz, pitch
}

func censorPitch(options *censor.Options) (float64, bool) {
	if options == nil || options.Mode != "pitch" {
		return 0, false
	}
	return options.Pitch, true
}
