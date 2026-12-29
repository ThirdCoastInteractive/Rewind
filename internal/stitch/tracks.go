package stitch

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// TrackAudio mixes under the sequence. It does not change the picture.
	TrackAudio = "audio"
	// TrackVideo composites above the sequence and can carry its own sound.
	TrackVideo = "video"
	// EQBandCount is the fixed equalizer size on a track clip.
	EQBandCount = 8
	// maxTracks bounds extra lanes on one project.
	maxTracks = 32
	// maxTrackClips bounds clips across every extra lane.
	maxTrackClips = 2000
	// maxAutomationPoints bounds one envelope.
	maxAutomationPoints = 64
)

// Track is an extra lane above the sequence.
// Mute and solo apply to these lanes only. The sequence keeps playing.
// Solo isolates lanes of the same kind.
type Track struct {
	ID     string  `json:"id"`
	Kind   string  `json:"kind"`
	Name   string  `json:"name"`
	Mute   bool    `json:"mute,omitempty"`
	Solo   bool    `json:"solo,omitempty"`
	GainDB float64 `json:"gain_db,omitempty"`
	// Duck sidechain-compresses this lane under the sequence.
	Duck  *TrackDuck  `json:"duck,omitempty"`
	Clips []TrackClip `json:"clips,omitempty"`
}

// TrackDuck is sidechain compression of one lane under the sequence.
// ThresholdDB and DepthDB are decibels. AttackMS and ReleaseMS are milliseconds.
// Depth is how far the lane drops when the sequence is loud. The export ratio is 10^(depth/20).
type TrackDuck struct {
	From        string  `json:"from,omitempty"`
	ThresholdDB float64 `json:"threshold_db"`
	DepthDB     float64 `json:"depth_db"`
	AttackMS    float64 `json:"attack_ms"`
	ReleaseMS   float64 `json:"release_ms"`
}

// TrackClip is one source placed on a track.
// Volume and each EQ band gain are breakpoint envelopes in decibels.
// TimeUS is clip-relative. Curve bends the span toward the next point:
// 0 is a straight line, positive bows the value up, negative bows it down.
// Width and height of 0 mean the video clip fills the canvas.
// Opacity of 0 means fully visible.
type TrackClip struct {
	ID         string            `json:"id"`
	VideoID    string            `json:"video_id"`
	SourceInUS int64             `json:"source_in_us"`
	StartUS    int64             `json:"start_us"`
	DurationUS int64             `json:"duration_us"`
	GainDB     float64           `json:"gain_db,omitempty"`
	X          float64           `json:"x,omitempty"`
	Y          float64           `json:"y,omitempty"`
	Width      float64           `json:"width,omitempty"`
	Height     float64           `json:"height,omitempty"`
	Opacity    float64           `json:"opacity,omitempty"`
	Volume     []AutomationPoint `json:"volume,omitempty"`
	EQ         *ClipEQ           `json:"eq,omitempty"`
}

// AutomationPoint is one breakpoint on a clip envelope.
type AutomationPoint struct {
	TimeUS int64   `json:"time_us"`
	Value  float64 `json:"value"`
	Curve  float64 `json:"curve,omitempty"`
}

// ClipEQ is an eight-band equalizer. Empty bands use DefaultEQBands.
type ClipEQ struct {
	Bands []EQBand `json:"bands"`
}

// EQBand is one equalizer band. Type is lowshelf, peaking, or highshelf.
// GainDB is the rest gain. Nil means 0 dB. A pointer keeps an explicit 0 distinct from an omitted one.
type EQBand struct {
	Type   string            `json:"type,omitempty"`
	Freq   float64           `json:"freq,omitempty"`
	Q      float64           `json:"q,omitempty"`
	GainDB *float64          `json:"gain_db,omitempty"`
	Gain   []AutomationPoint `json:"gain,omitempty"`
}

// RestGain is the band's static gain in dB. Nil is unity.
func (b EQBand) RestGain() float64 {
	if b.GainDB == nil {
		return 0
	}
	return *b.GainDB
}

// DefaultEQBands returns the eight musical bands, copied so callers can edit them.
// The bands are an 80 Hz low shelf, peaks at 160, 320, 640, 1280, 2560, and 5120 Hz,
// and a 10240 Hz high shelf.
func DefaultEQBands() []EQBand {
	src := defaultEQBands()
	out := make([]EQBand, len(src))
	copy(out, src)
	return out
}

