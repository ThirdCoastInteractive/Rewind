// Package stitch contains the versioned, deterministic core model for the Stitch editor.
package stitch

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

const CurrentVersion = 1
const maxDocumentUS int64 = 7 * 24 * 60 * 60 * 1_000_000

type Document struct {
	Version        int          `json:"version"`
	Title          string       `json:"title"`
	FPS            float64      `json:"fps"`
	Width          int          `json:"width"`
	Height         int          `json:"height"`
	Segments       []Segment    `json:"segments"`
	Captions       []Caption    `json:"captions"`
	Overlays       []Overlay    `json:"overlays"`
	TimingLinks    []Group      `json:"timing_links"`
	PositionGroups []Group      `json:"position_groups"`
	CensorMarks    []CensorMark `json:"censor_marks,omitempty"`
	// Tracks are extra audio and video lanes. The sequence in Segments stays the program.
	Tracks []Track `json:"tracks,omitempty"`
	// AudioMarkers are beat, hit, section, and loudness points on the project timeline.
	AudioMarkers []AudioMarker        `json:"audio_markers,omitempty"`
	Effects      []ffmpeg.TimedEffect `json:"effects,omitempty"`
	Settings     Settings             `json:"settings"`
}

// CensorMark is a hand-placed bleep on the project timeline.
// The label is what the editor shows. It does not have to be a swear.
type CensorMark struct {
	ID      string `json:"id"`
	StartUS int64  `json:"start_us"`
	EndUS   int64  `json:"end_us"`
	Label   string `json:"label,omitempty"`
}
type Segment struct {
	Branding    *BrandingRef  `json:"branding,omitempty"`
	ID          string        `json:"id"`
	Type        string        `json:"type"`
	VideoID     string        `json:"video_id"`
	ClipID      string        `json:"clip_id"`
	ExportJobID string        `json:"export_job_id"`
	Text        string        `json:"text,omitempty"`
	StartUS     int64         `json:"start_us"`
	SourceInUS  int64         `json:"source_in_us"`
	DurationUS  int64         `json:"duration_us"`
	Transition  *Transition   `json:"transition,omitempty"`
	Layout      *TeaserLayout `json:"layout,omitempty"`
	Crops       []CameraCrop  `json:"crops,omitempty"`
	Shots       []CameraShot  `json:"shots,omitempty"`
	ClipStartUS int64         `json:"clip_start_us,omitempty"`
	GainDB      float64       `json:"gain_db,omitempty"`
	// Look overrides the project picture treatment for this clip.
	// Nil inherits Settings.Picture. A present look, including an empty one, replaces it.
	Look *PictureLook `json:"look,omitempty"`
	// Speed is the playback rate. Zero means normal speed. Allowed rates are 0.25 to 4.
	Speed float64 `json:"speed,omitempty"`
	// AudioSplit selects sound independently of the picture.
	// AudioInUS and AudioOutUS are the source range, in microseconds.
	// The sound starts on the timeline at StartUS + (AudioInUS - SourceInUS).
	AudioSplit bool            `json:"audio_split,omitempty"`
	AudioInUS  int64           `json:"audio_in_us,omitempty"`
	AudioOutUS int64           `json:"audio_out_us,omitempty"`
	Legacy     json.RawMessage `json:"legacy,omitempty"`
}

// SoundInUS returns the source time where this segment's sound begins.
func (s Segment) SoundInUS() int64 {
	if !s.AudioSplit {
		return s.SourceInUS
	}
	return s.AudioInUS
}

// SoundOutUS returns the source time where this segment's sound ends.
func (s Segment) SoundOutUS() int64 {
	if !s.AudioSplit {
		return s.SourceInUS + s.DurationUS
	}
	return s.AudioOutUS
}

// SoundTimelineStartUS returns the project time where this segment's sound begins.
func (s Segment) SoundTimelineStartUS() int64 {
	return s.StartUS + (s.SoundInUS() - s.SourceInUS)
}

// ClipSplitAudio clips a split sound range to a project window and returns the
// source range that remains. A sound range that misses the window is cleared.
func ClipSplitAudio(split bool, audioIn, audioOut, sourceIn, timelineStart, rangeStart, rangeEnd int64) (bool, int64, int64) {
	if !split || audioOut <= audioIn {
		return false, 0, 0
	}
	aStart := timelineStart + (audioIn - sourceIn)
	aEnd := aStart + (audioOut - audioIn)
	lo, hi := aStart, aEnd
	if lo < rangeStart {
		lo = rangeStart
	}
	if hi > rangeEnd {
		hi = rangeEnd
	}
	if hi <= lo {
		return false, 0, 0
	}
	in := audioIn + (lo - aStart)
	return true, in, in + (hi - lo)
}

