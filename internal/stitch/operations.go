package stitch

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
)

type Operation struct {
	// LengthFrames gives upsert_effect an alternative to its project end time.
	LengthFrames     int                   `json:"length_frames,omitempty"`
	TeaserCaption    *TeaserCaptionOptions `json:"teaser_caption,omitempty"`
	Type             string                `json:"type"`
	TargetID         string                `json:"target_id,omitempty"`
	IDs              []string              `json:"ids,omitempty"`
	BeforeID         string                `json:"before_id,omitempty"`
	DeltaUS          int64                 `json:"delta_us,omitempty"`
	DeltaX           float64               `json:"delta_x,omitempty"`
	DeltaY           float64               `json:"delta_y,omitempty"`
	StartUS          int64                 `json:"start_us,omitempty"`
	EndUS            int64                 `json:"end_us,omitempty"`
	Segment          *Segment              `json:"segment,omitempty"`
	Caption          *Caption              `json:"caption,omitempty"`
	Overlay          *Overlay              `json:"overlay,omitempty"`
	Settings         *Settings             `json:"settings,omitempty"`
	Group            *Group                `json:"group,omitempty"`
	Title            string                `json:"title,omitempty"`
	ImportSegmentID  string                `json:"import_segment_id,omitempty"`
	ImportLanguage   string                `json:"import_language,omitempty"`
	ImportedCaptions []Caption             `json:"imported_captions,omitempty"`
	Language         string                `json:"language,omitempty"`
	Captions         []Caption             `json:"captions,omitempty"`
	ModelVersion     string                `json:"model_version,omitempty"`
	Layout           *TeaserLayout         `json:"layout,omitempty"`
	Crops            []CameraCrop          `json:"crops,omitempty"`
	Shots            []CameraShot          `json:"shots,omitempty"`
	Turns            []FollowTurn          `json:"turns,omitempty"`
	MinShot          float64               `json:"min_shot,omitempty"`
	Width            int                   `json:"width,omitempty"`
	Height           int                   `json:"height,omitempty"`
	Ripple           *bool                 `json:"ripple,omitempty"`
	GainDB           *float64              `json:"gain_db,omitempty"`
	MeasuredLUFS     *float64              `json:"measured_lufs,omitempty"`
	Label            string                `json:"label,omitempty"`
	// Transition replaces the segment transition on update_segment.
	// Nil leaves it unchanged. ClearTransition removes it. When both are set, Transition wins.
	Transition *Transition `json:"transition,omitempty"`
	// Look replaces the segment picture treatment on update_segment.
	// Nil leaves it unchanged. A present look replaces the segment look.
	// ClearLook inherits the project picture. When both are set, Look wins.
	// A look on a title or gap fails validation.
	Look *PictureLook `json:"look,omitempty"`
	// ClearLook drops the segment look on update_segment so the segment inherits the project picture.
	ClearLook bool `json:"clear_look,omitempty"`
	// ClearTransition removes the segment transition on update_segment.
	ClearTransition bool `json:"clear_transition,omitempty"`
	// Speed sets the playback rate on update_segment.
	// Nil leaves the rate unchanged. Zero stores normal speed.
	Speed *float64 `json:"speed,omitempty"`
	// SourceInUS sets the source in-point, in microseconds, on update_segment.
	// Nil leaves the trim unchanged. Zero is a real in-point.
	SourceInUS *int64 `json:"source_in_us,omitempty"`
	// DurationUS sets the segment duration, in microseconds, on update_segment.
	// Nil leaves the duration unchanged.
	DurationUS *int64 `json:"duration_us,omitempty"`
	// SegmentStartUS moves this one segment on update_segment, in project microseconds.
	// Nil leaves the timeline start unchanged. Zero is the project start.
	// Neighbors are not moved. JSON start_us on update_segment sets this pointer, including zero.
	// StartUS stays the trim, sound-range, and censor time on other operations.
	SegmentStartUS *int64 `json:"segment_start_us,omitempty"`
	// Kind is audio or video on add_track. On add_track_clip it chooses the lane when track_id is empty.
	Kind string `json:"kind,omitempty"`
	// TrackID is the lane for add_track_clip. Empty uses the first lane of Kind, creating Music or Picture.
	TrackID string `json:"track_id,omitempty"`
	// Clip is the source placed by add_track_clip.
	Clip *TrackClip `json:"clip,omitempty"`
	// ClipPatch changes one track clip. Only set fields are written.
	ClipPatch *TrackClipPatch `json:"clip_patch,omitempty"`
	// Points replace one clip envelope on set_automation. Empty clears that curve.
	Points []AutomationPoint `json:"points,omitempty"`
	// Parameter is volume or eq:0 through eq:7.
	Parameter string `json:"parameter,omitempty"`
	// Mute and Solo change one extra track on set_track. Nil leaves the flag unchanged.
	Mute *bool `json:"mute,omitempty"`
	Solo *bool `json:"solo,omitempty"`
	// EQ overrides one band's type, frequency, Q, or rest gain on set_eq.
	// Zero frequency and Q keep the current value. eq.gain_db, including 0, sets the rest gain and clears that band's curve.
	EQ *EQBand `json:"eq,omitempty"`
	// Duck sets sidechain compression on set_track. Nil leaves the current duck.
	Duck *TrackDuck `json:"duck,omitempty"`
	// ClearDuck removes sidechain compression on set_track.
	ClearDuck bool `json:"clear_duck,omitempty"`
	// BPM starts a manual grid on the first downbeat at start_us. EndBPM
	// is optional and changes the tempo linearly over project time.
	BPM         float64 `json:"bpm,omitempty"`
	EndBPM      float64 `json:"end_bpm,omitempty"`
	BeatsPerBar int     `json:"beats_per_bar,omitempty"`
	// Markers replace audio markers on set_audio_markers.
	Markers []AudioMarker `json:"markers,omitempty"`
}

// MaxExpandedOps bounds both caller batches and database-backed operation expansion.
const MaxExpandedOps = 2000

// CanonicalizeOperationAliases maps public aliases to their canonical operation type.
func CanonicalizeOperationAliases(ops []Operation) []Operation {
	out := append([]Operation(nil), ops...)
	for i := range out {
		if out[i].Type == "teaser_caption" {
			out[i].Type = "style_teaser_captions"
		}
	}
	return out
}

// OperationInfo is one Apply operation. OperationNames is the unknown-type error list.
type OperationInfo struct {
	Type string
	Help string
}