func defaultEQBands() []EQBand {
	return []EQBand{
		{Type: "lowshelf", Freq: 80, Q: 0.707},
		{Type: "peaking", Freq: 160, Q: 1},
		{Type: "peaking", Freq: 320, Q: 1},
		{Type: "peaking", Freq: 640, Q: 1},
		{Type: "peaking", Freq: 1280, Q: 1},
		{Type: "peaking", Freq: 2560, Q: 1},
		{Type: "peaking", Freq: 5120, Q: 1},
		{Type: "highshelf", Freq: 10240, Q: 0.707},
	}
}

// EQBandLabel is the short name of one default band, such as "80 Hz".
func EQBandLabel(index int) string {
	bands := defaultEQBands()
	if index < 0 || index >= len(bands) {
		return ""
	}
	return strconv.FormatFloat(bands[index].Freq, 'f', 0, 64) + " Hz"
}

// ShownOpacity returns the video clip's opacity. Zero means fully visible.
func (c TrackClip) ShownOpacity() float64 {
	if c.Opacity <= 0 {
		return 1
	}
	return c.Opacity
}

// DocumentEndUS is the later of the sequence end and the extra-track end.
func DocumentEndUS(d Document) int64 {
	var end int64
	for _, segment := range d.Segments {
		if segment.StartUS+segment.DurationUS > end {
			end = segment.StartUS + segment.DurationUS
		}
	}
	for _, track := range d.Tracks {
		for _, clip := range track.Clips {
			if clip.StartUS+clip.DurationUS > end {
				end = clip.StartUS + clip.DurationUS
			}
		}
	}
	return end
}

// TrackHeard reports whether this lane's sound is in the mix.
func TrackHeard(tracks []Track, index int) bool {
	if index < 0 || index >= len(tracks) {
		return false
	}
	track := tracks[index]
	if track.Mute {
		return false
	}
	solo := false
	for _, other := range tracks {
		if other.Kind == track.Kind && other.Solo {
			solo = true
			break
		}
	}
	return !solo || track.Solo
}

// TrackShown reports whether a video lane's picture is composited.
func TrackShown(tracks []Track, index int) bool {
	if index < 0 || index >= len(tracks) || tracks[index].Kind != TrackVideo {
		return false
	}
	return TrackHeard(tracks, index)
}

// HasActiveTracks reports whether export should mix or composite an extra lane.
func HasActiveTracks(d Document) bool {
	for i, track := range d.Tracks {
		if len(track.Clips) == 0 {
			continue
		}
		if track.Kind == TrackVideo && TrackShown(d.Tracks, i) {
			return true
		}
		if TrackHeard(d.Tracks, i) {
			return true
		}
	}
	return false
}

func validateTracks(d Document, ids map[string]bool) error {
	if len(d.Tracks) > maxTracks {
		return fmt.Errorf("too many tracks")
	}
	clips := 0
	for _, track := range d.Tracks {
		if track.ID == "" || ids[track.ID] {
			return fmt.Errorf("duplicate or empty track id")
		}
		ids[track.ID] = true
		if track.Kind != TrackAudio && track.Kind != TrackVideo {
			return fmt.Errorf("track %s kind must be audio or video", track.ID)
		}
		if utf8.RuneCountInString(track.Name) > 80 {
			return fmt.Errorf("track %s name is too long", track.ID)
		}
		if err := validGainDB(track.GainDB); err != nil {
			return fmt.Errorf("track %s: %w", track.ID, err)
		}
		if err := validateTrackDuck(track.Duck); err != nil {
			return fmt.Errorf("track %s: %w", track.ID, err)
		}
		ordered := append([]TrackClip(nil), track.Clips...)
		for i := range ordered {
			clip := ordered[i]
			if clip.ID == "" || ids[clip.ID] {
				return fmt.Errorf("duplicate or empty track clip id")
			}
			ids[clip.ID] = true
			clips++
			if strings.TrimSpace(clip.VideoID) == "" {
				return fmt.Errorf("track clip %s needs a video_id", clip.ID)
			}
			if clip.StartUS < 0 || clip.DurationUS <= 0 || clip.SourceInUS < 0 || clip.StartUS > maxDocumentUS || clip.SourceInUS > maxDocumentUS || clip.DurationUS > maxDocumentUS || clip.StartUS > maxDocumentUS-clip.DurationUS {
				return fmt.Errorf("invalid track clip %s range", clip.ID)
			}
			if err := validGainDB(clip.GainDB); err != nil {
				return fmt.Errorf("track clip %s: %w", clip.ID, err)
			}
			if clip.Opacity < 0 || clip.Opacity > 1 || !finite(clip.Opacity) || !finite(clip.X) || !finite(clip.Y) || !finite(clip.Width) || !finite(clip.Height) || clip.Width < 0 || clip.Height < 0 {
				return fmt.Errorf("invalid track clip %s geometry", clip.ID)
			}
			if (clip.Width == 0) != (clip.Height == 0) {
				return fmt.Errorf("track clip %s width and height must both be set", clip.ID)
			}
			if err := validateAutomation("volume", clip.Volume, clip.DurationUS); err != nil {
				return fmt.Errorf("track clip %s: %w", clip.ID, err)
			}
			if clip.EQ != nil {
				if len(clip.EQ.Bands) != EQBandCount {
					return fmt.Errorf("track clip %s equalizer needs %d bands", clip.ID, EQBandCount)
				}
				for band := range clip.EQ.Bands {
					if err := validateEQBand(clip.EQ.Bands[band], clip.DurationUS); err != nil {
						return fmt.Errorf("track clip %s band %d: %w", clip.ID, band, err)
					}
				}
			}
		}
		for i := 1; i < len(ordered); i++ {
			for j := 0; j < i; j++ {
				a, b := ordered[j], ordered[i]
				if a.StartUS < b.StartUS+b.DurationUS && b.StartUS < a.StartUS+a.DurationUS {
					return fmt.Errorf("track %s clips %s and %s overlap; put the second clip on another track", track.ID, a.ID, b.ID)
				}
			}
		}
	}
	if clips > maxTrackClips {
		return fmt.Errorf("too many track clips")
	}
	return nil
}