const (
	// TransitionFade is a crossfade. DurationUS is the overlap.
	TransitionFade = "fade"
	// TransitionFadeBlack fades the outgoing picture to black, then reveals the next one.
	TransitionFadeBlack = "fade_black"
	// MinSegmentSpeed is the slowest playback rate a clip can store.
	MinSegmentSpeed = 0.25
	// MaxSegmentSpeed is the fastest playback rate a clip can store.
	MaxSegmentSpeed = 4.0
)

type Transition struct {
	Kind       string `json:"kind"`
	DurationUS int64  `json:"duration_us"`
	// OutUS is how long fade_black spends fading to black, in microseconds.
	// Zero uses DurationUS. fade ignores it.
	OutUS int64 `json:"out_us,omitempty"`
	// InUS is how long fade_black spends fading up from black, in microseconds.
	// Zero uses DurationUS. fade ignores it.
	InUS int64 `json:"in_us,omitempty"`
}

// FadeOutUS returns how long fade_black spends fading to black.
// A fade uses DurationUS. An unset fade_black out length uses DurationUS.
func (t Transition) FadeOutUS() int64 {
	if t.Kind == TransitionFadeBlack && t.OutUS > 0 {
		return t.OutUS
	}
	return t.DurationUS
}

// FadeInUS returns how long fade_black spends fading up from black.
// A fade uses DurationUS. An unset fade_black in length uses DurationUS.
func (t Transition) FadeInUS() int64 {
	if t.Kind == TransitionFadeBlack && t.InUS > 0 {
		return t.InUS
	}
	return t.DurationUS
}

// SpanUS returns the overlap two neighbors must share.
// fade uses DurationUS. fade_black adds the fade-out and fade-in lengths.
// A saved fade_black whose overlap is still DurationUS remains valid.
func (t Transition) SpanUS() int64 {
	if t.Kind == TransitionFadeBlack {
		return t.FadeOutUS() + t.FadeInUS()
	}
	return t.DurationUS
}

// TransitionKinds returns the transition names the model accepts.
func TransitionKinds() []string {
	return []string{TransitionFade, TransitionFadeBlack, "smoothleft", "smoothright", "zoomin", "pixelize", "wipeleft", "wiperight", "circleopen", "dissolve", "slideup", "radial", "hblur", "squeezeh"}
}

type Caption struct {
	ID            string       `json:"id"`
	SegmentID     string       `json:"segment_id"`
	Text          string       `json:"text"`
	Language      string       `json:"language"`
	StartUS       int64        `json:"start_us"`
	EndUS         int64        `json:"end_us"`
	Words         []Word       `json:"words,omitempty"`
	Style         CaptionStyle `json:"style"`
	SourceHash    string       `json:"source_hash"`
	Alignment     string       `json:"alignment"`
	SourceVideoID string       `json:"source_video_id"`
	SourceStartUS int64        `json:"source_start_us"`
	SourceEndUS   int64        `json:"source_end_us"`
	AlignmentKey  string       `json:"alignment_key"`
}
type Word struct {
	Text    string `json:"text"`
	StartUS int64  `json:"start_us"`
	EndUS   int64  `json:"end_us"`
}
type CaptionStyle struct {
	Font            string           `json:"font"`
	Color           string           `json:"color"`
	Background      string           `json:"background"`
	FontSize        float64          `json:"font_size"`
	Bold            bool             `json:"bold"`
	Italic          bool             `json:"italic"`
	X               float64          `json:"x"`
	Y               float64          `json:"y"`
	PositionSet     bool             `json:"position_set"`
	OutlineColor    string           `json:"outline_color"`
	OutlineWidth    float64          `json:"outline_width"`
	HighlightColor  string           `json:"highlight_color"`
	WordHighlight   bool             `json:"word_highlight"`
	SafeArea        bool             `json:"safe_area"`
	MaxLines        int              `json:"max_lines,omitempty"`
	MaxCharsPerLine int              `json:"max_chars_per_line,omitempty"`
	Uppercase       bool             `json:"uppercase,omitempty"`
	Shadow          CaptionShadow    `json:"shadow,omitempty"`
	OutlineLayers   []CaptionOutline `json:"outline_layers,omitempty"`
	LetterSpacing   float64          `json:"letter_spacing,omitempty"`
	LineHeight      float64          `json:"line_height,omitempty"`
	Animation       string           `json:"animation,omitempty"`
	HighlightMode   string           `json:"highlight_mode,omitempty"`
	HighlightBG     string           `json:"highlight_bg,omitempty"`
	ChunkWords      int              `json:"chunk_words,omitempty"`
}

// CaptionShadow describes a caption drop shadow.
type CaptionShadow struct {
	Color string  `json:"color,omitempty"`
	Blur  float64 `json:"blur,omitempty"`
	DX    float64 `json:"dx,omitempty"`
	DY    float64 `json:"dy,omitempty"`
}

