package stitch

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"

	"thirdcoast.systems/rewind/pkg/censor"
	ffmpeg "thirdcoast.systems/rewind/pkg/ffmpeg"
)

// Timeline is the canonical resolved view shared by interactive preview and export.
type Timeline struct {
	AudioMarkers    []AudioMarker            `json:"audio_markers,omitempty"`
	Effects         []ffmpeg.TimedEffect     `json:"effects,omitempty"`
	OverlayClocks   map[string][]ClockSpan   `json:"overlay_clocks,omitempty"`
	TimingPending   bool                     `json:"timing_pending,omitempty"`
	DurationUS      int64                    `json:"duration_us"`
	CensorMode      string                   `json:"censor_mode,omitempty"`
	CensorToneHz    float64                  `json:"censor_tone_hz,omitempty"`
	CensorClipID    string                   `json:"censor_clip_id,omitempty"`
	Width           int                      `json:"width"`
	Height          int                      `json:"height"`
	FPS             float64                  `json:"fps"`
	Segments        []TimelineSegment        `json:"segments"`
	Overlays        []Overlay                `json:"overlays"`
	Captions        []TimelineCaption        `json:"captions"`
	PreviewCaptions []TimelineCaption        `json:"preview_captions"`
	CensorIntervals []TimelineCensorInterval `json:"censor_intervals"`
	// FallbackWords are flagged words beeped without a stored word time.
	// Empty means every bleep used a word time.
	FallbackWords []string `json:"fallback_words,omitempty"`
	// WordTimingVideoIDs are sources whose flagged words have no stored time.
	// Preview keeps playing. The bleeps stay on CensorIntervals.
	WordTimingVideoIDs []string `json:"word_timing_video_ids,omitempty"`
	// WordTimingNote is a non-blocking preview status. It does not stop playback.
	WordTimingNote string `json:"word_timing_note,omitempty"`
	// Tracks are the extra audio and video lanes. The sequence stays in Segments.
	Tracks []TimelineTrack `json:"tracks,omitempty"`
	// ProjectGainDB is the master trim added to every extra-track clip.
	ProjectGainDB float64 `json:"project_gain_db,omitempty"`
}

// TimelineTrack is one extra lane in the resolved timeline.
type TimelineTrack struct {
	ID     string              `json:"id"`
	Kind   string              `json:"kind"`
	Name   string              `json:"name"`
	Mute   bool                `json:"mute,omitempty"`
	Solo   bool                `json:"solo,omitempty"`
	GainDB float64             `json:"gain_db,omitempty"`
	Heard  bool                `json:"heard"`
	Shown  bool                `json:"shown"`
	Clips  []TimelineTrackClip `json:"clips,omitempty"`
}

// TimelineTrackClip is one source placed on an extra lane.
type TimelineTrackClip struct {
	ID         string            `json:"id"`
	VideoID    string            `json:"video_id,omitempty"`
	SourceURL  string            `json:"source_url,omitempty"`
	StartUS    int64             `json:"start_us"`
	EndUS      int64             `json:"end_us"`
	SourceInUS int64             `json:"source_in_us"`
	DurationUS int64             `json:"duration_us"`
	GainDB     float64           `json:"gain_db,omitempty"`
	X          float64           `json:"x,omitempty"`
	Y          float64           `json:"y,omitempty"`
	Width      float64           `json:"width,omitempty"`
	Height     float64           `json:"height,omitempty"`
	Opacity    float64           `json:"opacity,omitempty"`
	Volume     []AutomationPoint `json:"volume,omitempty"`
	EQ         *ClipEQ           `json:"eq,omitempty"`
	VolumePath string            `json:"volume_path,omitempty"`
	UnityY     float64           `json:"unity_y,omitempty"`
	Audible    bool              `json:"audible"`
	Shown      bool              `json:"shown"`
}