func validateEQBand(band EQBand, durationUS int64) error {
	if band.Type != "" && band.Type != "lowshelf" && band.Type != "peaking" && band.Type != "highshelf" {
		return fmt.Errorf("type must be lowshelf, peaking, or highshelf")
	}
	if band.Freq != 0 && (!finite(band.Freq) || band.Freq < 20 || band.Freq > 20000) {
		return fmt.Errorf("frequency must be from 20 to 20000 Hz")
	}
	if band.Q != 0 && (!finite(band.Q) || band.Q < 0.1 || band.Q > 10) {
		return fmt.Errorf("q must be from 0.1 to 10")
	}
	if gain := band.RestGain(); !finite(gain) || gain < -24 || gain > 24 {
		return fmt.Errorf("gain_db must be from -24 to 24")
	}
	return validateAutomation("eq", band.Gain, durationUS)
}

func validateAutomation(kind string, points []AutomationPoint, durationUS int64) error {
	if len(points) > maxAutomationPoints {
		return fmt.Errorf("too many automation points")
	}
	var previous int64 = -1
	for _, point := range points {
		if point.TimeUS < 0 || point.TimeUS > durationUS || point.TimeUS <= previous {
			return fmt.Errorf("automation times must increase from 0 through the clip")
		}
		previous = point.TimeUS
		if !finite(point.Curve) || point.Curve < -1 || point.Curve > 1 {
			return fmt.Errorf("automation curve must be from -1 to 1")
		}
		if kind == "volume" {
			if err := validGainDB(point.Value); err != nil {
				return err
			}
			continue
		}
		if !finite(point.Value) || point.Value < -24 || point.Value > 24 {
			return fmt.Errorf("eq gain must be from -24 to 24")
		}
	}
	return nil
}

// Bend shapes one automation span. t and the result run from 0 to 1.
// curve 0 is linear. Positive curve bows the value up. Negative bows it down.
func Bend(t, curve float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	if math.Abs(curve) < 1e-4 {
		return t
	}
	if curve > 0 {
		return 1 - math.Pow(1-t, 1+curve*3)
	}
	return math.Pow(t, 1+(-curve)*3)
}

// EnvelopeDB samples a breakpoint envelope. An empty envelope returns defaultValue.
func EnvelopeDB(points []AutomationPoint, atUS int64, defaultValue float64) float64 {
	if len(points) == 0 {
		return defaultValue
	}
	if atUS <= points[0].TimeUS {
		return points[0].Value
	}
	last := points[len(points)-1]
	if atUS >= last.TimeUS {
		return last.Value
	}
	for i := 0; i < len(points)-1; i++ {
		a, b := points[i], points[i+1]
		if atUS < a.TimeUS || atUS > b.TimeUS {
			continue
		}
		span := b.TimeUS - a.TimeUS
		if span <= 0 {
			return b.Value
		}
		u := Bend(float64(atUS-a.TimeUS)/float64(span), a.Curve)
		return a.Value + (b.Value-a.Value)*u
	}
	return defaultValue
}