// CaptionOutline describes one caption outline stroke.
type CaptionOutline struct {
	Color string  `json:"color"`
	Width float64 `json:"width"`
}
type Overlay struct {
	ID         string  `json:"id"`
	Kind       string  `json:"kind"`
	Text       string  `json:"text"`
	AssetID    string  `json:"asset_id"`
	StartUS    int64   `json:"start_us"`
	EndUS      int64   `json:"end_us"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Width      float64 `json:"width"`
	Height     float64 `json:"height"`
	Rotation   float64 `json:"rotation"`
	Opacity    float64 `json:"opacity"`
	Z          int     `json:"z"`
	Visible    bool    `json:"visible"`
	Locked     bool    `json:"locked"`
	Color      string  `json:"color"`
	Background string  `json:"background"`
	Font       string  `json:"font"`
	FontSize   float64 `json:"font_size"`
	Points     []Point `json:"points,omitempty"`
	// Effect treats this layer as a picture censor instead of a drawn shape.
	// blur is gblur, pixelate is ffmpeg pixelize, mosaic is a nearest-neighbor block scale,
	// delogo smears a rectangle into its surroundings.
	Effect string `json:"effect,omitempty"`
	// Amount is blur sigma (0.1–40) or the pixelate/mosaic block size in canvas pixels (2–128).
	// delogo ignores it.
	Amount float64 `json:"amount,omitempty"`
	// Keyframes move the region. X/Y are canvas pixels. The box size stays on the overlay.
	Keyframes []OverlayKeyframe `json:"keyframes,omitempty"`
}
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}
type OverlayKeyframe struct {
	AtUS int64   `json:"at_us"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
}
type Group struct {
	ID      string   `json:"id"`
	Members []string `json:"members"`
}
type Settings struct {
	Quality    string          `json:"quality"`
	Format     string          `json:"format"`
	Background string          `json:"background"`
	AudioGain  float64         `json:"audio_gain"`
	Filter     json.RawMessage `json:"filter,omitempty"`
	Crop       json.RawMessage `json:"crop,omitempty"`
	Look       json.RawMessage `json:"look,omitempty"`
	// Picture is the project look burned into the export. Crop and Look JSON stay unsupported.
	Picture     *PictureLook    `json:"picture,omitempty"`
	CaptionMode string          `json:"caption_mode"`
	CaptionFont string          `json:"caption_font"`
	Censor      *censor.Options `json:"censor,omitempty"`
	// Master is the export loudness target. Nil keeps I=-14, true peak -1 dBTP, and LRA 11.
	Master *MasterBus `json:"master,omitempty"`
}

// MasterBus is the final loudnorm stage. It is a limiter to the true-peak target.
// A zero LoudnessI or LoudnessLRA means that field's export default, -14 LUFS or LRA 11.
// TruePeakDB 0 is a real 0 dBTP target.
type MasterBus struct {
	LoudnessI   float64 `json:"loudness_i"`
	TruePeakDB  float64 `json:"true_peak_db"`
	LoudnessLRA float64 `json:"loudness_lra"`
}

// MasterLoudnormTargets returns integrated LUFS, true-peak dBTP, and LRA.
// Zero integrated loudness or LRA uses -14 and 11. True peak 0 stays 0 dBTP.
// ok is false when the project keeps the export default.
func MasterLoudnormTargets(m *MasterBus) (integrated, truePeak, lra float64, ok bool) {
	if m == nil {
		return 0, 0, 0, false
	}
	integrated = m.LoudnessI
	if integrated == 0 {
		integrated = -14
	}
	lra = m.LoudnessLRA
	if lra == 0 {
		lra = 11
	}
	return integrated, m.TruePeakDB, lra, true
}

func validateMaster(m *MasterBus) error {
	if m == nil {
		return nil
	}
	integrated, truePeak, lra, _ := MasterLoudnormTargets(m)
	if !finite(integrated) || integrated < -24 || integrated > -5 {
		return fmt.Errorf("master loudness_i must be from -24 to -5")
	}
	if !finite(truePeak) || truePeak < -3 || truePeak > 0 {
		return fmt.Errorf("master true_peak_db must be from -3 to 0")
	}
	if !finite(lra) || lra < 1 || lra > 20 {
		return fmt.Errorf("master loudness_lra must be from 1 to 20")
	}
	return nil
}

func validateCanonicalRenderSettings(s Settings) error {
	background := strings.TrimSpace(s.Background)
	if background != "" && !strings.EqualFold(background, "#000000") && !strings.EqualFold(background, "#000") {
		return fmt.Errorf("project background colors other than black are not supported by the renderer yet")
	}
	for name, raw := range map[string]json.RawMessage{"crop": s.Crop, "look": s.Look} {
		value := strings.TrimSpace(string(raw))
		if value != "" && value != "null" && value != "[]" && value != "{}" {
			return fmt.Errorf("project %s settings are preserved but not supported by the canonical renderer yet", name)
		}
	}
	if s.Picture != nil {
		if err := s.Picture.Validate(); err != nil {
			return err
		}
	}
	return nil
}