// TimelineSegment describes one resolved cut in project and source coordinates.
type TimelineSegment struct {
	SourceRate         float64              `json:"source_rate,omitempty"`
	ID                 string               `json:"id"`
	Type               string               `json:"type"`
	Text               string               `json:"text,omitempty"`
	Legacy             json.RawMessage      `json:"legacy,omitempty"`
	VideoID            string               `json:"video_id,omitempty"`
	ClipID             string               `json:"clip_id,omitempty"`
	ExportJobID        string               `json:"export_job_id,omitempty"`
	SourceURL          string               `json:"source_url,omitempty"`
	StartUS            int64                `json:"start_us"`
	EndUS              int64                `json:"end_us"`
	DurationUS         int64                `json:"duration_us"`
	SourceInUS         int64                `json:"source_in_us"`
	SourceOutUS        int64                `json:"source_out_us"`
	GainDB             float64              `json:"gain_db,omitempty"`
	Transition         *Transition          `json:"transition,omitempty"`
	PreviewFilter      string               `json:"preview_filter,omitempty"`
	InheritPictureLook bool                 `json:"inherit_picture_look,omitempty"`
	Layout             *TeaserLayout        `json:"layout,omitempty"`
	Crops              []CameraCrop         `json:"crops,omitempty"`
	Shots              []CameraShot         `json:"shots,omitempty"`
	LayoutSpans        []TimelineLayoutSpan `json:"layout_spans,omitempty"`
	CameraSpans        []TimelineCameraSpan `json:"camera_spans,omitempty"`
	// AudioSplit is set when this cut's sound does not follow the picture.
	// AudioStartUS and AudioEndUS are project times.
	AudioSplit      bool  `json:"audio_split,omitempty"`
	AudioSourceInUS int64 `json:"audio_source_in_us,omitempty"`
	AudioStartUS    int64 `json:"audio_start_us,omitempty"`
	AudioEndUS      int64 `json:"audio_end_us,omitempty"`
}

// TimelineLayoutSpan is one static crop/layout interval resolved from keyframes.
type TimelineLayoutSpan struct {
	StartUS       int64          `json:"start_us"`
	EndUS         int64          `json:"end_us"`
	SourceStartUS int64          `json:"source_start_us"`
	SourceEndUS   int64          `json:"source_end_us"`
	Layout        *TeaserLayout  `json:"layout"`
	Panes         []TimelinePane `json:"panes"`
}

// TimelineCameraSpan is a camera crop interval resolved to project time.
type TimelineCameraSpan struct {
	StartUS       int64                 `json:"start_us"`
	EndUS         int64                 `json:"end_us"`
	Crop          CameraCrop            `json:"crop"`
	Panes         []TimelinePane        `json:"panes"`
	TransitionOut *CameraShotTransition `json:"transition_out,omitempty"`
}

// TimelinePane describes a normalized output rectangle and its source crop.
type TimelinePane struct {
	Crop         TeaserCrop `json:"crop"`
	AspectRatio  float64    `json:"aspect_ratio,omitempty"`
	SourceWidth  int        `json:"source_width,omitempty"`
	SourceHeight int        `json:"source_height,omitempty"`
	Fit          string     `json:"fit,omitempty"`
	Left         float64    `json:"left"`
	Top          float64    `json:"top"`
	Width        float64    `json:"width"`
	Height       float64    `json:"height"`
	Anchor       string     `json:"anchor,omitempty"`
}

// TimelineCaption is a caption clipped to its visible segment bounds.
type TimelineCaption struct {
	Caption
}

// TimelineCensorInterval is one flagged-word bleep on the project timeline.
type TimelineCensorInterval struct {
	Occurrence     *censor.Occurrence `json:"-"`
	ID             string             `json:"id"`
	SegmentID      string             `json:"segment_id"`
	VideoID        string             `json:"video_id,omitempty"`
	Word           string             `json:"word"`
	WordStartUS    int64              `json:"word_start_us"`
	WordEndUS      int64              `json:"word_end_us"`
	StartUS        int64              `json:"start_us"`
	EndUS          int64              `json:"end_us"`
	SourceMeasured bool               `json:"source_measured,omitempty"`
	// Manual is a hand-placed bleep. Word is its label.
	Manual bool `json:"manual,omitempty"`
	// Untimed is set when this bleep did not come from a stored word time.
	Untimed bool `json:"untimed,omitempty"`
}