// AudioFilterChain is the ffmpeg audio chain for one clip, without a leading comma.
// Constant gain uses volume=NdB. A volume curve uses a per-frame expression.
// Automated EQ bands are stepwise holds that follow the curve.
func AudioFilterChain(clip TrackClip, trackGainDB, projectGainDB float64) string {
	offset := clip.GainDB + trackGainDB + projectGainDB
	filters := []string{volumeFilter(clip.Volume, offset, clip.DurationUS)}
	filters = append(filters, eqFilters(clip)...)
	return strings.Join(filters, ",")
}

func volumeFilter(points []AutomationPoint, offsetDB float64, _ int64) string {
	if len(points) == 0 {
		return fmt.Sprintf("volume=%.4fdB", offsetDB)
	}
	return "volume=volume='" + linearGainExpr(points, offsetDB) + "':eval=frame"
}

func linearGainExpr(points []AutomationPoint, offsetDB float64) string {
	return "pow(10\\,(" + dbExpr(points, offsetDB) + ")/20)"
}

func dbExpr(points []AutomationPoint, offsetDB float64) string {
	if len(points) == 0 {
		return strconv.FormatFloat(offsetDB, 'f', 4, 64)
	}
	expr := strconv.FormatFloat(points[len(points)-1].Value+offsetDB, 'f', 4, 64)
	for i := len(points) - 2; i >= 0; i-- {
		a := points[i]
		b := points[i+1]
		span := float64(b.TimeUS-a.TimeUS) / 1e6
		if span <= 0 {
			continue
		}
		start := float64(a.TimeUS) / 1e6
		u := fmt.Sprintf("((t-%.6f)/%.6f)", start, span)
		interp := u
		if a.Curve > 1e-4 {
			interp = fmt.Sprintf("(1-pow(1-%s,%.6f))", u, 1+a.Curve*3)
		} else if a.Curve < -1e-4 {
			interp = fmt.Sprintf("pow(%s,%.6f)", u, 1+(-a.Curve)*3)
		}
		spanDB := fmt.Sprintf("(%.4f+(%.4f)*%s)", a.Value+offsetDB, b.Value-a.Value, interp)
		expr = fmt.Sprintf("if(lt(t\\,%.6f)\\,%s\\,%s)", float64(b.TimeUS)/1e6, spanDB, expr)
	}
	if points[0].TimeUS > 0 {
		expr = fmt.Sprintf("if(lt(t\\,%.6f)\\,%.4f\\,%s)", float64(points[0].TimeUS)/1e6, points[0].Value+offsetDB, expr)
	}
	return expr
}

func eqFilters(clip TrackClip) []string {
	if clip.EQ == nil {
		return nil
	}
	bands := resolvedEQ(clip.EQ)
	var out []string
	for _, band := range bands {
		out = append(out, bandFilters(band, clip.DurationUS)...)
	}
	return out
}

func resolvedEQ(eq *ClipEQ) []EQBand {
	defaults := defaultEQBands()
	out := make([]EQBand, EQBandCount)
	for i := range out {
		out[i] = defaults[i]
		if eq == nil || i >= len(eq.Bands) {
			continue
		}
		band := eq.Bands[i]
		if band.Type != "" {
			out[i].Type = band.Type
		}
		if band.Freq != 0 {
			out[i].Freq = band.Freq
		}
		if band.Q != 0 {
			out[i].Q = band.Q
		}
		out[i].GainDB = cloneFloat(band.GainDB)
		out[i].Gain = band.Gain
	}
	return out
}

func bandFilters(band EQBand, durationUS int64) []string {
	if len(band.Gain) == 0 {
		if math.Abs(band.RestGain()) < 0.001 {
			return nil
		}
		return []string{eqFilter(band, band.RestGain(), 0, seconds(durationUS))}
	}
	steps := eqSteps(band.Gain, band.RestGain(), durationUS)
	out := make([]string, 0, len(steps))
	for _, step := range steps {
		if math.Abs(step.gain) < 0.001 {
			continue
		}
		out = append(out, eqFilter(band, step.gain, step.start, step.end))
	}
	return out
}

type gainStep struct {
	start float64
	end   float64
	gain  float64
}