type Actor struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}
type ResolvedSegment struct {
	Segment Segment `json:"segment"`
	EndUS   int64   `json:"end_us"`
	Track   int     `json:"track"`
}

func validGainDB(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < -60 || v > 24 {
		return fmt.Errorf("gain_db must be from -60 to 24")
	}
	return nil
}

func newID() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic("stitch: crypto/rand unavailable")
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return hex.EncodeToString(b[:4]) + "-" + hex.EncodeToString(b[4:6]) + "-" + hex.EncodeToString(b[6:8]) + "-" + hex.EncodeToString(b[8:10]) + "-" + hex.EncodeToString(b[10:])
}
func clone[T any](v T) T { b, _ := json.Marshal(v); var out T; _ = json.Unmarshal(b, &out); return out }

func Validate(d Document) error {
	if d.Version != 0 && d.Version != CurrentVersion {
		return fmt.Errorf("unsupported version %d", d.Version)
	}
	if d.Settings.Censor != nil {
		options := *d.Settings.Censor
		options.Normalize()
		if err := options.Valid(); err != nil {
			return fmt.Errorf("project censor settings: %w", err)
		}
	}
	if d.FPS <= 0 || d.FPS > 120 || math.IsNaN(d.FPS) || math.IsInf(d.FPS, 0) {
		return fmt.Errorf("invalid fps")
	}
	if d.Width <= 0 || d.Height <= 0 || d.Width > 16384 || d.Height > 16384 {
		return fmt.Errorf("invalid dimensions")
	}
	if len(d.Segments) > 10000 || len(d.Captions) > 50000 || len(d.Overlays) > 50000 {
		return fmt.Errorf("document exceeds bounded counts")
	}
	ids := map[string]bool{}
	segmentIDs := map[string]bool{}
	knownSeg := map[string]bool{"clip": true, "video": true, "stitch": true, "title": true, "gap": true}
	knownOverlay := map[string]bool{"text": true, "image": true, "callout": true, "arrow": true, "rectangle": true, "rect": true, "ellipse": true, "polygon": true, "freehand": true, SourceTimestamp: true, DeadAirTally: true}
	for _, s := range d.Segments {
		if s.ID == "" || ids[s.ID] {
			return fmt.Errorf("duplicate or empty segment id")
		}
		ids[s.ID] = true
		segmentIDs[s.ID] = true
		if s.Type != "" && !knownSeg[s.Type] {
			return fmt.Errorf("unknown segment type %q", s.Type)
		}
		if s.StartUS < 0 || s.DurationUS <= 0 || s.SourceInUS < 0 || s.StartUS > maxDocumentUS || s.SourceInUS > maxDocumentUS || s.DurationUS > maxDocumentUS || s.StartUS > maxDocumentUS-s.DurationUS {
			return fmt.Errorf("invalid segment %s range", s.ID)
		}
		if s.Transition != nil {
			if err := validateTransitionShape(s); err != nil {
				return err
			}
		}
		if s.Look != nil {
			if s.Type == "title" || s.Type == "gap" {
				return fmt.Errorf("segment %s: look is only supported for media segments", s.ID)
			}
			if err := s.Look.Validate(); err != nil {
				return fmt.Errorf("segment %s: %w", s.ID, err)
			}
		}
		if s.Speed != 0 && (s.Speed < MinSegmentSpeed || s.Speed > MaxSegmentSpeed || !finite(s.Speed)) {
			return fmt.Errorf("segment %s speed must be from %.2f to %.0f", s.ID, MinSegmentSpeed, MaxSegmentSpeed)
		}
		if s.Layout != nil {
			if s.Type == "title" || s.Type == "gap" {
				return fmt.Errorf("segment %s: layout is only supported for media segments", s.ID)
			}
			if err := s.Layout.Validate(); err != nil {
				return fmt.Errorf("segment %s: %w", s.ID, err)
			}
		}
		if err := validateSegmentMulticam(s); err != nil {
			return fmt.Errorf("segment %s: %w", s.ID, err)
		}
		if err := validGainDB(s.GainDB); err != nil {
			return fmt.Errorf("segment %s: %w", s.ID, err)
		}
		if s.AudioSplit {
			if s.Type == "title" || s.Type == "gap" {
				return fmt.Errorf("segment %s cannot split sound", s.ID)
			}
			if s.AudioInUS < 0 || s.AudioOutUS <= s.AudioInUS || s.AudioOutUS > maxDocumentUS {
				return fmt.Errorf("segment %s has an invalid sound range", s.ID)
			}
			if s.SoundTimelineStartUS() < 0 {
				return fmt.Errorf("segment %s sound starts before the project", s.ID)
			}
		}
	}
	if len(d.CensorMarks) > 500 {
		return fmt.Errorf("too many censor marks")
	}
	for _, mark := range d.CensorMarks {
		if mark.ID == "" || ids[mark.ID] {
			return fmt.Errorf("duplicate or empty censor mark id")
		}
		ids[mark.ID] = true
		if mark.StartUS < 0 || mark.EndUS <= mark.StartUS || mark.EndUS > maxDocumentUS {
			return fmt.Errorf("invalid censor mark %s range", mark.ID)
		}
		if utf8.RuneCountInString(mark.Label) > 80 {
			return fmt.Errorf("censor mark %s label is too long", mark.ID)
		}
	}
	ordered := OrderedSegments(d)
	if len(ordered) > 0 && ordered[0].Transition != nil {
		first := ordered[0]
		if first.Transition.Kind != TransitionFade && first.Transition.Kind != TransitionFadeBlack {
			return fmt.Errorf("%s needs a preceding clip for the %s transition", first.ID, first.Transition.Kind)
		}
		if first.Transition.OutUS > 0 {
			return fmt.Errorf("first segment %s fades in from black and cannot set out_us", first.ID)
		}
	}
	for i := 1; i < len(ordered); i++ {
		prev, cur := ordered[i-1], ordered[i]
		over := prev.StartUS + prev.DurationUS - cur.StartUS
		if cur.Transition == nil {
			if over > 0 {
				return fmt.Errorf("primary segment overlap: %s [%d,%d) and %s [%d,%d)", prev.ID, prev.StartUS, prev.StartUS+prev.DurationUS, cur.ID, cur.StartUS, cur.StartUS+cur.DurationUS)
			}
		} else if !transitionOverlapOK(prev, cur, over) {
			need := cur.Transition.SpanUS()
			shown := over
			if shown < 0 {
				shown = 0
			}
			return fmt.Errorf("transition on %s needs %d µs of overlap with %s; the segments overlap by %d µs", cur.ID, need, prev.ID, shown)
		}
		for j := 0; j < i-1; j++ {
			if ordered[j].StartUS+ordered[j].DurationUS > cur.StartUS {
				return fmt.Errorf("triple primary overlap")
			}
		}
	}
	for _, c := range d.Captions {
		if c.ID == "" || ids[c.ID] {
			return fmt.Errorf("duplicate or empty caption id")
		}
		ids[c.ID] = true
		if c.SegmentID != "" && !segmentIDs[c.SegmentID] {
			return fmt.Errorf("caption segment missing")
		}
		if c.StartUS < 0 || c.EndUS <= c.StartUS || c.EndUS > maxDocumentUS {
			return fmt.Errorf("invalid caption range")
		}
		last := int64(-1)
		for _, w := range c.Words {
			if w.StartUS < c.StartUS || w.EndUS <= w.StartUS || w.EndUS > c.EndUS || w.StartUS < last {
				return fmt.Errorf("invalid caption words")
			}
			if w.StartUS < last {
				return fmt.Errorf("overlapping caption words")
			}
			last = w.EndUS
		}
		if len(c.Words) > 0 && c.Text == "" {
			return fmt.Errorf("caption words require text")
		}
		if err := ValidateCaptionStyle(c.Style); err != nil {
			return fmt.Errorf("caption %q: %w", c.ID, err)
		}
	}
	for _, o := range d.Overlays {
		if o.ID == "" || ids[o.ID] {
			return fmt.Errorf("duplicate or empty overlay id")
		}
		ids[o.ID] = true
		if !knownOverlay[o.Kind] {
			return fmt.Errorf("unknown overlay kind %q", o.Kind)
		}
		if o.StartUS < 0 || o.EndUS <= o.StartUS || o.EndUS > maxDocumentUS {
			return fmt.Errorf("invalid overlay range")
		}
		for _, p := range o.Points {
			if !finite(p.X) || !finite(p.Y) {
				return fmt.Errorf("invalid overlay point")
			}
		}
		if o.Width < 0 || o.Height < 0 || o.Opacity < 0 || o.Opacity > 1 || !finite(o.X) || !finite(o.Y) || !finite(o.Width) || !finite(o.Height) || !finite(o.Rotation) || !finite(o.Opacity) || !finite(o.FontSize) {
			return fmt.Errorf("invalid overlay geometry")
		}
		if err := validatePictureEffect(o, d.Width, d.Height); err != nil {
			return err
		}
	}
	if err := validateTracks(d, ids); err != nil {
		return err
	}
	if err := validateAudioMarkers(d.AudioMarkers); err != nil {
		return err
	}
	if err := validateEffects(d.Effects); err != nil {
		return err
	}
	if err := validateMaster(d.Settings.Master); err != nil {
		return err
	}
	check := func(gs []Group, allowed map[string]bool, kind string) error {
		seen := map[string]bool{}
		for _, g := range gs {
			if g.ID == "" || seen[g.ID] || len(g.Members) < 2 {
				return fmt.Errorf("invalid group")
			}
			seen[g.ID] = true
			m := map[string]bool{}
			for _, x := range g.Members {
				if x == "" || m[x] || !allowed[x] {
					return fmt.Errorf("invalid group member %q in %s group %q", x, kind, g.ID)
				}
				m[x] = true
			}
		}
		return nil
	}
	segAllowed := map[string]bool{}
	timingAllowed := map[string]bool{}
	for _, s := range d.Segments {
		segAllowed[s.ID] = true
		timingAllowed[s.ID] = true
	}
	overlayAllowed := map[string]bool{}
	for _, o := range d.Overlays {
		overlayAllowed[o.ID] = true
		timingAllowed[o.ID] = true
	}
	for _, c := range d.Captions {
		timingAllowed[c.ID] = true
	}
	if e := check(d.TimingLinks, timingAllowed, "timing"); e != nil {
		return e
	}
	if e := uniqueGroupMembers(d.TimingLinks); e != nil {
		return e
	}
	if e := check(d.PositionGroups, overlayAllowed, "position"); e != nil {
		return e
	}
	return uniqueGroupMembers(d.PositionGroups)
}