// OperationCatalog is every operation Apply accepts, in error-list order.
var OperationCatalog = []OperationInfo{
	{Type: "conform_shot", Help: "Replace a storyboard segment target_id with segment.video_id at segment.source_in_us. Keep placement, edits, captions and audio routing. Remove its guide frames. Set kind to separate_audio to isolate sound."},
	{Type: "insert_segment", Help: "Insert a segment at its start_us without moving existing items. To replace a segment at the same range, remove it with ripple:false before inserting in the same batch."},
	{Type: "set_canvas", Help: "Set even canvas width and height."},
	{Type: "set_segment_layout", Help: "Set one segment's teaser layout. keyframes change split and crops at segment-relative seconds. Multicam shots still win at encode time."},
	{Type: "set_segment_multicam", Help: "Set crops and shots. Crop x/y are the top-left corner in normalized source coordinates, including inline shot crops. crop_name resolves CameraCrop.Name when crop_id is empty. An inline crop is a keyframe region."},
	{Type: "import_captions", Help: "Import captions onto a segment."},
	{Type: "style_teaser_captions", Help: "Format captions for a vertical teaser; Store.Commit may import source captions first."},
	{Type: "teaser_caption", Help: "Alias for style_teaser_captions."},
	{Type: "request_alignment", Help: "Record a caption alignment request."},
	{Type: "trim_segment", Help: "Trim one segment. start_us is the new in-point and end_us is the new out-point, both microseconds on the segment."},
	{Type: "group_range_trim", Help: "Trim each listed segment to the overlapping project range."},
	{Type: "split_segment", Help: "Split a segment at delta_us. The right piece is inserted after the original. Its id is the original id plus -b, or -b2, -b3, and so on when earlier suffixes are taken. Existing ids are left unchanged. Layout, crops, and shots are copied. A timing link that contains the original also contains the new id when that id is not already in a group."},
	{Type: "follow_speakers", Help: "Build multicam shots from turns carried on the operation. Each shot lasts at least 1.5s unless min_shot is set. Overlapping people use a region named two_shot, or the active shot when that region is absent."},
	{Type: "move_segment", Help: "Move a segment on the timeline."},
	{Type: "move_item", Help: "Move a timeline item."},
	{Type: "reorder_segments", Help: "Reorder a segment before another."},
	{Type: "duplicate_segment", Help: "Duplicate a segment."},
	{Type: "remove_segment", Help: "Remove a segment. ripple defaults to true and closes the hole by moving later segments and their captions left. ripple false leaves the hole; use it when replacing a segment at the same start_us and duration in one batch."},
	{Type: "upsert_caption", Help: "Insert or replace a caption."},
	{Type: "delete_caption", Help: "Delete a caption."},
	{Type: "split_caption", Help: "Split a caption."},
	{Type: "merge_caption", Help: "Merge captions."},
	{Type: "upsert_overlay", Help: "Insert or replace an overlay. kind source_timestamp shows original source time; dead_air totals original source time outside all detected speaker turns on the main sequence. Both use optional text as a label, canvas-pixel geometry and start_us/end_us in project time. Speaker detection must exist before exporting a dead_air layer. A picture effect of blur, pixelate, mosaic, or delogo censors the rectangle, ellipse, or polygon; keyframes move that region in canvas pixels and do not change its size; delogo is a rectangle smear for names, watermarks, and chat."},
	{Type: "delete_overlay", Help: "Delete an overlay."},
	{Type: "move_overlay", Help: "Move an overlay."},
	{Type: "link_timing", Help: "Link items so they move together."},
	{Type: "unlink_timing", Help: "Remove a timing link."},
	{Type: "group_position", Help: "Group items that move in space together."},
	{Type: "ungroup_position", Help: "Remove a position group."},
	{Type: "set_settings", Help: "Replace project settings."},
	{Type: "set_render_settings", Help: "Update project render format, quality, and caption mode without replacing other settings."},
	{Type: "update_segment", Help: "Update a title segment's text and legacy style (font, font_size, text_color, bg_color, position, subtitle). Legacy text replaces the card text, including an empty string. gain_db sets audio gain in dB from -60 to 24 on any segment. 0 is unity. On a clip, video, or stitch segment, transition replaces the transition and clear_transition removes it, look replaces the picture treatment and clear_look inherits the project look, speed sets playback (0 stores normal speed, range 0.25 to 4), and source_in_us and duration_us change the trim (source_in_us 0 is a real trim). segment_start_us, or start_us on this operation, moves that one segment and does not ripple neighbors. Omitted fields stay unchanged. A look on a title or gap fails. Validation rejects a bad overlap, look, or speed."},
	{Type: "normalize_segments", Help: "Set gain_db on each id in ids. An explicit gain_db wins. Otherwise gain is the fixed -14 LUFS target minus measured_lufs. Apply does not read media or measure loudness."},
	{Type: "set_title", Help: "Set the project title."},
	{Type: "set_audio_range", Help: "Set one segment's sound in and out in source microseconds (start_us, end_us). The picture stays. A range equal to the picture clears the split."},
	{Type: "lock_audio", Help: "Clear a split so sound matches the picture."},
	{Type: "split_edit", Help: "Move the sound cut between target_id (outgoing) and the next hard-adjacent segment. delta_us > 0 is an L-cut (sound continues under the next picture). delta_us < 0 is a J-cut (next sound starts under the previous picture). The picture cuts stay. delta_us 0 locks both sides."},
	{Type: "slip_segment", Help: "Move the source picture and sound by delta_us. Timeline position, duration, and any J/L offset stay."},
	{Type: "roll_edit", Help: "Move the picture cut between target_id and the next hard-adjacent segment by delta_us. Sequence duration stays. A split sound range stays in source time. Captions stay."},
	{Type: "slide_segment", Help: "Move target_id by delta_us and give that time to the neighbors. Needs a segment on both sides and hard cuts. The moved segment's source range stays. Captions stay."},
	{Type: "upsert_censor_mark", Help: "Bleep a project-timeline range. start_us and end_us are project microseconds. label is optional and need not be a swear. Silence when project censor mode is silence; otherwise a tone (project tone Hz, default 1 kHz), except clip mode on a non-split segment uses the uploaded sound."},
	{Type: "delete_censor_mark", Help: "Remove a manual censor mark by target_id."},
	{Type: "upsert_effect", Help: "Apply a timed picture effect. kind selects the preset: " + strings.Join(EffectKinds(), ", ") + ". start_us and end_us are project times. Effects occupy nonoverlapping ranges up to 8 seconds (reverse up to 2 seconds). Audio keeps playing. Supply target_id to replace an effect."},
	{Type: "delete_effect", Help: "Remove a picture effect by target_id."},
	{Type: "add_reaction_inset", Help: "Place clip.video_id in the bottom-right corner on a video lane. Set clip.start_us, source_in_us, and duration_us. The clip fits the remaining project time and starts at -60 dB. Use update_track_clip for custom geometry and sound."},
	{Type: "set_cut_transition", Help: "Set the transition into target_id and shift that segment and later cuts to form the overlap. Pass transition with kind and duration_us, or omit transition for a hard cut. Tracks and beat markers keep their project times."},
	{Type: "add_track", Help: "Add an audio or video lane. kind is audio or video. title or label is the lane name; title wins when both are set. target_id is kept when it is not empty. The sequence is unchanged. Mute and solo on extra lanes do not silence or hide the sequence."},
	{Type: "remove_track", Help: "Remove one extra lane and its clips by target_id."},
	{Type: "set_track", Help: "Change one extra lane. title or label renames it when not empty; title wins. mute, solo, gain_db, and duck change only when they are present. gain_db is -60 to 24. duck.from is sequence. duck.threshold_db is -60 to 0, duck.depth_db is 0.5 to 36, duck.attack_ms defaults to 10, and duck.release_ms defaults to 200. clear_duck removes the sidechain. Solo isolates lanes of the same kind."},
	{Type: "add_track_clip", Help: "Place a source on a lane. clip.video_id, start_us, source_in_us, and duration_us are microseconds. track_id chooses the lane. An empty track_id uses the first audio lane, or the first video lane when kind is video, and creates Music or Picture when that lane does not exist. Video geometry is canvas pixels. width and height of 0 fill the frame. opacity 0 is fully visible. Clips on one lane cannot overlap."},
	{Type: "update_track_clip", Help: "Change one track clip by target_id. clip_patch writes only the fields it sets, including gain_db from -60 to 24. Shortening the clip trims automation that falls outside it."},
	{Type: "remove_track_clip", Help: "Remove one track clip by target_id."},
	{Type: "set_automation", Help: "Replace the curve drawn on one track clip. target_id is the clip. parameter volume is decibels from -60 to 24. parameter eq:0 through eq:7 automates that band from -24 to 24. points.time_us may be clip-relative, starting at 0, or project-timeline times that fall inside that clip; timeline times are stored clip-relative. curve from -1 to 1 bends the span toward the next point: 0 is straight, positive bows up, negative bows down. An empty points array clears the curve. The eight bands start at 80 Hz low shelf, peaks at 160, 320, 640, 1280, 2560, and 5120 Hz, and a 10240 Hz high shelf."},
	{Type: "set_eq", Help: "Set one equalizer band's rest gain and clear that band's curve. parameter is eq:0 through eq:7. gain_db or eq.gain_db is from -24 to 24, and an explicit 0 is unity. eq.freq, eq.q, and eq.type override that band when they are set. Zero frequency or Q keeps the current value."},
	{Type: "normalize_track", Help: "Set gain_db on one track, or on one track clip when target_id is a clip. An explicit gain_db wins. Otherwise gain is the fixed -14 LUFS target minus measured_lufs. Apply does not read media or measure loudness."},
	{Type: "set_beat_grid", Help: "Replace sequence beats in [start_us,end_us) with a downbeat at start_us. Supply bpm (20–400), optional end_bpm for a linear tempo change, and beats_per_bar (default 4). kind clear erases beats in that region. Keeps hits, loudness, sections and lane markers."},
	{Type: "set_audio_markers", Help: "Replace stored audio markers. markers use project microseconds. kind is beat, downbeat, hit, loudness, or section. track_id and kind limit which stored markers are replaced. An empty list clears that scope. Loudness values are dBFS samples, not LUFS."},
	{Type: "snap_to_marker", Help: "Move a segment or track-clip edge onto the nearest stored marker. parameter is start or end. kind is beat, downbeat, or hit; beat also accepts downbeats. delta_us is the farthest move in microseconds, and 0 means 500000. The source in-point stays. A move that overlaps another clip is rejected."},
}