func eqSteps(points []AutomationPoint, defaultValue float64, durationUS int64) []gainStep {
	if durationUS <= 0 {
		durationUS = 1
	}
	var marks []int64
	add := func(at int64) {
		if at < 0 {
			at = 0
		}
		if at > durationUS {
			at = durationUS
		}
		if len(marks) > 0 && marks[len(marks)-1] == at {
			return
		}
		marks = append(marks, at)
	}
	add(0)
	for i, point := range points {
		add(point.TimeUS)
		if i+1 < len(points) && math.Abs(point.Curve) > 1e-4 {
			span := points[i+1].TimeUS - point.TimeUS
			for n := 1; n <= 3; n++ {
				add(point.TimeUS + span*int64(n)/4)
			}
		}
	}
	add(durationUS)
	if len(marks) > 33 {
		trimmed := []int64{0}
		last := int64(0)
		minGap := durationUS / 32
		if minGap < 1 {
			minGap = 1
		}
		for _, mark := range marks[1 : len(marks)-1] {
			if mark-last >= minGap && len(trimmed) < 32 {
				trimmed = append(trimmed, mark)
				last = mark
			}
		}
		trimmed = append(trimmed, durationUS)
		marks = trimmed
	}
	steps := make([]gainStep, 0, len(marks)-1)
	for i := 0; i < len(marks)-1; i++ {
		mid := marks[i] + (marks[i+1]-marks[i])/2
		steps = append(steps, gainStep{start: seconds(marks[i]), end: seconds(marks[i+1]), gain: EnvelopeDB(points, mid, defaultValue)})
	}
	return steps
}

func eqFilter(band EQBand, gain, start, end float64) string {
	name := "equalizer"
	switch band.Type {
	case "lowshelf":
		name = "bass"
	case "highshelf":
		name = "treble"
	}
	filter := fmt.Sprintf("%s=f=%.3f:t=q:w=%.3f:g=%.3f", name, band.Freq, band.Q, gain)
	if end > start {
		filter += fmt.Sprintf(":enable='between(t\\,%.6f\\,%.6f)'", start, end)
	}
	return filter
}

func seconds(us int64) float64 { return float64(us) / 1e6 }

// AutomationSVGPath draws one envelope in a 1000 by 100 viewBox.
// min and max are the value at the bottom and top of the clip.
func AutomationSVGPath(points []AutomationPoint, durationUS int64, defaultValue, min, max float64) string {
	if durationUS <= 0 {
		durationUS = 1
	}
	samples := automationSamples(points, durationUS, defaultValue)
	if len(samples) == 0 {
		return ""
	}
	var b strings.Builder
	for i, sample := range samples {
		cmd := "L"
		if i == 0 {
			cmd = "M"
		}
		x := float64(sample.at) * 1000 / float64(durationUS)
		fmt.Fprintf(&b, "%s%.2f %.2f", cmd, x, automationY(sample.value, min, max))
	}
	return b.String()
}

// AutomationUnityY is the horizontal guide for 0 dB in the same viewBox.
func AutomationUnityY(min, max float64) float64 { return automationY(0, min, max) }

func automationY(value, min, max float64) float64 {
	if max <= min {
		return 50
	}
	y := (max - value) / (max - min) * 100
	if y < 0 {
		return 0
	}
	if y > 100 {
		return 100
	}
	return y
}

type envelopeSample struct {
	at    int64
	value float64
}

func automationSamples(points []AutomationPoint, durationUS int64, defaultValue float64) []envelopeSample {
	if len(points) == 0 {
		return []envelopeSample{{0, defaultValue}, {durationUS, defaultValue}}
	}
	out := []envelopeSample{{0, EnvelopeDB(points, 0, defaultValue)}}
	for i := 0; i < len(points)-1; i++ {
		a, b := points[i], points[i+1]
		out = append(out, envelopeSample{a.TimeUS, a.Value})
		steps := 8
		if math.Abs(a.Curve) < 1e-4 {
			steps = 1
		}
		span := b.TimeUS - a.TimeUS
		for n := 1; n < steps; n++ {
			at := a.TimeUS + span*int64(n)/int64(steps)
			out = append(out, envelopeSample{at, EnvelopeDB(points, at, defaultValue)})
		}
	}
	last := points[len(points)-1]
	out = append(out, envelopeSample{last.TimeUS, last.Value}, envelopeSample{durationUS, EnvelopeDB(points, durationUS, defaultValue)})
	return out
}

// TrimAutomation keeps the envelope inside a clip after cutting cutUS off its start.
func TrimAutomation(points []AutomationPoint, cutUS, newDurationUS int64) []AutomationPoint {
	if len(points) == 0 || newDurationUS <= 0 {
		return nil
	}
	valueAt := func(at int64) float64 { return EnvelopeDB(points, at, points[0].Value) }
	var out []AutomationPoint
	if cutUS > 0 {
		out = append(out, AutomationPoint{TimeUS: 0, Value: valueAt(cutUS)})
	}
	for _, point := range points {
		at := point.TimeUS - cutUS
		if at < 0 || at > newDurationUS {
			continue
		}
		if at == 0 || at == newDurationUS {
			continue
		}
		point.TimeUS = at
		out = append(out, point)
	}
	if cutUS == 0 {
		for _, point := range points {
			if point.TimeUS == 0 {
				out = append([]AutomationPoint{point}, out...)
				break
			}
		}
	}
	endValue := valueAt(cutUS + newDurationUS)
	if len(out) == 0 || out[len(out)-1].TimeUS != newDurationUS {
		out = append(out, AutomationPoint{TimeUS: newDurationUS, Value: endValue})
	}
	if len(out) == 2 && out[0].Value == out[1].Value && math.Abs(out[0].Curve) < 1e-4 {
		return nil
	}
	return out
}