// WordTimingPreviewNote is shown when preview plays and a flagged word has no stored time.
const WordTimingPreviewNote = "Some flagged words need timing repair. Their source audio plays in preview."

// TimelineSources holds the source transcript cues and titles required by censor resolution.
// Speechless marks a source whose probe has no speech audio, so censor does not ask it for word timings.
// LenientWordTiming keeps the preview playing when a flagged word has no stored time.
type TimelineSources struct {
	Cues              map[string][]censor.RichCue
	Titles            map[string]string
	Dimensions        map[string]SourceDimensions
	Speechless        map[string]bool
	LenientWordTiming bool
}

type SourceDimensions struct{ Width, Height int }

// ResolveProjectCensorSettings selects an explicit request, saved project setting, or creation default.
func ResolveProjectCensorSettings(project, explicit, creationDefault *censor.Options) (*censor.Options, error) {
	selected := explicit
	fromDefault := false
	if selected == nil {
		selected = project
	}
	if selected == nil {
		selected = creationDefault
		fromDefault = selected != nil
	}
	if selected == nil {
		return nil, nil
	}
	options := *selected
	options.Normalize()
	if err := options.Valid(); err != nil {
		return nil, err
	}
	if !options.Enabled && fromDefault {
		return nil, nil
	}
	return &options, nil
}

// TimelineCensorResolution contains the placed intervals and flagged words that still lack word times.
// FallbackWords were beeped from a cue, the nearest timed words, or the segment.
// Empty means every interval used a stored word time.
type TimelineCensorResolution struct {
	Intervals     []TimelineCensorInterval
	Unaligned     []censor.Hit
	FallbackWords []string
}

// ProjectTimeline resolves cuts, crops, captions, word timings, and censor intervals once.
// Caption word times are in project coordinates; intervals are clipped to both cue and cut.
func ProjectTimeline(d Document, censorOptions *censor.Options, sourceCueSets ...map[string][]censor.RichCue) (Timeline, error) {
	var cues map[string][]censor.RichCue
	if len(sourceCueSets) > 0 {
		cues = sourceCueSets[0]
	}
	return projectTimeline(d, censorOptions, TimelineSources{Cues: cues})
}

// ProjectTimelineWithSources resolves censor intervals and includes source titles in errors.
func ProjectTimelineWithSources(d Document, censorOptions *censor.Options, sources TimelineSources) (Timeline, error) {
	return projectTimeline(d, censorOptions, sources)
}

// sourceRate matches the renderer. Layout-only cuts use the output span,
// and a zero rate represents normal playback.
func (s Segment) sourceRate() float64 {
	if s.Layout != nil && len(s.Shots) == 0 {
		return 0
	}
	return s.Speed
}