// ValidateCaptionStyle checks persisted caption style values without requiring
// the font to be installed, so historical documents remain readable.
func ValidateCaptionStyle(s CaptionStyle) error {
	if !finite(s.X) || !finite(s.Y) || !finite(s.FontSize) || !finite(s.OutlineWidth) || !finite(s.LetterSpacing) || !finite(s.LineHeight) || !finite(s.Shadow.Blur) || !finite(s.Shadow.DX) || !finite(s.Shadow.DY) {
		return fmt.Errorf("caption style values must be finite")
	}
	if s.MaxLines < 0 || s.MaxLines > 6 {
		return fmt.Errorf("max_lines must be between 1 and 6")
	}
	if s.MaxCharsPerLine < 0 || s.MaxCharsPerLine > 160 {
		return fmt.Errorf("max_chars_per_line must be between 1 and 160")
	}
	if s.ChunkWords < 0 || s.ChunkWords > 3 {
		return fmt.Errorf("chunk_words must be between 1 and 3")
	}
	if s.FontSize < 0 || s.FontSize > 512 || s.OutlineWidth < 0 || s.OutlineWidth > 64 {
		return fmt.Errorf("caption font size or outline width is out of range")
	}
	if s.LetterSpacing < -20 || s.LetterSpacing > 100 {
		return fmt.Errorf("letter_spacing must be between -20 and 100")
	}
	if s.LineHeight != 0 && (s.LineHeight < .5 || s.LineHeight > 3) {
		return fmt.Errorf("line_height must be between 0.5 and 3")
	}
	if s.Shadow.Blur < 0 || s.Shadow.Blur > 100 || math.Abs(s.Shadow.DX) > 200 || math.Abs(s.Shadow.DY) > 200 {
		return fmt.Errorf("shadow values are out of range")
	}
	if s.Animation != "" && s.Animation != "none" && s.Animation != "fade" && s.Animation != "pop" && s.Animation != "scale" && s.Animation != "bounce" {
		return fmt.Errorf("animation must be none, fade, pop, scale, or bounce")
	}
	if s.HighlightMode != "" && s.HighlightMode != "color" && s.HighlightMode != "box" {
		return fmt.Errorf("highlight_mode must be color or box")
	}
	if s.HighlightMode == "box" && s.Animation != "" && s.Animation != "none" {
		return fmt.Errorf("highlight_mode box cannot be combined with caption animation")
	}
	if len(s.OutlineLayers) > 4 {
		return fmt.Errorf("outline_layers supports at most 4 strokes")
	}
	for _, o := range s.OutlineLayers {
		if !finite(o.Width) || o.Width < 0 || o.Width > 64 || !validCaptionColor(o.Color) {
			return fmt.Errorf("outline_layers contain invalid color or width")
		}
	}
	for name, color := range map[string]string{"color": s.Color, "background": s.Background, "outline_color": s.OutlineColor, "highlight_color": s.HighlightColor, "highlight_bg": s.HighlightBG, "shadow.color": s.Shadow.Color} {
		if color != "" && !validCaptionColor(color) {
			return fmt.Errorf("%s must be #RRGGBB", name)
		}
	}
	return nil
}