func trackTitle(op Operation) string {
	if name := strings.TrimSpace(op.Title); name != "" {
		return name
	}
	return strings.TrimSpace(op.Label)
}

func applyAddTrack(d *Document, op Operation) (string, error) {
	kind := strings.TrimSpace(op.Kind)
	if kind == "" {
		kind = TrackAudio
	}
	if kind != TrackAudio && kind != TrackVideo {
		return "", fmt.Errorf("track kind must be audio or video")
	}
	name := trackTitle(op)
	if name == "" {
		name = defaultTrackName(*d, kind)
	}
	id := strings.TrimSpace(op.TargetID)
	if id == "" {
		id = newID()
	}
	d.Tracks = append(d.Tracks, Track{ID: id, Kind: kind, Name: name})
	return id, nil
}

func defaultTrackName(d Document, kind string) string {
	label := "Audio"
	if kind == TrackVideo {
		label = "Video"
	}
	n := 1
	for _, track := range d.Tracks {
		if track.Kind == kind {
			n++
		}
	}
	if n == 1 {
		return label
	}
	return fmt.Sprintf("%s %d", label, n)
}

func applyRemoveTrack(d *Document, op Operation) (string, error) {
	for i := range d.Tracks {
		if d.Tracks[i].ID != op.TargetID {
			continue
		}
		d.Tracks = append(d.Tracks[:i], d.Tracks[i+1:]...)
		return op.TargetID, nil
	}
	return "", fmt.Errorf("track %s not found", op.TargetID)
}

func applySetTrack(d *Document, op Operation) (string, error) {
	track := findTrack(d, op.TargetID)
	if track == nil {
		return "", fmt.Errorf("track %s not found", op.TargetID)
	}
	if name := trackTitle(op); name != "" {
		track.Name = name
	}
	if op.Mute != nil {
		track.Mute = *op.Mute
	}
	if op.Solo != nil {
		track.Solo = *op.Solo
	}
	if op.GainDB != nil {
		track.GainDB = *op.GainDB
	}
	if op.ClearDuck {
		track.Duck = nil
	}
	if op.Duck != nil {
		duck := *op.Duck
		track.Duck = &duck
	}
	return track.ID, nil
}

func applyAddTrackClip(d *Document, op Operation) (string, error) {
	if op.Clip == nil {
		return "", fmt.Errorf("clip required")
	}
	clip := *op.Clip
	if op.Type == "add_reaction_inset" {
		op.Kind = TrackVideo
		clip.DurationUS = min(clip.DurationUS, DocumentEndUS(*d)-clip.StartUS)
		if clip.DurationUS <= 0 {
			return "", fmt.Errorf("place the inset inside the sequence")
		}
		w, h := float64(d.Width), float64(d.Height)
		clip.X, clip.Y = math.Round(w*.68), math.Round(h*.68)
		clip.Width, clip.Height = math.Round(w*.29), math.Round(h*.29)
		clip.GainDB = -60
	}
	track, err := destinationTrack(d, op)
	if err != nil {
		return "", err
	}
	if op.Type == "add_reaction_inset" && track.Kind != TrackVideo {
		return "", fmt.Errorf("reaction insets need a video track")
	}
	if clip.ID == "" {
		clip.ID = newID()
	}
	if clip.Opacity < 0 {
		clip.Opacity = 0
	}
	track.Clips = append(track.Clips, clip)
	return clip.ID, nil
}

func destinationTrack(d *Document, op Operation) (*Track, error) {
	if id := strings.TrimSpace(op.TrackID); id != "" {
		track := findTrack(d, id)
		if track == nil {
			return nil, fmt.Errorf("track %s not found", id)
		}
		return track, nil
	}
	kind := strings.TrimSpace(op.Kind)
	if kind == "" {
		kind = TrackAudio
	}
	for i := range d.Tracks {
		if d.Tracks[i].Kind == kind {
			return &d.Tracks[i], nil
		}
	}
	name := "Music"
	if kind == TrackVideo {
		name = "Picture"
	}
	d.Tracks = append(d.Tracks, Track{ID: newID(), Kind: kind, Name: name})
	return &d.Tracks[len(d.Tracks)-1], nil
}