func projectTimeline(d Document, censorOptions *censor.Options, sources TimelineSources) (Timeline, error) {
	if err := Validate(d); err != nil {
		return Timeline{}, fmt.Errorf("project timeline: %w", err)
	}
	out := Timeline{Width: d.Width, Height: d.Height, FPS: d.FPS, Segments: []TimelineSegment{}, Overlays: clone(d.Overlays), Captions: []TimelineCaption{}, PreviewCaptions: []TimelineCaption{}, CensorIntervals: []TimelineCensorInterval{}}
	byID := make(map[string]TimelineSegment, len(d.Segments))
	out.Effects = clone(d.Effects)
	out.AudioMarkers = clone(d.AudioMarkers)
	cuts := make(map[string]censor.Cut, len(d.Segments))
	for _, resolved := range Resolve(d) {
		s := resolved.Segment
		seg := TimelineSegment{ID: s.ID, Type: s.Type, Text: s.Text, Legacy: append([]byte(nil), s.Legacy...), VideoID: s.VideoID, ClipID: s.ClipID, ExportJobID: s.ExportJobID, SourceURL: timelineSourceURL(s.VideoID, s.ExportJobID), StartUS: s.StartUS, EndUS: resolved.EndUS, DurationUS: resolved.EndUS - s.StartUS, SourceInUS: s.SourceInUS, SourceOutUS: s.SourceInUS + resolved.EndUS - s.StartUS, Transition: clone(s.Transition), Layout: cloneLayout(s.Layout), Crops: clone(s.Crops), Shots: clone(s.Shots)}
		seg.GainDB = s.GainDB
		cut := censorCutForSegment(s)
		cuts[s.ID] = cut
		seg.SourceRate = s.sourceRate()
		if seg.SourceRate > 0 {
			seg.SourceOutUS = seg.SourceInUS + int64(math.Round(float64(seg.DurationUS)*seg.SourceRate))
		}
		look := s.Look
		seg.InheritPictureLook = look == nil
		if seg.InheritPictureLook {
			look = d.Settings.Picture
		}
		if look != nil {
			seg.PreviewFilter = look.PreviewCSS()
		}
		spans, err := timelineLayoutSpans(s.Layout, s.StartUS, s.SourceInUS, seg.DurationUS, d.Width, d.Height)
		if err != nil {
			return Timeline{}, fmt.Errorf("project timeline segment %s layout: %w", s.ID, err)
		}
		seg.LayoutSpans = spans
		seg.CameraSpans, err = ResolveCameraSpans(s.Shots, s.Crops, s.ClipStartUS, s.SourceInUS, seg.DurationUS, s.StartUS, seg.SourceRate)
		if err != nil {
			return Timeline{}, fmt.Errorf("project timeline segment %s camera: %w", s.ID, err)
		}
		if s.AudioSplit {
			seg.AudioSplit = true
			seg.AudioSourceInUS = s.SoundInUS()
			seg.AudioStartUS = s.SoundTimelineStartUS()
			seg.AudioEndUS = seg.AudioStartUS + (s.SoundOutUS() - s.SoundInUS())
		}
		if dimensions, ok := sources.Dimensions[s.VideoID]; ok {
			fit := "cover"
			if s.Layout != nil && s.Layout.Fit != "" {
				fit = s.Layout.Fit
			}
			for i := range seg.LayoutSpans {
				for j := range seg.LayoutSpans[i].Panes {
					applyPaneSourceGeometry(&seg.LayoutSpans[i].Panes[j], dimensions, fit, d.Width, d.Height)
				}
			}
			for i := range seg.CameraSpans {
				for j := range seg.CameraSpans[i].Panes {
					applyPaneSourceGeometry(&seg.CameraSpans[i].Panes[j], dimensions, "cover", d.Width, d.Height)
				}
			}
			if len(seg.LayoutSpans) == 0 && len(seg.CameraSpans) == 0 && s.VideoID != "" {
				seg.LayoutSpans = []TimelineLayoutSpan{{StartUS: seg.StartUS, EndUS: seg.EndUS, SourceStartUS: seg.SourceInUS, SourceEndUS: seg.SourceOutUS, Panes: []TimelinePane{{Crop: TeaserCrop{X: 0, Y: 0, Width: 1, Height: 1}, Left: 0, Top: 0, Width: 1, Height: 1}}}}
				applyPaneSourceGeometry(&seg.LayoutSpans[0].Panes[0], dimensions, fit, d.Width, d.Height)
			}
		}
		out.Segments = append(out.Segments, seg)
		byID[s.ID] = seg
		if resolved.EndUS > out.DurationUS {
			out.DurationUS = resolved.EndUS
		}
	}
	for _, c := range d.Captions {
		start, end := c.StartUS, c.EndUS
		if seg, ok := byID[c.SegmentID]; ok {
			if start < seg.StartUS {
				start = seg.StartUS
			}
			if end > seg.EndUS {
				end = seg.EndUS
			}
		} else if c.SegmentID != "" {
			continue
		}
		if end <= start {
			continue
		}
		c.StartUS, c.EndUS = start, end
		c.Words = clipCaptionWords(c.Words, start, end)
		out.Captions = append(out.Captions, TimelineCaption{Caption: c})
		previewCaption := c
		if censorOptions != nil && censorOptions.Enabled {
			maskOptions := *censorOptions
			maskOptions.Normalize()
			previewCaption.Text = censor.MaskText(previewCaption.Text, maskOptions)
			previewCaption.Words = append([]Word(nil), previewCaption.Words...)
			for i := range previewCaption.Words {
				previewCaption.Words[i].Text = censor.MaskText(previewCaption.Words[i].Text, maskOptions)
			}
		}
		out.PreviewCaptions = append(out.PreviewCaptions, TimelineCaption{Caption: previewCaption})
	}
	if censorOptions != nil && censorOptions.Enabled {
		opts := *censorOptions
		opts.Normalize()
		if err := opts.Valid(); err != nil {
			return Timeline{}, fmt.Errorf("project timeline censor: %w", err)
		}
		out.CensorMode = opts.Mode
		out.CensorToneHz = opts.ToneHz
		cuesByVideo := sources.Cues
		// Matching depends on source timing and project options. Only placement
		// depends on the cut, so scan each transcript once per timeline.
		type sourceMatches struct {
			hasTiming bool
			hits      []censor.Hit
		}
		matches := make(map[string]sourceMatches)
		for _, seg := range out.Segments {
			if seg.Type == "gap" || seg.VideoID == "" || sources.Speechless[seg.VideoID] {
				continue
			}
			cues, ok := cuesByVideo[seg.VideoID]
			if !ok || len(cues) == 0 {
				if sources.LenientWordTiming {
					noteWordTimingVideo(&out, seg.VideoID)
					continue
				}
				return Timeline{}, missingTimelineWordTimings(seg.VideoID, sources.Titles[seg.VideoID])
			}
			match, scanned := matches[seg.VideoID]
			if !scanned {
				match.hasTiming = hasValidSourceWord(cues)
				match.hits = censor.WordHits(cues, opts)
				matches[seg.VideoID] = match
			}
			if !match.hasTiming && len(match.hits) == 0 {
				if sources.LenientWordTiming {
					noteWordTimingVideo(&out, seg.VideoID)
					continue
				}
				return Timeline{}, missingTimelineWordTimings(seg.VideoID, sources.Titles[seg.VideoID])
			}
			if !match.hasTiming {
				noteWordTimingVideo(&out, seg.VideoID)
			}
			cut := cuts[seg.ID]
			resolution := placeCensorHits(match.hits, opts, cut)
			if len(resolution.Unaligned) > 0 || len(resolution.FallbackWords) > 0 {
				noteWordTimingVideo(&out, seg.VideoID)
			}
			out.CensorIntervals = append(out.CensorIntervals, resolution.Intervals...)
			for _, word := range resolution.FallbackWords {
				out.FallbackWords = rememberWord(out.FallbackWords, word)
			}
		}
		if len(out.WordTimingVideoIDs) > 0 {
			out.WordTimingNote = WordTimingPreviewNote
		}
	}
	for _, mark := range d.CensorMarks {
		label := strings.TrimSpace(mark.Label)
		if label == "" {
			label = "bleep"
		}
		out.CensorIntervals = append(out.CensorIntervals, TimelineCensorInterval{
			ID: mark.ID, Word: label, WordStartUS: mark.StartUS, WordEndUS: mark.EndUS,
			StartUS: mark.StartUS, EndUS: mark.EndUS, Manual: true,
		})
	}
	if len(d.CensorMarks) > 0 && out.CensorMode == "" {
		out.CensorMode = "tone"
		if out.CensorToneHz <= 0 {
			out.CensorToneHz = 1000
		}
	}
	sort.SliceStable(out.CensorIntervals, func(i, j int) bool { return out.CensorIntervals[i].StartUS < out.CensorIntervals[j].StartUS })
	out.ProjectGainDB = d.Settings.AudioGain
	out.Tracks = projectTracks(d)
	for _, track := range d.Tracks {
		for _, clip := range track.Clips {
			if end := clip.StartUS + clip.DurationUS; end > out.DurationUS {
				out.DurationUS = end
			}
		}
	}
	out.OverlayClocks = overlayClocks(out, nil)
	return out, nil
}