func validCaptionColor(value string) bool {
	if len(value) != 7 || value[0] != '#' {
		return false
	}
	for _, r := range value[1:] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}
func uniqueGroupMembers(gs []Group) error {
	seen := map[string]string{}
	for _, g := range gs {
		for _, m := range g.Members {
			if owner, ok := seen[m]; ok {
				return fmt.Errorf("member %q belongs to multiple groups %q and %q", m, owner, g.ID)
			}
			seen[m] = g.ID
		}
	}
	return nil
}
func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

const (
	pictureFrameSlop  = 0.01
	polygonBoundsSlop = 1.0
)

// validatePictureEffect checks a blur, pixelate, mosaic, or delogo censor.
// An empty effect is a normal overlay: amount is ignored, and keyframes are rejected.
func validatePictureEffect(o Overlay, frameW, frameH int) error {
	if o.Effect == "" {
		if len(o.Keyframes) > 0 {
			return fmt.Errorf("overlay %s: keyframes require a picture effect", o.ID)
		}
		if o.Kind == "polygon" {
			return fmt.Errorf("overlay %s: polygon requires a picture effect", o.ID)
		}
		return nil
	}
	switch o.Effect {
	case "blur", "pixelate", "mosaic", "delogo":
	default:
		return fmt.Errorf("overlay %s: effect must be blur, pixelate, mosaic, or delogo", o.ID)
	}
	switch o.Kind {
	case "rectangle", "rect", "ellipse", "polygon":
	default:
		return fmt.Errorf("overlay %s: overlay effect %s is only supported on a rectangle, ellipse, or polygon", o.ID, o.Effect)
	}
	if o.Effect == "delogo" && o.Kind != "rectangle" && o.Kind != "rect" {
		return fmt.Errorf("overlay %s: delogo is only supported on a rectangle", o.ID)
	}
	if o.Rotation != 0 {
		return fmt.Errorf("overlay %s: rotation must be 0 for a picture effect", o.ID)
	}
	switch o.Effect {
	case "blur":
		if !finite(o.Amount) || o.Amount < 0.1 || o.Amount > 40 {
			return fmt.Errorf("overlay %s: blur amount must be from 0.1 to 40", o.ID)
		}
	case "pixelate", "mosaic":
		if !finite(o.Amount) || o.Amount < 2 || o.Amount > 128 || o.Amount != math.Trunc(o.Amount) {
			return fmt.Errorf("overlay %s: %s amount must be a whole number from 2 to 128", o.ID, o.Effect)
		}
	}
	boxW, boxH := o.Width, o.Height
	if o.Kind == "polygon" {
		minX, minY, maxX, maxY, err := polygonPointBounds(o)
		if err != nil {
			return err
		}
		boxW, boxH = maxX-minX, maxY-minY
		if math.Abs(o.X-minX) > polygonBoundsSlop || math.Abs(o.Y-minY) > polygonBoundsSlop || math.Abs(o.Width-boxW) > polygonBoundsSlop || math.Abs(o.Height-boxH) > polygonBoundsSlop {
			return fmt.Errorf("overlay %s: polygon x, y, width, and height must match the point bounds", o.ID)
		}
		if !effectBoxInside(minX, minY, boxW, boxH, frameW, frameH) {
			return fmt.Errorf("overlay %s: polygon must stay inside the frame", o.ID)
		}
	} else if !finite(o.Width) || !finite(o.Height) || o.Width < 2 || o.Height < 2 {
		return fmt.Errorf("overlay %s: width and height must be at least 2", o.ID)
	} else if !effectBoxInside(o.X, o.Y, o.Width, o.Height, frameW, frameH) {
		return fmt.Errorf("overlay %s: effect box must stay inside the frame", o.ID)
	}
	return validateEffectKeyframes(o, boxW, boxH, frameW, frameH)
}