func applyRemoveTrackClip(d *Document, op Operation) (string, error) {
	for i := range d.Tracks {
		for j := range d.Tracks[i].Clips {
			if d.Tracks[i].Clips[j].ID != op.TargetID {
				continue
			}
			d.Tracks[i].Clips = append(d.Tracks[i].Clips[:j], d.Tracks[i].Clips[j+1:]...)
			return op.TargetID, nil
		}
	}
	return "", fmt.Errorf("track clip %s not found", op.TargetID)
}

func applyUpdateTrackClip(d *Document, op Operation) (string, error) {
	clip := findTrackClip(d, op.TargetID)
	if clip == nil {
		return "", fmt.Errorf("track clip %s not found", op.TargetID)
	}
	patch := op.ClipPatch
	if patch == nil {
		return "", fmt.Errorf("clip_patch required")
	}
	if patch.VideoID != nil {
		clip.VideoID = *patch.VideoID
	}
	if patch.SourceInUS != nil {
		clip.SourceInUS = *patch.SourceInUS
	}
	if patch.StartUS != nil {
		clip.StartUS = *patch.StartUS
	}
	if patch.DurationUS != nil {
		clip.DurationUS = *patch.DurationUS
	}
	if patch.GainDB != nil {
		clip.GainDB = *patch.GainDB
	}
	if patch.X != nil {
		clip.X = *patch.X
	}
	if patch.Y != nil {
		clip.Y = *patch.Y
	}
	if patch.Width != nil {
		clip.Width = *patch.Width
	}
	if patch.Height != nil {
		clip.Height = *patch.Height
	}
	if patch.Opacity != nil {
		clip.Opacity = *patch.Opacity
	}
	clip.Volume = TrimAutomation(clip.Volume, 0, clip.DurationUS)
	if clip.EQ != nil {
		for i := range clip.EQ.Bands {
			clip.EQ.Bands[i].Gain = TrimAutomation(clip.EQ.Bands[i].Gain, 0, clip.DurationUS)
		}
	}
	return clip.ID, nil
}

func applySetAutomation(d *Document, op Operation) (string, error) {
	clip := findTrackClip(d, op.TargetID)
	if clip == nil {
		return "", fmt.Errorf("track clip %s not found", op.TargetID)
	}
	kind, band, err := parseAutomationParameter(op.Parameter)
	if err != nil {
		return "", err
	}
	points, err := rebaseAutomationTimes(*clip, op.Points)
	if err != nil {
		return "", err
	}
	points = normalizePoints(points)
	if kind == "volume" {
		clip.Volume = points
		return clip.ID, nil
	}
	ensureEQ(clip)
	clip.EQ.Bands[band].Gain = points
	return clip.ID, nil
}

func applySetEQ(d *Document, op Operation) (string, error) {
	clip := findTrackClip(d, op.TargetID)
	if clip == nil {
		return "", fmt.Errorf("track clip %s not found", op.TargetID)
	}
	_, band, err := parseAutomationParameter(op.Parameter)
	if err != nil || !strings.HasPrefix(strings.TrimSpace(op.Parameter), "eq:") {
		return "", fmt.Errorf("set_eq parameter must be eq:0 through eq:%d", EQBandCount-1)
	}
	if op.GainDB == nil && op.EQ == nil {
		return "", fmt.Errorf("gain_db or eq required")
	}
	ensureEQ(clip)
	target := &clip.EQ.Bands[band]
	if op.GainDB != nil {
		gain := *op.GainDB
		target.GainDB = &gain
		target.Gain = nil
	}
	if op.EQ != nil {
		if op.EQ.Type != "" {
			target.Type = op.EQ.Type
		}
		if op.EQ.Freq != 0 {
			target.Freq = op.EQ.Freq
		}
		if op.EQ.Q != 0 {
			target.Q = op.EQ.Q
		}
		if op.EQ.GainDB != nil {
			gain := *op.EQ.GainDB
			target.GainDB = &gain
			target.Gain = nil
		}
	}
	return clip.ID, nil
}

func ensureEQ(clip *TrackClip) {
	if clip.EQ != nil && len(clip.EQ.Bands) == EQBandCount {
		return
	}
	clip.EQ = &ClipEQ{Bands: DefaultEQBands()}
}