func projectTracks(d Document) []TimelineTrack {
	out := make([]TimelineTrack, 0, len(d.Tracks))
	for i, track := range d.Tracks {
		heard := TrackHeard(d.Tracks, i)
		shown := TrackShown(d.Tracks, i)
		row := TimelineTrack{ID: track.ID, Kind: track.Kind, Name: track.Name, Mute: track.Mute, Solo: track.Solo, GainDB: track.GainDB, Heard: heard, Shown: shown}
		for _, clip := range track.Clips {
			row.Clips = append(row.Clips, TimelineTrackClip{
				ID: clip.ID, VideoID: clip.VideoID, SourceURL: timelineSourceURL(clip.VideoID, ""),
				StartUS: clip.StartUS, EndUS: clip.StartUS + clip.DurationUS, SourceInUS: clip.SourceInUS, DurationUS: clip.DurationUS,
				GainDB: clip.GainDB, X: clip.X, Y: clip.Y, Width: clip.Width, Height: clip.Height, Opacity: clip.ShownOpacity(),
				Volume: append([]AutomationPoint(nil), clip.Volume...), EQ: cloneEQ(clip.EQ),
				VolumePath: AutomationSVGPath(clip.Volume, clip.DurationUS, 0, -60, 24), UnityY: AutomationUnityY(-60, 24),
				Audible: heard, Shown: shown,
			})
		}
		out = append(out, row)
	}
	return out
}