// FitPolygonBounds derives the layer box from its canvas-space vertices.
func (o *Overlay) FitPolygonBounds() error {
	minX, minY, maxX, maxY, err := polygonPointBounds(*o)
	if err != nil {
		return err
	}
	o.X, o.Y = minX, minY
	o.Width, o.Height = maxX-minX, maxY-minY
	return nil
}

func polygonPointBounds(o Overlay) (minX, minY, maxX, maxY float64, err error) {
	if n := len(o.Points); n < 3 || n > 24 {
		return 0, 0, 0, 0, fmt.Errorf("overlay %s: polygon needs 3 to 24 points", o.ID)
	}
	minX, minY = math.Inf(1), math.Inf(1)
	maxX, maxY = math.Inf(-1), math.Inf(-1)
	for _, p := range o.Points {
		if !finite(p.X) || !finite(p.Y) {
			return 0, 0, 0, 0, fmt.Errorf("overlay %s: polygon points must be finite", o.ID)
		}
		minX = math.Min(minX, p.X)
		minY = math.Min(minY, p.Y)
		maxX = math.Max(maxX, p.X)
		maxY = math.Max(maxY, p.Y)
	}
	if maxX-minX < 2 || maxY-minY < 2 {
		return 0, 0, 0, 0, fmt.Errorf("overlay %s: polygon width and height must be at least 2", o.ID)
	}
	return minX, minY, maxX, maxY, nil
}

func effectBoxInside(x, y, w, h float64, frameW, frameH int) bool {
	fw, fh := float64(frameW), float64(frameH)
	return x >= -pictureFrameSlop && y >= -pictureFrameSlop && x+w <= fw+pictureFrameSlop && y+h <= fh+pictureFrameSlop
}