// OperationNames joins catalog types for the unknown-operation error.
func OperationNames() string {
	names := make([]string, len(OperationCatalog))
	for i, info := range OperationCatalog {
		names[i] = info.Type
	}
	return strings.Join(names, ", ")
}

// normalizeGain uses an explicit gain_db when it is set. Otherwise it is
// the fixed -14 LUFS target minus measured_lufs.
// The result still has to fall in -60..24. This does not read media.
func normalizeGain(op Operation) (float64, error) {
	if op.GainDB != nil {
		if err := validGainDB(*op.GainDB); err != nil {
			return 0, err
		}
		return *op.GainDB, nil
	}
	if op.MeasuredLUFS == nil {
		return 0, fmt.Errorf("gain_db or measured_lufs required")
	}
	if math.IsNaN(*op.MeasuredLUFS) || math.IsInf(*op.MeasuredLUFS, 0) {
		return 0, fmt.Errorf("measured_lufs must be finite")
	}
	gain := -14.0 - *op.MeasuredLUFS
	if err := validGainDB(gain); err != nil {
		return 0, err
	}
	return gain, nil
}

// UnmarshalJSON keeps a zero start_us on update_segment distinct from an omitted one.
// Other operations leave StartUS as the trim, sound-range, and censor time, so their JSON stays unchanged.
func (op *Operation) UnmarshalJSON(data []byte) error {
	type operationJSON Operation
	var decoded operationJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*op = Operation(decoded)
	if err := captureSegmentGain(op, data); err != nil {
		return err
	}
	if op.Type != "update_segment" || op.SegmentStartUS != nil {
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	start, ok := raw["start_us"]
	if !ok || strings.TrimSpace(string(start)) == "" || strings.TrimSpace(string(start)) == "null" {
		return nil
	}
	var v int64
	if err := json.Unmarshal(start, &v); err != nil {
		return err
	}
	op.SegmentStartUS = &v
	return nil
}

// captureSegmentGain copies segment.gain_db onto the operation when the JSON includes it.
// Segment.GainDB is a bare float, so an explicit 0 has to be read from the raw object.
func captureSegmentGain(op *Operation, data []byte) error {
	if op == nil || op.Type != "update_segment" || op.GainDB != nil {
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	segment, ok := raw["segment"]
	if !ok || !jsonHasNumber(segment, "gain_db") {
		return nil
	}
	var body struct {
		GainDB float64 `json:"gain_db"`
	}
	if err := json.Unmarshal(segment, &body); err != nil {
		return err
	}
	op.GainDB = &body.GainDB
	return nil
}

func jsonHasNumber(object json.RawMessage, key string) bool {
	var raw map[string]json.RawMessage
	if json.Unmarshal(object, &raw) != nil {
		return false
	}
	value, ok := raw[key]
	if !ok {
		return false
	}
	trimmed := bytes.TrimSpace(value)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func updateSegmentPatch(op Operation) bool {
	return op.Transition != nil || op.ClearTransition || op.Look != nil || op.ClearLook || op.Speed != nil || op.SourceInUS != nil || op.DurationUS != nil || op.SegmentStartUS != nil
}

func mediaSegmentType(typ string) bool {
	return typ == "clip" || typ == "video" || typ == "stitch"
}

func applyUpdateSegmentPatch(s *Segment, op Operation) error {
	if op.ClearTransition {
		s.Transition = nil
	}
	if op.Transition != nil {
		tr := clone(*op.Transition)
		s.Transition = &tr
	}
	if op.ClearLook {
		s.Look = nil
	}
	if op.Look != nil {
		look := clone(*op.Look)
		s.Look = &look
	}
	if op.Speed != nil {
		s.Speed = *op.Speed
	}
	if op.SourceInUS != nil {
		s.SourceInUS = *op.SourceInUS
	}
	if op.DurationUS != nil {
		s.DurationUS = *op.DurationUS
	}
	if op.SegmentStartUS != nil {
		s.StartUS = *op.SegmentStartUS
	}
	nonLook := op.Transition != nil || op.ClearTransition || op.Speed != nil || op.SourceInUS != nil || op.DurationUS != nil || op.SegmentStartUS != nil
	// A look on a title or gap must reach Validate. Don't replace that error.
	if nonLook && !mediaSegmentType(s.Type) && op.Look == nil && !op.ClearLook {
		return fmt.Errorf("segment %s: transition, trim, and speed are only supported for media segments", s.ID)
	}
	return nil
}

func Apply(d Document, ops []Operation) (Document, []string, error) {
	return (Snapshot{Document: d}).applyOperations(ops)
}

func (snap Snapshot) applyOperations(ops []Operation) (Document, []string, error) {
	d := snap.Document
	if len(ops) > MaxExpandedOps {
		return d, nil, fmt.Errorf("stitch operation batch exceeds %d operations", MaxExpandedOps)
	}
	b, err := json.Marshal(d)
	if err != nil {
		return d, nil, fmt.Errorf("invalid document: %w", err)
	}
	var n Document
	if err = json.Unmarshal(b, &n); err != nil {
		return d, nil, fmt.Errorf("invalid document: %w", err)
	}
	if err = Validate(n); err != nil {
		return d, nil, err
	}
	ob, err := json.Marshal(ops)
	if err != nil {
		return d, nil, fmt.Errorf("invalid operations: %w", err)
	}
	var ownedOps []Operation
	if err = json.Unmarshal(ob, &ownedOps); err != nil {
		return d, nil, fmt.Errorf("invalid operations: %w", err)
	}
	ownedOps = CanonicalizeOperationAliases(ownedOps)
	changed := map[string]bool{}
	expandedCount := len(ownedOps)
	fail := func(e error) (Document, []string, error) { return d, nil, e }
	findS := func(id string) *Segment {
		for i := range n.Segments {
			if n.Segments[i].ID == id {
				return &n.Segments[i]
			}
		}
		return nil
	}
	findC := func(id string) *Caption {
		for i := range n.Captions {
			if n.Captions[i].ID == id {
				return &n.Captions[i]
			}
		}
		return nil
	}
	findO := func(id string) *Overlay {
		for i := range n.Overlays {
			if n.Overlays[i].ID == id {
				return &n.Overlays[i]
			}
		}
		return nil
	}
	var overlayFonts overlayFontPicker
	for _, op := range ownedOps {
		switch op.Type {
		case "style_teaser_captions":
			if op.TeaserCaption == nil {
				return fail(fmt.Errorf("teaser caption options are required"))
			}
			if strings.TrimSpace(op.ImportSegmentID) != "" {
				return fail(fmt.Errorf("teaser caption source imports must be applied through Store.Commit"))
			}
			formatted, e := StyleTeaserCaptions(n, *op.TeaserCaption)
			if e != nil {
				return fail(e)
			}
			expanded := TeaserCaptionOperationsForDocument(n, formatted)
			expanded = append(expanded, CaptionAlignmentOperations(formatted, *op.TeaserCaption)...)
			expandedCount += len(expanded) - 1
			if expandedCount > MaxExpandedOps {
				return fail(fmt.Errorf("teaser caption operation expansion exceeds %d operations", MaxExpandedOps))
			}
			updated, ids, e := Apply(n, expanded)
			if e != nil {
				return fail(e)
			}
			n = updated
			for _, id := range ids {
				changed[id] = true
			}
		case "conform_shot":
			if err := conformShot(&n, op, changed); err != nil {
				return fail(err)
			}
		case "insert_segment":
			if op.Segment == nil {
				return fail(fmt.Errorf("segment required"))
			}
			seg := clone(*op.Segment)
			if seg.ID == "" {
				seg.ID = newID()
			}
			if findS(seg.ID) != nil {
				return fail(fmt.Errorf("duplicate id"))
			}
			n.Segments = append(n.Segments, seg)
			changed[seg.ID] = true
		case "set_canvas":
			if op.Width < 2 || op.Height < 2 || op.Width > 16384 || op.Height > 16384 || op.Width%2 != 0 || op.Height%2 != 0 {
				return fail(fmt.Errorf("invalid canvas dimensions"))
			}
			n.Width, n.Height = op.Width, op.Height
			changed["canvas"] = true
		case "set_segment_layout":
			s := findS(op.TargetID)
			if s == nil {
				return fail(fmt.Errorf("segment missing"))
			}
			if s.Type == "title" || s.Type == "gap" {
				return fail(fmt.Errorf("layout is only supported for media segments"))
			}
			if err := op.Layout.Validate(); err != nil {
				return fail(err)
			}
			s.Layout = cloneLayout(op.Layout)
			changed[s.ID] = true
		case "set_segment_multicam":
			if op.TargetID == "" {
				return fail(fmt.Errorf("target_id required"))
			}
			s := findS(op.TargetID)
			if s == nil {
				return fail(fmt.Errorf("segment missing"))
			}
			if s.Type == "title" || s.Type == "gap" {
				return fail(fmt.Errorf("multicam is only supported for media segments"))
			}
			crops := clone(op.Crops)
			shots := clone(op.Shots)
			crops, shots, err = resolveCameraShots(crops, shots)
			if err != nil {
				return fail(err)
			}
			if err = validateCameraCrops(crops); err != nil {
				return fail(err)
			}
			if err = validateCameraShots(shots, crops); err != nil {
				return fail(err)
			}
			s.Crops = crops
			s.Shots = shots
			changed[s.ID] = true
		case "import_captions":
			if op.TargetID == "" || len(op.Captions) > 50000 {
				return fail(fmt.Errorf("invalid caption import"))
			}
			if findS(op.TargetID) == nil {
				return fail(fmt.Errorf("segment missing"))
			}
			members := []string{op.TargetID}
			for _, g := range n.TimingLinks {
				if contains(g.Members, op.TargetID) {
					members = append([]string(nil), g.Members...)
					break
				}
			}
			for _, capn := range op.Captions {
				duplicate := false
				for _, old := range n.Captions {
					if old.SegmentID == op.TargetID && capn.SourceVideoID != "" && old.SourceVideoID == capn.SourceVideoID && old.SourceStartUS == capn.SourceStartUS && old.SourceEndUS == capn.SourceEndUS && old.Language == capn.Language {
						duplicate = true
						break
					}
				}
				if duplicate {
					continue
				}
				c := clone(capn)
				c.SegmentID = op.TargetID
				if c.ID == "" {
					c.ID = newID()
				}
				if c.Language == "" {
					c.Language = op.Language
				}
				if c.Alignment == "" {
					c.Alignment = "unaligned"
				}
				n.Captions = append(n.Captions, c)
				members = append(members, c.ID)
				changed[c.ID] = true
			}
			if len(members) > 1 {
				gid := newID()
				// Prepared imports are applied during preview and again at commit.
				// Keep the group identity stable across both applications.
				if op.Group != nil && op.Group.ID != "" {
					gid = op.Group.ID
				}
				for i, g := range n.TimingLinks {
					if contains(g.Members, op.TargetID) {
						gid = g.ID
						n.TimingLinks[i].Members = members
						break
					}
				}
				if !containsGroup(n.TimingLinks, gid) {
					n.TimingLinks = append(n.TimingLinks, Group{ID: gid, Members: members})
				}
				changed[gid] = true
			}
			changed[op.TargetID] = true
		case "request_alignment":
			c := findC(op.TargetID)
			if c == nil {
				return fail(fmt.Errorf("caption missing"))
			}
			// A long source window is split by the alignment client.
			h := sha256.Sum256([]byte(c.ID + "|" + c.SourceVideoID + "|" + fmt.Sprint(c.SourceStartUS) + "|" + fmt.Sprint(c.SourceEndUS) + "|" + c.Text + "|" + fmt.Sprint(c.StartUS) + "|" + fmt.Sprint(c.EndUS) + "|" + op.Language + "|" + op.ModelVersion))
			c.Alignment = "pending"
			c.AlignmentKey = hex.EncodeToString(h[:])
			changed[c.ID] = true
		case "trim_segment":
			s := findS(op.TargetID)
			if s == nil || op.EndUS <= op.StartUS || s.SourceInUS+op.StartUS < 0 || s.StartUS+op.StartUS < 0 {
				return fail(fmt.Errorf("invalid trim"))
			}
			s.SourceInUS += op.StartUS
			s.StartUS += op.StartUS
			s.DurationUS = op.EndUS - op.StartUS
			if s.Transition != nil && s.Transition.DurationUS > s.DurationUS {
				s.Transition = nil
			}
			changed[s.ID] = true
		case "group_range_trim":
			if len(op.IDs) == 0 || op.StartUS < 0 || op.EndUS <= op.StartUS {
				return fail(fmt.Errorf("invalid group trim"))
			}
			for _, id := range op.IDs {
				s := findS(id)
				if s == nil || op.EndUS <= s.StartUS || op.StartUS >= s.StartUS+s.DurationUS {
					return fail(fmt.Errorf("invalid group trim"))
				}
			}
			for _, id := range op.IDs {
				s := findS(id)
				lo, hi := op.StartUS, op.EndUS
				if lo < s.StartUS {
					lo = s.StartUS
				}
				if hi > s.StartUS+s.DurationUS {
					hi = s.StartUS + s.DurationUS
				}
				s.SourceInUS += lo - s.StartUS
				s.StartUS = lo
				s.DurationUS = hi - lo
				if s.Transition != nil && s.Transition.DurationUS > s.DurationUS {
					s.Transition = nil
				}
				changed[id] = true
			}
		case "split_segment":
			s := findS(op.TargetID)
			if s == nil || op.DeltaUS <= 0 || op.DeltaUS >= s.DurationUS {
				return fail(fmt.Errorf("invalid split"))
			}
			originID := s.ID
			id := splitSegmentID(n, originID)
			splitAt := s.StartUS + op.DeltaUS
			second := clone(*s)
			second.ID = id
			second.StartUS = splitAt
			wasSplit := s.AudioSplit
			audioIn, audioOut := s.SoundInUS(), s.SoundOutUS()
			splitSource := s.SourceInUS + op.DeltaUS
			second.SourceInUS = s.SourceInUS + op.DeltaUS
			second.DurationUS = s.DurationUS - op.DeltaUS
			second.Transition = nil
			s.DurationUS = op.DeltaUS
			divideSegmentAudio(s, &second, audioIn, audioOut, splitSource, wasSplit)
			n.Segments = insertSegmentAfter(n.Segments, originID, second)
			var rightCaptionIDs []string
			rightCaptionSources := map[string]string{}
			for _, c := range append([]Caption(nil), n.Captions...) {
				if c.SegmentID == originID && c.StartUS >= splitAt {
					for i := range n.Captions {
						if n.Captions[i].ID == c.ID {
							n.Captions[i].SegmentID = id
							if timingLinked(n, c.ID, originID) {
								rightCaptionIDs = append(rightCaptionIDs, c.ID)
								rightCaptionSources[c.ID] = c.ID
							}
							changed[c.ID] = true
							break
						}
					}
				}
				if c.SegmentID == originID && c.StartUS < splitAt && c.EndUS > splitAt {
					x := clone(c)
					x.ID = newID()
					x.SegmentID = id
					n.Captions = append(n.Captions, x)
					if timingLinked(n, c.ID, originID) {
						rightCaptionIDs = append(rightCaptionIDs, x.ID)
						rightCaptionSources[x.ID] = c.ID
					}
					changed[x.ID] = true
				}
			}
			if len(rightCaptionIDs) > 0 {
				for gi := range n.TimingLinks {
					g := &n.TimingLinks[gi]
					if !contains(g.Members, originID) {
						continue
					}
					members := []string{id}
					for _, captionID := range rightCaptionIDs {
						sourceID := rightCaptionSources[captionID]
						if contains(g.Members, sourceID) {
							members = append(members, captionID)
							if sourceID != captionID {
								continue
							}
							filtered := g.Members[:0]
							for _, member := range g.Members {
								if member != sourceID {
									filtered = append(filtered, member)
								}
							}
							g.Members = filtered
						}
					}
					if len(members) > 1 {
						n.TimingLinks = append(n.TimingLinks, Group{ID: newID(), Members: members})
					}
				}
			}
			linked := false
			for _, g := range n.TimingLinks {
				if contains(g.Members, id) {
					linked = true
					break
				}
			}
			if !linked {
				for gi := range n.TimingLinks {
					if contains(n.TimingLinks[gi].Members, originID) {
						n.TimingLinks[gi].Members = append(n.TimingLinks[gi].Members, id)
						break
					}
				}
			}
			for gi := len(n.TimingLinks) - 1; gi >= 0; gi-- {
				if len(n.TimingLinks[gi].Members) < 2 {
					n.TimingLinks = append(n.TimingLinks[:gi], n.TimingLinks[gi+1:]...)
				}
			}
			changed[originID] = true
			changed[id] = true
		case "move_segment", "move_item":
			if e := moveTimelineItem(&n, op.TargetID, op.DeltaUS, changed); e != nil {
				return fail(e)
			}
		case "reorder_segments":
			s := findS(op.TargetID)
			if s == nil || (op.BeforeID != "" && findS(op.BeforeID) == nil) {
				return fail(fmt.Errorf("segment missing"))
			}
			for _, g := range n.TimingLinks {
				if contains(g.Members, op.TargetID) && contains(g.Members, op.BeforeID) {
					return fail(fmt.Errorf("reorder conflicts with timing group"))
				}
			}
			moveSegment(&n.Segments, op.TargetID, op.BeforeID)
			changed[op.TargetID] = true
			var cursor int64
			for i := range n.Segments {
				if n.Segments[i].Transition != nil {
					cursor -= n.Segments[i].Transition.DurationUS
				}
				if cursor < 0 {
					return fail(fmt.Errorf("invalid transition placement"))
				}
				delta := cursor - n.Segments[i].StartUS
				if delta != 0 {
					if e := moveTimelineItem(&n, n.Segments[i].ID, delta, changed); e != nil {
						return fail(e)
					}
				}
				cursor += n.Segments[i].DurationUS
			}
		case "duplicate_segment":
			s := findS(op.TargetID)
			if s == nil {
				return fail(fmt.Errorf("segment missing"))
			}
			x := clone(*s)
			x.ID = newID()
			x.Transition = nil
			x.StartUS = s.StartUS + s.DurationUS + op.DeltaUS
			idx := 0
			for i, z := range n.Segments {
				if z.ID == s.ID {
					idx = i + 1
					break
				}
			}
			n.Segments = append(n.Segments, Segment{})
			copy(n.Segments[idx+1:], n.Segments[idx:])
			n.Segments[idx] = x
			later := make([]string, 0, len(n.Segments)-idx-1)
			for i := idx + 1; i < len(n.Segments); i++ {
				later = append(later, n.Segments[i].ID)
			}
			for _, lid := range later {
				if e := moveTimelineItem(&n, lid, x.DurationUS, changed); e != nil {
					return fail(e)
				}
			}
			for _, c := range append([]Caption(nil), n.Captions...) {
				if c.SegmentID == s.ID {
					c.ID = newID()
					c.SegmentID = x.ID
					c.StartUS += x.StartUS - s.StartUS
					c.EndUS += x.StartUS - s.StartUS
					n.Captions = append(n.Captions, c)
				}
			}
			changed[x.ID] = true
		case "remove_segment":
			if err := applyRemoveSegments(&n, op, changed); err != nil {
				return fail(err)
			}
		case "upsert_caption":
			if op.Caption == nil {
				return fail(fmt.Errorf("caption required"))
			}
			capn := clone(*op.Caption)
			if err := ValidateCaptionStyle(capn.Style); err != nil {
				return fail(err)
			}
			if err := ValidateCaptionTextStyle(capn.Text, capn.Style); err != nil {
				return fail(err)
			}
			if family := strings.TrimSpace(capn.Style.Font); family != "" && !CaptionFontKnown(family) {
				return fail(UnknownCaptionFontError(family))
			}
			if capn.Style.Font != "" {
				capn.Style.Font = CanonicalCaptionFont(capn.Style.Font)
			}
			c := findC(capn.ID)
			if c == nil {
				if capn.ID == "" {
					capn.ID = newID()
				}
				n.Captions = append(n.Captions, capn)
				changed[capn.ID] = true
			} else {
				oldText, oldStart, oldEnd, oldLanguage := c.Text, c.StartUS, c.EndUS, c.Language
				*c = capn
				if oldText != capn.Text || oldStart != capn.StartUS || oldEnd != capn.EndUS || oldLanguage != capn.Language {
					c.Words = nil
					c.Alignment = ""
					c.AlignmentKey = ""
				}
				changed[c.ID] = true
			}
		case "delete_caption":
			for i, c := range n.Captions {
				if c.ID == op.TargetID {
					n.Captions = append(n.Captions[:i], n.Captions[i+1:]...)
					changed[op.TargetID] = true
					for i := len(n.TimingLinks) - 1; i >= 0; i-- {
						n.TimingLinks[i].Members = removeMember(n.TimingLinks[i].Members, op.TargetID)
						if len(n.TimingLinks[i].Members) < 2 {
							n.TimingLinks = append(n.TimingLinks[:i], n.TimingLinks[i+1:]...)
						}
					}
					break
				}
			}
		case "split_caption":
			c := findC(op.TargetID)
			if c == nil || op.DeltaUS <= c.StartUS || op.DeltaUS >= c.EndUS {
				return fail(fmt.Errorf("invalid caption split"))
			}
			x := clone(*c)
			x.ID = newID()
			x.StartUS = op.DeltaUS
			c.EndUS = op.DeltaUS
			x.Words = nil
			x.Alignment = ""
			x.AlignmentKey = ""
			c.Words = nil
			c.Alignment = ""
			c.AlignmentKey = ""
			n.Captions = append(n.Captions, x)
			changed[c.ID] = true
			changed[x.ID] = true
		case "merge_caption":
			if len(op.IDs) < 2 {
				return fail(fmt.Errorf("captions required"))
			}
			a := findC(op.IDs[0])
			if a == nil {
				return fail(fmt.Errorf("caption missing"))
			}
			for _, id := range op.IDs[1:] {
				c := findC(id)
				if c == nil {
					return fail(fmt.Errorf("caption missing"))
				}
				a.Text += " " + c.Text
				if c.EndUS > a.EndUS {
					a.EndUS = c.EndUS
				}
				for i, z := range n.Captions {
					if z.ID == id {
						n.Captions = append(n.Captions[:i], n.Captions[i+1:]...)
						break
					}
				}
			}
			a.Words = nil
			a.Alignment = ""
			a.AlignmentKey = ""
			changed[a.ID] = true
		case "upsert_overlay":
			if op.Overlay == nil {
				return fail(fmt.Errorf("overlay required"))
			}
			ov := clone(*op.Overlay)
			o := findO(ov.ID)
			if o != nil && o.Locked && ov.Locked == o.Locked {
				return fail(fmt.Errorf("overlay locked"))
			}
			if o != nil && o.Locked && !ov.Locked && overlayUnlockChangesShape(*o, ov) {
				return fail(fmt.Errorf("unlock cannot change geometry"))
			}
			overlayFonts.resolve(&snap, &ov, o, n.Overlays)
			if o == nil {
				if ov.ID == "" {
					ov.ID = newID()
				}
				n.Overlays = append(n.Overlays, ov)
				changed[ov.ID] = true
			} else {
				*o = ov
				changed[o.ID] = true
			}
		case "delete_overlay":
			o := findO(op.TargetID)
			if o == nil {
				return fail(fmt.Errorf("overlay missing"))
			}
			if o.Locked {
				return fail(fmt.Errorf("overlay locked"))
			}
			for i, x := range n.Overlays {
				if x.ID == o.ID {
					n.Overlays = append(n.Overlays[:i], n.Overlays[i+1:]...)
					break
				}
			}
			changed[op.TargetID] = true
			for i := len(n.PositionGroups) - 1; i >= 0; i-- {
				n.PositionGroups[i].Members = removeMember(n.PositionGroups[i].Members, op.TargetID)
				if len(n.PositionGroups[i].Members) < 2 {
					n.PositionGroups = append(n.PositionGroups[:i], n.PositionGroups[i+1:]...)
				}
			}
		case "move_overlay":
			o := findO(op.TargetID)
			if o == nil {
				return fail(fmt.Errorf("overlay missing"))
			}
			if o.Locked {
				return fail(fmt.Errorf("overlay locked"))
			}
			for _, g := range n.PositionGroups {
				if contains(g.Members, o.ID) {
					for _, id := range g.Members {
						if x := findO(id); x != nil && x.Locked {
							return fail(fmt.Errorf("overlay group locked"))
						}
					}
				}
			}
			o.translate(op.DeltaX, op.DeltaY)
			changed[o.ID] = true
			for _, g := range n.PositionGroups {
				if contains(g.Members, o.ID) {
					for _, id := range g.Members {
						if x := findO(id); x != nil && x.ID != o.ID {
							x.translate(op.DeltaX, op.DeltaY)
							changed[x.ID] = true
						}
					}
				}
			}
		case "link_timing", "unlink_timing":
			if op.Group == nil {
				return fail(fmt.Errorf("group required"))
			}
			if op.Type == "link_timing" && strings.TrimSpace(op.Group.ID) == "" {
				op.Group.ID = newID()
			}
			n.TimingLinks = groupChange(n.TimingLinks, *op.Group, op.Type == "link_timing")
			changed[op.Group.ID] = true
		case "group_position", "ungroup_position":
			if op.Group == nil {
				return fail(fmt.Errorf("group required"))
			}
			if op.Type == "group_position" && strings.TrimSpace(op.Group.ID) == "" {
				op.Group.ID = newID()
			}
			n.PositionGroups = groupChange(n.PositionGroups, *op.Group, op.Type == "group_position")
			changed[op.Group.ID] = true
		case "set_settings":
			if op.Settings == nil {
				return fail(fmt.Errorf("settings required"))
			}
			settings := clone(*op.Settings)
			if err := validateCanonicalRenderSettings(settings); err != nil {
				return fail(err)
			}
			if err := validateChangedOutputChoices(n.Settings, settings); err != nil {
				return fail(err)
			}
			if settings.Censor != nil {
				options := *settings.Censor
				options.Normalize()
				if err := options.Valid(); err != nil {
					return fail(fmt.Errorf("project censor settings: %w", err))
				}
				settings.Censor = &options
			}
			if family := strings.TrimSpace(settings.CaptionFont); family != "" && !CaptionFontKnown(family) {
				return fail(UnknownCaptionFontError(family))
			}
			if settings.CaptionFont != "" {
				settings.CaptionFont = CanonicalCaptionFont(settings.CaptionFont)
			}
			n.Settings = settings
			changed["settings"] = true
		case "set_render_settings":
			if op.Settings == nil {
				return fail(fmt.Errorf("render settings required"))
			}
			settings := *op.Settings
			output := RenderOptions{Format: settings.Format, Quality: settings.Quality, CaptionMode: settings.CaptionMode}
			if err := validateOutputChoices(output, "export"); err != nil {
				return fail(err)
			}
			n.Settings.Format, n.Settings.Quality, n.Settings.CaptionMode = settings.Format, settings.Quality, settings.CaptionMode
			changed["settings"] = true
		case "update_segment":
			s := findS(op.TargetID)
			if s == nil {
				return fail(fmt.Errorf("segment missing"))
			}
			if op.GainDB != nil {
				if err := validGainDB(*op.GainDB); err != nil {
					return fail(err)
				}
				s.GainDB = *op.GainDB
			}
			var patch map[string]any
			if op.Segment != nil && len(op.Segment.Legacy) > 0 {
				if err := json.Unmarshal(op.Segment.Legacy, &patch); err != nil {
					return fail(err)
				}
			}
			textChange := op.Title != "" || (op.Segment != nil && op.Segment.Text != "") || len(patch) > 0
			if textChange {
				if s.Type != "title" {
					return fail(fmt.Errorf("only title segments may be updated"))
				}
				if len(patch) > 0 {
					var old map[string]any
					if len(s.Legacy) > 0 {
						_ = json.Unmarshal(s.Legacy, &old)
					}
					if old == nil {
						old = map[string]any{}
					}
					for k, v := range patch {
						old[k] = v
					}
					merged, err := json.Marshal(old)
					if err != nil {
						return fail(err)
					}
					s.Legacy = merged
					if raw, ok := patch["text"]; ok {
						text, ok := raw.(string)
						if !ok {
							return fail(fmt.Errorf("title text must be a string"))
						}
						s.Text = text
					}
				}
				if op.Segment != nil && op.Segment.Text != "" {
					s.Text = op.Segment.Text
				}
				if op.Title != "" {
					s.Text = op.Title
				}
				if s.Type == "title" {
					var legacy map[string]any
					if len(s.Legacy) > 0 {
						_ = json.Unmarshal(s.Legacy, &legacy)
					}
					if legacy == nil {
						legacy = map[string]any{}
					}
					legacy["text"] = s.Text
					legacy["title"] = s.Text
					updated, marshalErr := json.Marshal(legacy)
					if marshalErr != nil {
						return fail(marshalErr)
					}
					s.Legacy = updated
				}
			} else if op.GainDB == nil && !updateSegmentPatch(op) && s.Type != "title" {
				return fail(fmt.Errorf("only title segments may be updated"))
			}
			if err := applyUpdateSegmentPatch(s, op); err != nil {
				return fail(err)
			}
			changed[s.ID] = true
		case "normalize_segments":
			gain, gainErr := normalizeGain(op)
			if gainErr != nil {
				return fail(gainErr)
			}
			if len(op.IDs) == 0 {
				return fail(fmt.Errorf("ids required"))
			}
			for _, id := range op.IDs {
				s := findS(id)
				if s == nil {
					return fail(fmt.Errorf("segment missing"))
				}
				s.GainDB = gain
				changed[id] = true
			}
		case "set_title":
			n.Title = op.Title
			changed["title"] = true
		case "follow_speakers":
			if err = applyFollowSpeakers(&n, op); err != nil {
				return fail(err)
			}
			changed[op.TargetID] = true
		case "set_audio_range":
			id, audioErr := applySetAudioRange(&n, op)
			if audioErr != nil {
				return fail(audioErr)
			}
			changed[id] = true
		case "lock_audio":
			id, audioErr := applyLockAudio(&n, op)
			if audioErr != nil {
				return fail(audioErr)
			}
			changed[id] = true
		case "split_edit":
			ids, audioErr := applySplitEdit(&n, op)
			if audioErr != nil {
				return fail(audioErr)
			}
			for _, id := range ids {
				changed[id] = true
			}
		case "slip_segment":
			id, audioErr := applySlip(&n, op)
			if audioErr != nil {
				return fail(audioErr)
			}
			changed[id] = true
		case "roll_edit":
			ids, audioErr := applyRoll(&n, op)
			if audioErr != nil {
				return fail(audioErr)
			}
			for _, id := range ids {
				changed[id] = true
			}
		case "slide_segment":
			ids, audioErr := applySlide(&n, op)
			if audioErr != nil {
				return fail(audioErr)
			}
			for _, id := range ids {
				changed[id] = true
			}
		case "upsert_censor_mark":
			id, markErr := applyUpsertCensorMark(&n, op)
			if markErr != nil {
				return fail(markErr)
			}
			changed[id] = true
		case "delete_censor_mark":
			id, markErr := applyDeleteCensorMark(&n, op)
			if markErr != nil {
				return fail(markErr)
			}
			changed[id] = true
		case "add_track":
			id, trackErr := applyAddTrack(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
		case "remove_track":
			id, trackErr := applyRemoveTrack(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
		case "set_track":
			id, trackErr := applySetTrack(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
		case "add_track_clip", "add_reaction_inset":
			id, trackErr := applyAddTrackClip(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
			if track := findTrackClipOwner(&n, id); track != nil {
				changed[track.ID] = true
			}
		case "update_track_clip":
			id, trackErr := applyUpdateTrackClip(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
		case "remove_track_clip":
			id, trackErr := applyRemoveTrackClip(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
		case "set_automation":
			id, trackErr := applySetAutomation(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
		case "set_eq":
			id, trackErr := applySetEQ(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
		case "normalize_track":
			id, trackErr := applyNormalizeTrack(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
		case "set_beat_grid":
			if err := applyBeatGrid(&n, op); err != nil {
				return fail(err)
			}
			changed["audio_markers"] = true
		case "set_audio_markers":
			id, trackErr := applySetAudioMarkers(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
		case "set_cut_transition":
			if err := setCutTransition(&n, op, changed); err != nil {
				return fail(err)
			}
		case "upsert_effect", "delete_effect":
			id, trackErr := applyEffect(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
		case "snap_to_marker":
			id, trackErr := applySnapToMarker(&n, op)
			if trackErr != nil {
				return fail(trackErr)
			}
			changed[id] = true
		default:
			return fail(fmt.Errorf("unknown operation %q; valid operations: %s", op.Type, OperationNames()))
		}
	}
	if e := Validate(n); e != nil {
		return d, nil, e
	}
	out := make([]string, 0, len(changed))
	for id := range changed {
		out = append(out, id)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return n, out, nil
}

func overlayUnlockChangesShape(prev, next Overlay) bool {
	return prev.Kind != next.Kind || prev.X != next.X || prev.Y != next.Y || prev.Width != next.Width ||
		prev.Height != next.Height || prev.Rotation != next.Rotation || prev.Opacity != next.Opacity ||
		prev.Effect != next.Effect || prev.Amount != next.Amount ||
		!slices.Equal(prev.Points, next.Points) || !slices.Equal(prev.Keyframes, next.Keyframes)
}

func (o *Overlay) translate(dx, dy float64) {
	o.X += dx
	o.Y += dy
	if o.Kind == "polygon" {
		for i := range o.Points {
			o.Points[i].X += dx
			o.Points[i].Y += dy
		}
	}
	for i := range o.Keyframes {
		o.Keyframes[i].X += dx
		o.Keyframes[i].Y += dy
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
func containsGroup(gs []Group, id string) bool {
	for _, g := range gs {
		if g.ID == id {
			return true
		}
	}
	return false
}
func removeMember(xs []string, id string) []string {
	out := xs[:0]
	for _, x := range xs {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}

func splitSegmentID(d Document, origin string) string {
	if origin == "" {
		return newID()
	}
	for n := 1; n < 10000; n++ {
		id := origin + "-b"
		if n > 1 {
			id = fmt.Sprintf("%s-b%d", origin, n)
		}
		if !documentIDTaken(d, id) {
			return id
		}
	}
	return newID()
}

func documentIDTaken(d Document, id string) bool {
	if id == "" {
		return true
	}
	for _, s := range d.Segments {
		if s.ID == id {
			return true
		}
	}
	for _, c := range d.Captions {
		if c.ID == id {
			return true
		}
	}
	for _, o := range d.Overlays {
		if o.ID == id {
			return true
		}
	}
	for _, g := range d.TimingLinks {
		if g.ID == id {
			return true
		}
	}
	for _, g := range d.PositionGroups {
		if g.ID == id {
			return true
		}
	}
	for _, track := range d.Tracks {
		if track.ID == id {
			return true
		}
		for _, clip := range track.Clips {
			if clip.ID == id {
				return true
			}
		}
	}
	return false
}

func applyRemoveSegments(d *Document, op Operation, changed map[string]bool) error {
	type hit struct {
		id    string
		start int64
		end   int64
		dur   int64
	}
	seen := map[string]bool{}
	var hits []hit
	ids := append(append([]string{}, op.IDs...), op.TargetID)
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		var seg *Segment
		for i := range d.Segments {
			if d.Segments[i].ID == id {
				seg = &d.Segments[i]
				break
			}
		}
		if seg == nil {
			continue
		}
		hits = append(hits, hit{id: id, start: seg.StartUS, end: seg.StartUS + seg.DurationUS, dur: seg.DurationUS})
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].start > hits[j].start })
	ripple := op.Ripple == nil || *op.Ripple
	for _, h := range hits {
		removeSegmentID(d, h.id, changed)
		if !ripple {
			continue
		}
		if err := shiftTimelineFrom(d, h.end, -h.dur, changed); err != nil {
			return err
		}
	}
	return nil
}

func removeSegmentID(d *Document, id string, changed map[string]bool) {
	for i, s := range d.Segments {
		if s.ID != id {
			continue
		}
		d.Segments = append(d.Segments[:i], d.Segments[i+1:]...)
		changed[id] = true
		removed := map[string]bool{id: true}
		for j := len(d.Captions) - 1; j >= 0; j-- {
			if d.Captions[j].SegmentID == id {
				changed[d.Captions[j].ID] = true
				removed[d.Captions[j].ID] = true
				d.Captions = append(d.Captions[:j], d.Captions[j+1:]...)
			}
		}
		cleanGroups := func(groups []Group) []Group {
			kept := groups[:0]
			for _, group := range groups {
				members := group.Members[:0]
				for _, member := range group.Members {
					if !removed[member] {
						members = append(members, member)
					} else {
						changed[group.ID] = true
					}
				}
				group.Members = members
				if len(members) >= 2 {
					kept = append(kept, group)
				}
			}
			return kept
		}
		d.TimingLinks = cleanGroups(d.TimingLinks)
		d.PositionGroups = cleanGroups(d.PositionGroups)
		return
	}
}

func shiftTimelineFrom(d *Document, at, delta int64, changed map[string]bool) error {
	if delta == 0 {
		return nil
	}
	known := map[string]bool{}
	for _, s := range d.Segments {
		if s.StartUS >= at {
			known[s.ID] = true
		}
	}
	for _, c := range d.Captions {
		if known[c.SegmentID] || c.StartUS >= at {
			known[c.ID] = true
		}
	}
	for _, o := range d.Overlays {
		if o.StartUS >= at {
			known[o.ID] = true
		}
	}
	expandKnown(d, known)
	return applyKnownDelta(d, known, delta, changed)
}

func expandKnown(d *Document, known map[string]bool) {
	for changedAgain := true; changedAgain; {
		changedAgain = false
		for _, g := range d.TimingLinks {
			hit := false
			for _, m := range g.Members {
				if known[m] {
					hit = true
				}
			}
			if !hit {
				continue
			}
			for _, m := range g.Members {
				if !known[m] {
					known[m] = true
					changedAgain = true
				}
			}
		}
	}
}

func applyKnownDelta(d *Document, known map[string]bool, delta int64, changed map[string]bool) error {
	for _, s := range d.Segments {
		if known[s.ID] && s.StartUS+delta < 0 {
			return fmt.Errorf("negative time")
		}
	}
	for _, c := range d.Captions {
		if known[c.ID] && c.StartUS+delta < 0 {
			return fmt.Errorf("negative caption time")
		}
	}
	for _, o := range d.Overlays {
		if known[o.ID] && o.Locked {
			return fmt.Errorf("overlay locked")
		}
	}
	for i := range d.Segments {
		if known[d.Segments[i].ID] {
			d.Segments[i].StartUS += delta
			changed[d.Segments[i].ID] = true
		}
	}
	for i := range d.Captions {
		if known[d.Captions[i].ID] {
			d.Captions[i].StartUS += delta
			d.Captions[i].EndUS += delta
			for w := range d.Captions[i].Words {
				d.Captions[i].Words[w].StartUS += delta
				d.Captions[i].Words[w].EndUS += delta
			}
			changed[d.Captions[i].ID] = true
		}
	}
	for i := range d.Overlays {
		if known[d.Overlays[i].ID] {
			d.Overlays[i].StartUS += delta
			d.Overlays[i].EndUS += delta
			for j := range d.Overlays[i].Keyframes {
				d.Overlays[i].Keyframes[j].AtUS += delta
			}
			changed[d.Overlays[i].ID] = true
		}
	}
	return nil
}

func moveTimelineItem(d *Document, target string, delta int64, changed map[string]bool) error {
	known := map[string]bool{}
	for _, s := range d.Segments {
		if s.ID == target {
			known[target] = true
		}
	}
	for _, c := range d.Captions {
		if c.ID == target {
			known[target] = true
		}
	}
	for _, o := range d.Overlays {
		if o.ID == target {
			known[target] = true
		}
	}
	if !known[target] {
		return fmt.Errorf("item missing")
	}
	expandKnown(d, known)
	return applyKnownDelta(d, known, delta, changed)
}

func timingLinked(d Document, a, b string) bool {
	for _, g := range d.TimingLinks {
		if contains(g.Members, a) && contains(g.Members, b) {
			return true
		}
	}
	return false
}
func groupChange(gs []Group, g Group, add bool) []Group {
	for i, x := range gs {
		if x.ID == g.ID {
			if add {
				gs[i] = clone(g)
			} else {
				gs = append(gs[:i], gs[i+1:]...)
			}
			return gs
		}
	}
	if add {
		gs = append(gs, clone(g))
	}
	return gs
}
func moveSegment(xs *[]Segment, id, before string) {
	a := *xs
	var x Segment
	k := -1
	for i, s := range a {
		if s.ID == id {
			x = s
			k = i
		}
	}
	if k < 0 {
		return
	}
	a = append(a[:k], a[k+1:]...)
	j := 0
	for j < len(a) && a[j].ID != before {
		j++
	}
	a = append(a, Segment{})
	copy(a[j+1:], a[j:])
	a[j] = x
	*xs = a
}