func cloneEQ(eq *ClipEQ) *ClipEQ {
	if eq == nil {
		return nil
	}
	copied := *eq
	copied.Bands = append([]EQBand(nil), eq.Bands...)
	for i := range copied.Bands {
		copied.Bands[i].Gain = append([]AutomationPoint(nil), eq.Bands[i].Gain...)
	}
	return &copied
}

func timelineSourceURL(videoID, exportJobID string) string {
	if videoID != "" {
		return "/api/videos/" + url.PathEscape(videoID) + "/stream"
	}
	if exportJobID != "" {
		return "/api/stitch/" + url.PathEscape(exportJobID) + "/stream"
	}
	return ""
}

func applyPaneSourceGeometry(pane *TimelinePane, dimensions SourceDimensions, fit string, canvasWidth, canvasHeight int) {
	if pane == nil {
		return
	}
	pane.SourceWidth, pane.SourceHeight, pane.Fit = dimensions.Width, dimensions.Height, fit
	if pane.Anchor == "bottom-right" && dimensions.Width > 0 && dimensions.Height > 0 && pane.Crop.Width > 0 && pane.Crop.Height > 0 {
		pane.AspectRatio = float64(dimensions.Width) * pane.Crop.Width / (float64(dimensions.Height) * pane.Crop.Height)
		if pane.AspectRatio > 0 && canvasHeight > 0 {
			pane.Height = pane.Width * float64(canvasWidth) / (pane.AspectRatio * float64(canvasHeight))
		}
	}
}

func missingTimelineWordTimings(videoID, title string) error {
	return fmt.Errorf("censor: video %s %q has no word timings; re-transcribe it", videoID, title)
}

func noteWordTimingVideo(out *Timeline, videoID string) {
	if out == nil || videoID == "" {
		return
	}
	for _, id := range out.WordTimingVideoIDs {
		if id == videoID {
			return
		}
	}
	out.WordTimingVideoIDs = append(out.WordTimingVideoIDs, videoID)
}

func hasValidSourceWord(cues []censor.RichCue) bool {
	for _, cue := range cues {
		for _, word := range cue.Words {
			if censor.WordValid(word, cue.Start, cue.End) {
				return true
			}
		}
	}
	return false
}

func rememberWord(words []string, word string) []string {
	word = strings.TrimSpace(word)
	if word == "" {
		return words
	}
	for _, have := range words {
		if have == word {
			return words
		}
	}
	return append(words, word)
}