func parseAutomationParameter(raw string) (string, int, error) {
	parameter := strings.TrimSpace(raw)
	if parameter == "" || parameter == "volume" {
		return "volume", 0, nil
	}
	if !strings.HasPrefix(parameter, "eq:") {
		return "", 0, fmt.Errorf("parameter must be volume or eq:0 through eq:%d", EQBandCount-1)
	}
	band, err := strconv.Atoi(strings.TrimPrefix(parameter, "eq:"))
	if err != nil || band < 0 || band >= EQBandCount {
		return "", 0, fmt.Errorf("parameter must be volume or eq:0 through eq:%d", EQBandCount-1)
	}
	return "eq", band, nil
}

// rebaseAutomationTimes accepts clip-relative times and project-timeline times.
// A curve whose points already sit inside the clip is left alone.
// A curve that sits inside the clip's project window is shifted by the clip start.
func rebaseAutomationTimes(clip TrackClip, points []AutomationPoint) ([]AutomationPoint, error) {
	if len(points) == 0 {
		return nil, nil
	}
	inside := true
	for _, point := range points {
		if point.TimeUS < 0 || point.TimeUS > clip.DurationUS {
			inside = false
			break
		}
	}
	if inside {
		return points, nil
	}
	start := clip.StartUS
	end := clip.StartUS + clip.DurationUS
	out := append([]AutomationPoint(nil), points...)
	for i, point := range out {
		if point.TimeUS < start || point.TimeUS > end {
			return nil, fmt.Errorf("automation times must increase from 0 through the clip, or use project times from %d through %d", start, end)
		}
		out[i].TimeUS = point.TimeUS - start
	}
	return out, nil
}

// ResolvedTrackDuck fills the attack and release defaults.
func ResolvedTrackDuck(duck TrackDuck) TrackDuck {
	if duck.AttackMS == 0 {
		duck.AttackMS = 10
	}
	if duck.ReleaseMS == 0 {
		duck.ReleaseMS = 200
	}
	if strings.TrimSpace(duck.From) == "" {
		duck.From = "sequence"
	}
	return duck
}

func validateTrackDuck(duck *TrackDuck) error {
	if duck == nil {
		return nil
	}
	from := strings.TrimSpace(duck.From)
	if from != "" && from != "sequence" {
		return fmt.Errorf("duck.from must be sequence")
	}
	if !finite(duck.ThresholdDB) || duck.ThresholdDB < -60 || duck.ThresholdDB > 0 {
		return fmt.Errorf("duck threshold_db must be from -60 to 0")
	}
	if !finite(duck.DepthDB) || duck.DepthDB < 0.5 || duck.DepthDB > 36 {
		return fmt.Errorf("duck depth_db must be from 0.5 to 36")
	}
	resolved := ResolvedTrackDuck(*duck)
	if !finite(resolved.AttackMS) || resolved.AttackMS < 1 || resolved.AttackMS > 200 {
		return fmt.Errorf("duck attack_ms must be from 1 to 200")
	}
	if !finite(resolved.ReleaseMS) || resolved.ReleaseMS < 10 || resolved.ReleaseMS > 2000 {
		return fmt.Errorf("duck release_ms must be from 10 to 2000")
	}
	return nil
}

func normalizePoints(points []AutomationPoint) []AutomationPoint {
	if len(points) == 0 {
		return nil
	}
	out := append([]AutomationPoint(nil), points...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].TimeUS < out[j-1].TimeUS; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func findTrack(d *Document, id string) *Track {
	for i := range d.Tracks {
		if d.Tracks[i].ID == id {
			return &d.Tracks[i]
		}
	}
	return nil
}

func findTrackClip(d *Document, id string) *TrackClip {
	for i := range d.Tracks {
		for j := range d.Tracks[i].Clips {
			if d.Tracks[i].Clips[j].ID == id {
				return &d.Tracks[i].Clips[j]
			}
		}
	}
	return nil
}

func findTrackClipOwner(d *Document, id string) *Track {
	for i := range d.Tracks {
		for _, clip := range d.Tracks[i].Clips {
			if clip.ID == id {
				return &d.Tracks[i]
			}
		}
	}
	return nil
}

// TrackClipPatch changes the fields that are set on one track clip.
type TrackClipPatch struct {
	VideoID    *string  `json:"video_id,omitempty"`
	SourceInUS *int64   `json:"source_in_us,omitempty"`
	StartUS    *int64   `json:"start_us,omitempty"`
	DurationUS *int64   `json:"duration_us,omitempty"`
	GainDB     *float64 `json:"gain_db,omitempty"`
	X          *float64 `json:"x,omitempty"`
	Y          *float64 `json:"y,omitempty"`
	Width      *float64 `json:"width,omitempty"`
	Height     *float64 `json:"height,omitempty"`
	Opacity    *float64 `json:"opacity,omitempty"`
}