func validateEffectKeyframes(o Overlay, boxW, boxH float64, frameW, frameH int) error {
	if len(o.Keyframes) > 32 {
		return fmt.Errorf("overlay %s: at most 32 keyframes", o.ID)
	}
	var prev int64
	for i, k := range o.Keyframes {
		if k.AtUS < o.StartUS || k.AtUS >= o.EndUS {
			return fmt.Errorf("overlay %s: keyframe time must be inside the overlay", o.ID)
		}
		if i > 0 && k.AtUS <= prev {
			return fmt.Errorf("overlay %s: keyframe times must increase", o.ID)
		}
		prev = k.AtUS
		if !finite(k.X) || !finite(k.Y) {
			return fmt.Errorf("overlay %s: keyframe position must be finite", o.ID)
		}
		if !effectBoxInside(k.X, k.Y, boxW, boxH, frameW, frameH) {
			return fmt.Errorf("overlay %s: keyframe must keep the box inside the frame", o.ID)
		}
	}
	return nil
}

func validateTransitionShape(s Segment) error {
	tr := s.Transition
	if !contains(TransitionKinds(), tr.Kind) {
		return fmt.Errorf("invalid transition kind %q; valid kinds: %s", tr.Kind, strings.Join(TransitionKinds(), ", "))
	}
	if tr.DurationUS <= 0 || tr.DurationUS > s.DurationUS {
		return fmt.Errorf("invalid transition duration")
	}
	if tr.Kind != TransitionFadeBlack && (tr.OutUS != 0 || tr.InUS != 0) {
		return fmt.Errorf("transition on %s uses out_us and in_us only for fade_black", s.ID)
	}
	if tr.OutUS < 0 || tr.InUS < 0 || tr.OutUS > s.DurationUS || tr.InUS > s.DurationUS {
		return fmt.Errorf("transition on %s has a fade length outside the segment", s.ID)
	}
	if tr.FadeInUS() <= 0 || tr.FadeInUS() > s.DurationUS {
		return fmt.Errorf("transition on %s fade-in is outside the segment", s.ID)
	}
	return nil
}

func transitionOverlapOK(prev, cur Segment, over int64) bool {
	tr := cur.Transition
	if tr == nil || over <= 0 || over > prev.DurationUS || over > cur.DurationUS {
		return false
	}
	if over == tr.SpanUS() {
		return true
	}
	// Documents saved before separate out and in lengths overlap by DurationUS.
	return tr.Kind == TransitionFadeBlack && tr.OutUS == 0 && tr.InUS == 0 && over == tr.DurationUS
}
func OrderedSegments(d Document) []Segment {
	ordered := append([]Segment(nil), d.Segments...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].StartUS < ordered[j].StartUS })
	return ordered
}

func Resolve(d Document) []ResolvedSegment {
	ordered := OrderedSegments(d)
	out := make([]ResolvedSegment, 0, len(ordered))
	var cursor int64
	gapN := 0
	for _, s := range ordered {
		start := SnapFrame(s.StartUS, d.FPS)
		end := SnapFrame(s.StartUS+s.DurationUS, d.FPS)
		if end <= start {
			end = start + int64(math.Ceil(1e6/d.FPS))
		}
		if start > cursor {
			gap := Segment{ID: fmt.Sprintf("gap-%d", gapN), Type: "gap", StartUS: cursor, DurationUS: start - cursor}
			out = append(out, ResolvedSegment{Segment: gap, EndUS: start})
			gapN++
		}
		s.StartUS = start
		s.SourceInUS = SnapFrame(s.SourceInUS, d.FPS)
		s.DurationUS = end - start
		out = append(out, ResolvedSegment{Segment: s, EndUS: end})
		if end > cursor {
			cursor = end
		}
	}
	return out
}

// ResolvedCaptions returns caption copies clipped to the visible interval of their segment.
func ResolvedCaptions(d Document) []Caption {
	bounds := map[string][2]int64{}
	for _, r := range Resolve(d) {
		if r.Segment.Type != "gap" {
			bounds[r.Segment.ID] = [2]int64{r.Segment.StartUS, r.EndUS}
		}
	}
	out := []Caption{}
	for _, c := range d.Captions {
		b, ok := bounds[c.SegmentID]
		if !ok {
			out = append(out, c)
			continue
		}
		start, end := c.StartUS, c.EndUS
		if start < b[0] {
			start = b[0]
		}
		if end > b[1] {
			end = b[1]
		}
		if end <= start {
			continue
		}
		c.StartUS = start
		c.EndUS = end
		out = append(out, c)
	}
	return out
}
func SnapFrame(us int64, fps float64) int64 {
	if fps <= 0 {
		return us
	}
	return int64(math.Round(float64(us)*fps/1e6) * 1e6 / fps)
}