// ResolveCameraSpans maps clip-relative shots to the visible segment and binds each crop.
func ResolveCameraSpans(shots []CameraShot, crops []CameraCrop, clipStartUS, sourceInUS, durationUS, projectStartUS int64, rates ...float64) ([]TimelineCameraSpan, error) {
	if len(shots) == 0 || durationUS <= 0 {
		return nil, nil
	}
	byID := make(map[string]CameraCrop, len(crops))
	for _, crop := range crops {
		byID[crop.ID] = crop
	}
	clipStart := clipStartUS
	if clipStart == 0 {
		clipStart = sourceInUS
	}
	rate := 1.0
	if len(rates) > 0 && rates[0] > 0 {
		rate = rates[0]
	}
	offset, duration := float64(sourceInUS-clipStart)/1e6, float64(durationUS)*rate/1e6
	out := make([]TimelineCameraSpan, 0, len(shots))
	for i, shot := range shots {
		crop, ok := byID[shot.CropID]
		if !ok {
			return nil, fmt.Errorf("shot[%d] references missing crop %q", i, shot.CropID)
		}
		start, end := shot.Start-offset, shot.End-offset
		if start < 0 {
			start = 0
		}
		if end > duration {
			end = duration
		}
		if end <= start {
			continue
		}
		paneCrop := TeaserCrop{X: crop.X, Y: crop.Y, Width: crop.Width, Height: crop.Height, Name: crop.Name}
		span := TimelineCameraSpan{StartUS: projectStartUS + int64(math.Round(start*1e6/rate)), EndUS: projectStartUS + int64(math.Round(end*1e6/rate)), Crop: crop, Panes: []TimelinePane{{Crop: paneCrop, Width: 1, Height: 1}}}
		if shot.TransitionOut != nil && shot.TransitionOut.Duration > 0 {
			tr := *shot.TransitionOut
			shotDur := end - start
			if tr.Duration >= shotDur {
				tr.Duration = shotDur / 2
			}
			if tr.Duration > 0 {
				tr.Duration /= rate
				span.TransitionOut = &tr
			}
		}
		out = append(out, span)
	}
	return out, nil
}

func timelineLayoutSpans(layout *TeaserLayout, startUS, sourceInUS, durationUS int64, width, height int) ([]TimelineLayoutSpan, error) {
	if layout == nil {
		return nil, nil
	}
	converted := &ffmpeg.Layout{Mode: layout.Mode, Split: layout.Split, Fit: layout.Fit}
	for _, crop := range layout.Crops {
		converted.Crops = append(converted.Crops, ffmpeg.LayoutCrop{X: crop.X, Y: crop.Y, Width: crop.Width, Height: crop.Height})
	}
	for _, key := range layout.Keyframes {
		kf := ffmpeg.LayoutKeyframe{At: key.At, Split: key.Split}
		for _, crop := range key.Crops {
			kf.Crops = append(kf.Crops, ffmpeg.LayoutCrop{X: crop.X, Y: crop.Y, Width: crop.Width, Height: crop.Height})
		}
		converted.Keyframes = append(converted.Keyframes, kf)
	}
	spans := ffmpeg.SplitLayout(converted, float64(durationUS)/1e6)
	out := make([]TimelineLayoutSpan, 0, len(spans))
	for _, span := range spans {
		static := &TeaserLayout{Mode: span.Layout.Mode, Split: span.Layout.Split, Fit: span.Layout.Fit}
		namedCrops := layout.Crops
		for _, key := range layout.Keyframes {
			if key.At <= span.At {
				namedCrops = key.Crops
			}
		}
		for i, crop := range span.Layout.Crops {
			name := ""
			if i < len(namedCrops) {
				name = namedCrops[i].Name
			}
			static.Crops = append(static.Crops, TeaserCrop{X: crop.X, Y: crop.Y, Width: crop.Width, Height: crop.Height, Name: name})
		}
		at, end := int64(math.Round(span.At*1e6)), int64(math.Round((span.At+span.Duration)*1e6))
		panes, paneErr := TimelinePanes(static, width, height)
		if paneErr != nil {
			return nil, paneErr
		}
		out = append(out, TimelineLayoutSpan{StartUS: startUS + at, EndUS: startUS + end, SourceStartUS: sourceInUS + at, SourceEndUS: sourceInUS + end, Layout: static, Panes: panes})
	}
	return out, nil
}

// TimelinePanes resolves output pane positions using the ffmpeg layout split rules.
func TimelinePanes(layout *TeaserLayout, width, height int) ([]TimelinePane, error) {
	if layout == nil {
		return nil, nil
	}
	converted := &ffmpeg.Layout{Mode: layout.Mode, Split: layout.Split, Fit: layout.Fit}
	for _, crop := range layout.Crops {
		converted.Crops = append(converted.Crops, ffmpeg.LayoutCrop{X: crop.X, Y: crop.Y, Width: crop.Width, Height: crop.Height})
	}
	resolved, err := ffmpeg.ResolveLayoutPanes(converted, width, height)
	if err != nil {
		return nil, err
	}
	out := make([]TimelinePane, 0, len(resolved))
	for i, p := range resolved {
		name := ""
		if i < len(layout.Crops) {
			name = layout.Crops[i].Name
		}
		out = append(out, TimelinePane{Crop: TeaserCrop{X: p.Crop.X, Y: p.Crop.Y, Width: p.Crop.Width, Height: p.Crop.Height, Name: name}, AspectRatio: float64(width) / float64(height), Left: float64(p.X) / float64(width), Top: float64(p.Y) / float64(height), Width: float64(p.Width) / float64(width), Height: float64(p.Height) / float64(height), Anchor: p.Anchor})
	}
	return out, nil
}

// CensorIntervalsForCut applies the shared word matching and pad placement to one source cut.
func CensorIntervalsForCut(cues []censor.RichCue, opts censor.Options, cut censor.Cut) ([]TimelineCensorInterval, error) {
	resolution, err := ResolveCensorCut(cues, opts, cut)
	return resolution.Intervals, err
}

// ResolveCensorCut matches words once and applies source-to-project placement for one cut.
func ResolveCensorCut(cues []censor.RichCue, opts censor.Options, cut censor.Cut) (TimelineCensorResolution, error) {
	if !opts.Enabled || cut.Duration <= 0 {
		return TimelineCensorResolution{Intervals: []TimelineCensorInterval{}}, nil
	}
	opts.Normalize()
	if err := opts.Valid(); err != nil {
		return TimelineCensorResolution{}, err
	}
	return placeCensorHits(censor.WordHits(cues, opts), opts, cut), nil
}

func placeCensorHits(hits []censor.Hit, opts censor.Options, cut censor.Cut) TimelineCensorResolution {
	result := TimelineCensorResolution{Intervals: []TimelineCensorInterval{}, Unaligned: []censor.Hit{}}
	for _, hit := range hits {
		if !hit.Aligned && cueOverlapsTimelineCut(hit, cut) {
			result.Unaligned = append(result.Unaligned, hit)
		}
		for _, beep := range censor.Place([]censor.Hit{hit}, []censor.Cut{cut}, opts.PadMS/1000) {
			start, end := int64(math.Round(beep.Start*1e6)), int64(math.Round(beep.End*1e6))
			if end <= start {
				continue
			}
			result.Intervals = append(result.Intervals, TimelineCensorInterval{
				ID: cut.SegmentID + ":" + beep.Word + ":" + fmt.Sprint(start), SegmentID: cut.SegmentID, VideoID: cut.VideoID,
				Word: beep.Word, WordStartUS: int64(math.Round(beep.WordStart * 1e6)), WordEndUS: int64(math.Round(beep.WordEnd * 1e6)), StartUS: start, EndUS: end,
				Untimed: beep.Untimed, SourceMeasured: hit.SourceMeasured, Occurrence: hit.Occurrence,
			})
			if beep.Untimed {
				result.FallbackWords = rememberWord(result.FallbackWords, beep.Word)
			}
		}
	}
	return result
}

func cueOverlapsTimelineCut(hit censor.Hit, cut censor.Cut) bool {
	return cut.OverlapsSource(hit.CueStart, hit.CueEnd)
}

func clipCaptionWords(words []Word, start, end int64) []Word {
	out := make([]Word, 0, len(words))
	for _, w := range words {
		if w.StartUS < start || w.EndUS > end {
			continue
		}
		out = append(out, w)
	}
	return out
}
