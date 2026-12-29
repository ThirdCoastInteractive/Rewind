package creative

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/stitch"
)

func init() {
	register("audio_mix", "Render up to 30s MP3 preview. clips=[{source,in_us,start_us,duration_us,fit_us?,pitch?,quality?,loops?,gain_db?,mute?,solo?,volume?:[{time_us,value}],fade_in_us?,fade_out_us?,effects?:[{kind,value}]}]. Optional target_lufs, preview_us (offset), preview_duration_us. audio_render saves up to 600s.", false, audioMix(false))
	register("audio_render", "Save stereo audio to shared storage. Same clips as audio_mix. format=mp3 (default) or wav (48 kHz PCM). Use returned blob in a new music_take with refs to original sources.", true, audioMix(true))
	register("audio_stems", "Separate source, start_us?, duration_us? up to 120s. Default method=bands returns approximate center vocal, bass, percussion and side accompaniment blobs. method=demucs needs installed htdemucs and returns four WAV stems.", true, audioStems)
	register("audio_stitch", "Create editable Stitch lanes from archive clips. Same clips as audio_mix without rack, pitch or stretch. Include markers from audio_analyze in timeline time. Optional title.", true, audioStitch)
	validators = append(validators, func(p Project) error {
		for _, item := range p.Items {
			if item.Kind == "music_take" {
				if _, err := musicSource(p, item.ID); err != nil {
					return fmt.Errorf("%s: %w", item.Name, err)
				}
			}
			if item.Kind == "audio_mix" {
				var m audioMixSpec
				if err := audioDecode(item.Data, &m); err != nil {
					return err
				}
				if err := m.validate(); err != nil {
					return fmt.Errorf("%s: %w", item.Name, err)
				}
			}
		}
		return nil
	})
}

// A rendered take owns its new file. A version linked to another item
// without a file follows that shared source, including its archive linkage.
func musicSource(p Project, id string) (string, error) {
	seen := map[string]bool{}
	for {
		item, ok := p.Items[id]
		if !ok || item.Kind != "music_take" {
			return id, nil
		}
		if seen[id] || len(seen) >= 32 {
			return "", errors.New("cyclic or excessively deep music source")
		}
		seen[id] = true
		for _, key := range []string{"blob", "video_id", "bed_id", "library_version_id"} {
			if vstr(item.Data, key) != "" {
				return id, nil
			}
		}
		source := vstr(item.Data, "source")
		if source == "" {
			for _, ref := range item.Refs {
				switch p.Items[ref].Kind {
				case "music_take", "media", "bumper", "sample":
					if source != "" {
						return "", errors.New("specify data.source when linking several recordings")
					}
					source = ref
				}
			}
		}
		if source == "" {
			return id, nil
		}
		if _, ok := p.Items[source]; !ok {
			if _, err := uuid.Parse(source); err != nil {
				return "", errors.New("missing music source")
			}
		}
		id = source
	}
}

type audioEffect struct {
	Kind  string  `json:"kind"`
	Value float64 `json:"value"`
}
type audioClip struct {
	Source   string                   `json:"source"`
	Name     string                   `json:"name"`
	In       int64                    `json:"in_us"`
	Start    int64                    `json:"start_us"`
	Duration int64                    `json:"duration_us"`
	Fit      int64                    `json:"fit_us"`
	Pitch    float64                  `json:"pitch"`
	Quality  string                   `json:"quality"`
	Loops    int                      `json:"loops"`
	Gain     float64                  `json:"gain_db"`
	Mute     bool                     `json:"mute"`
	Solo     bool                     `json:"solo"`
	FadeIn   int64                    `json:"fade_in_us"`
	FadeOut  int64                    `json:"fade_out_us"`
	Effects  []audioEffect            `json:"effects"`
	Volume   []stitch.AutomationPoint `json:"volume"`
}
type audioMixSpec struct {
	Format  string      `json:"format"`
	Title   string      `json:"title"`
	Clips   []audioClip `json:"clips"`
	Target  float64     `json:"target_lufs"`
	Offset  int64       `json:"preview_us"`
	Window  int64       `json:"preview_duration_us"`
	Markers []audioMark `json:"markers"`
}

func (c audioClip) length() int64 {
	if c.Fit > 0 {
		return c.Fit
	}
	return c.Duration
}

func (m audioMixSpec) end() int64 {
	var end int64
	for _, c := range m.Clips {
		end = max(end, c.Start+c.length()*int64(max(1, c.Loops)))
	}
	return end
}

func (m audioMixSpec) validate() error {
	if m.Format != "" && m.Format != "wav" && m.Format != "mp3" {
		return errors.New("choose wav or mp3")
	}
	if len(m.Clips) == 0 || len(m.Clips) > 24 {
		return errors.New("supply 1–24 clips")
	}
	if m.Target != 0 && (m.Target < -40 || m.Target > -6) {
		return errors.New("target must be −40 to −6 LUFS")
	}
	var total, buffered int64
	for _, c := range m.Clips {
		if c.Quality != "" && c.Quality != "standard" && c.Quality != "studio" {
			return errors.New("stretch quality must be standard or studio")
		}
		if c.Source == "" || c.Duration < 1000 || c.Duration > 600e6 || c.In < 0 || c.In > 7*86400e6 || c.Start < 0 || c.Start > 600e6 || c.Loops < 0 || c.Loops > 32 || c.Fit < 0 || c.Fit > 600e6 || c.length()*4 < c.Duration || c.length() > 4*c.Duration || c.Gain < -60 || c.Gain > 24 || math.Abs(c.Pitch) > 12 || c.FadeIn < 0 || c.FadeIn > c.length() || c.FadeOut < 0 || c.FadeOut > c.length() || len(c.Effects) > 12 || len(c.Volume) > 64 {
			return errors.New("clip out of range (1ms–600s, gain −60…24 dB, fit 0.25–4×, pitch ±12, 32 loops, 12 effects, 64 gain points)")
		}
		last := int64(-1)
		for _, v := range c.Volume {
			if v.TimeUS <= last || v.TimeUS > c.length() || v.Value < -60 || v.Value > 24 || math.Abs(v.Curve) > 1 {
				return errors.New("volume points must increase inside clip and use −60…24 dB")
			}
			last = v.TimeUS
		}
		tapeStops := 0
		for _, fx := range c.Effects {
			switch fx.Kind {
			case "tape_stop":
				tapeStops++
				if tapeStops > 1 || c.length() < 100000 {
					return errors.New("one tape stop is supported per clip of at least 100ms")
				}
			case "reverse":
				buffered += c.length()
			}
			if _, err := fx.filter(); err != nil {
				return err
			}
		}
		if c.Loops > 1 {
			buffered += c.length()
		}
		total += c.Duration
	}
	if buffered > 600e6 {
		return errors.New("looped or reversed audio exceeds ten minutes of buffering")
	}
	if m.end() > 600e6 || total > 1800e6 {
		return errors.New("mix exceeds 10 minutes or 30 minutes combined inputs")
	}
	return nil
}

// Only numeric controls and explicitly listed filters reach FFmpeg.
func (f audioEffect) filter() (string, error) {
	v := f.Value
	switch f.Kind {
	case "bass", "treble":
		if math.Abs(v) <= 24 {
			return fmt.Sprintf("%s=g=%.3f", f.Kind, v), nil
		}
	case "highpass", "lowpass":
		if v >= 20 && v <= 20000 {
			return fmt.Sprintf("%s=f=%.2f", f.Kind, v), nil
		}
	case "compress":
		if v >= 1 && v <= 20 {
			return fmt.Sprintf("acompressor=threshold=0.12:ratio=%.3f", v), nil
		}
	case "limit":
		if v >= -24 && v <= 0 {
			return fmt.Sprintf("alimiter=limit=%.6f:level=false", math.Pow(10, v/20)), nil
		}
	case "saturate":
		if v >= 1 && v <= 10 {
			return fmt.Sprintf("volume=%.4f,asoftclip=type=tanh", v), nil
		}
	case "delay":
		if v >= 1 && v <= 2000 {
			return fmt.Sprintf("aecho=1:0.7:%.3f:0.4", v), nil
		}
	case "reverb":
		if v >= 0 && v <= 1 {
			return fmt.Sprintf("aecho=1:0.75:31|43|79|137:%.4f|%.4f|%.4f|%.4f", .4*v, .32*v, .24*v, .15*v), nil
		}
	case "reverse":
		return "areverse", nil
	case "stutter":
		if v >= 20 && v <= 1000 {
			return fmt.Sprintf("aloop=loop=3:size=%d", int(v*48)), nil
		}
	case "tape_stop":
		if v >= .25 && v <= .99 {
			return "", nil // Built with clip-local sample positions in chain.
		}
	case "center":
		return "pan=stereo|c0=0.5*c0+0.5*c1|c1=0.5*c0+0.5*c1", nil
	case "side":
		return "pan=stereo|c0=0.5*c0-0.5*c1|c1=0.5*c1-0.5*c0", nil
	}
	return "", fmt.Errorf("unsupported audio effect or value: %s", f.Kind)
}

func audioSamples(us int64) int64 { return (us*48 + 500) / 1000 }

// Slow the final second progressively. Each stage consumes exactly the source
// samples needed for its output time, avoiding cumulative phase drift.
func tapeStop(lane int, n int64, endRate float64) string {
	const steps = 12
	head := max(int64(0), n-48000)
	start := 0
	if head == 0 {
		start = 1
	}
	var graph, labels strings.Builder
	fmt.Fprintf(&graph, "asplit=%d", steps+1-start)
	for i := start; i <= steps; i++ {
		fmt.Fprintf(&graph, "[t%d_%d]", lane, i)
	}
	position := int64(0)
	for i := start; i <= steps; i++ {
		count := head
		rate := 48000
		if i > 0 {
			rate = int(math.Round(48000 * (1 - (1-endRate)*float64(i)/steps)))
			count = (n - head) / steps
		}
		next := position + int64(math.Round(float64(count)*float64(rate)/48000))
		fmt.Fprintf(&graph, ";[t%d_%d]atrim=start_sample=%d:end_sample=%d,asetpts=N/SR/TB,asetrate=%d,aresample=48000,apad=whole_len=%d,atrim=end_sample=%d[u%d_%d]", lane, i, position, next, rate, count, count, lane, i)
		fmt.Fprintf(&labels, "[u%d_%d]", lane, i)
		position = next
	}
	fmt.Fprintf(&graph, ";%sconcat=n=%d:v=0:a=1,afade=t=out:ss=%d:ns=2400", labels.String(), steps+1-start, n-2400)
	return graph.String()
}

func (c audioClip) chain(lane int) string {
	filters := []string{"aformat=sample_rates=48000:channel_layouts=stereo", "asetpts=PTS-STARTPTS"}
	tempo, pitch := float64(c.Duration)/float64(c.length()), math.Exp2(c.Pitch/12)
	if tempo != 1 || pitch != 1 {
		if c.Quality == "studio" {
			filters = append(filters, fmt.Sprintf("rubberband=tempo=%.9f:pitch=%.9f", tempo, pitch))
		} else {
			if pitch != 1 {
				filters = append(filters, fmt.Sprintf("asetrate=%d,aresample=48000", int(math.Round(48000*pitch))))
			}
			rate := tempo / pitch
			for rate < .5 {
				filters = append(filters, "atempo=0.5")
				rate *= 2
			}
			for rate > 2 {
				filters = append(filters, "atempo=2")
				rate /= 2
			}
			filters = append(filters, fmt.Sprintf("atempo=%.9f", rate))
		}
	}
	n := audioSamples(c.length())
	for _, fx := range c.Effects {
		if fx.Kind == "tape_stop" {
			filters = append(filters, tapeStop(lane, n, fx.Value))
			continue
		}
		filter, _ := fx.filter()
		filters = append(filters, filter)
	}
	filters = append(filters, fmt.Sprintf("apad=whole_len=%d,atrim=end_sample=%d,asetpts=N/SR/TB", n, n))
	filters = append(filters, stitch.AudioFilterChain(stitch.TrackClip{GainDB: c.Gain, DurationUS: c.length(), Volume: c.Volume}, 0, 0))
	if c.FadeIn > 0 {
		filters = append(filters, fmt.Sprintf("afade=t=in:ns=%d", max(1, audioSamples(c.FadeIn))))
	}
	if c.FadeOut > 0 {
		filters = append(filters, fmt.Sprintf("afade=t=out:ss=%d:ns=%d", n-audioSamples(c.FadeOut), max(1, audioSamples(c.FadeOut))))
	}
	if c.Loops > 1 {
		filters = append(filters, fmt.Sprintf("aloop=loop=%d:size=%d", c.Loops-1, n))
	}
	if c.Start > 0 {
		filters = append(filters, fmt.Sprintf("adelay=%dS:all=1", audioSamples(c.Start)))
	}
	return strings.Join(filters, ",")
}

func (m audioMixSpec) render(ctx context.Context, resolve func(string) (string, error), preview bool) ([]byte, error) {
	if err := m.validate(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	args := []string{"-v", "error", "-nostdin", "-filter_complex_threads", "2"}
	var lanes []string
	var inputs strings.Builder
	solo := false
	for _, c := range m.Clips {
		solo = solo || c.Solo
	}
	for _, c := range m.Clips {
		if c.Mute || solo && !c.Solo {
			continue
		}
		path, err := resolve(c.Source)
		if err != nil {
			return nil, err
		}
		args = append(args, audioInput(path, c.In, c.Duration)...)
		i := len(lanes)
		lanes = append(lanes, fmt.Sprintf("[%d:a:0]%s,apad=whole_len=%d[a%d]", i, c.chain(i), audioSamples(m.end()), i))
		fmt.Fprintf(&inputs, "[a%d]", i)
	}
	if len(lanes) == 0 {
		return nil, errors.New("all clips muted")
	}
	// Older FFmpeg builds always normalize amix by the active lane count.
	// Keep every lane active for the full duration so unity gain stays constant.
	graph := strings.Join(lanes, ";") + fmt.Sprintf(";%samix=inputs=%d:duration=longest,volume=%d", inputs.String(), len(lanes), len(lanes))
	if m.Target != 0 {
		graph += fmt.Sprintf(",loudnorm=I=%.2f:TP=-1.5:LRA=11,aresample=48000", m.Target)
	}
	if preview {
		if m.Offset < 0 || m.Offset >= m.end() || m.Window < 0 || m.Window > 30e6 {
			return nil, errors.New("select a preview within the mix, up to 30s")
		}
		if m.Window == 0 {
			m.Window = 30e6
		}
		graph += fmt.Sprintf(",atrim=start_sample=%d:end_sample=%d,asetpts=N/SR/TB", audioSamples(m.Offset), audioSamples(m.Offset+m.Window))
	}
	if len(graph) > 100000 {
		return nil, errors.New("shorten the automation envelopes")
	}
	args = append(args, "-filter_complex", graph+"[mix]", "-map", "[mix]", "-ar", "48000", "-ac", "2")
	wav := m.Format == "wav" && !preview
	if wav {
		args = append(args, "-c:a", "pcm_s16le", "-fflags", "+bitexact", "-f", "wav", "pipe:1")
	} else {
		args = append(args, "-c:a", "libmp3lame", "-b:a", "192k", "-f", "mp3", "pipe:1")
	}
	data, err := exec.CommandContext(ctx, "ffmpeg", args...).Output()
	if err != nil || len(data) < 128 {
		return nil, errors.New("audio render failed. Verify source range, audio streams and installed FFmpeg filters. Studio stretch requires Rubber Band")
	}
	if wav {
		// A pipe cannot seek back to finalize RIFF lengths.
		chunk := bytes.Index(data[:128], []byte("data"))
		if chunk < 36 || chunk+8 > len(data) {
			return nil, errors.New("invalid WAV header")
		}
		binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
		binary.LittleEndian.PutUint32(data[chunk+4:], uint32(len(data)-chunk-8))
	}
	return data, nil
}

func audioMix(save bool) Action {
	return func(ctx context.Context, s Service, p Project, in map[string]any) (Result, error) {
		var m audioMixSpec
		if err := audioDecode(in, &m); err != nil {
			return Result{}, err
		}
		data, err := m.render(ctx, func(id string) (string, error) { return s.Source(ctx, p, id) }, !save)
		if err != nil {
			return Result{}, err
		}
		var warnings []string
		for i, c := range m.Clips {
			if math.Abs(float64(c.length())/float64(c.Duration)-1) > .1 {
				warnings = append(warnings, fmt.Sprintf("Clip %d stretches over 10%%. Check transients", i+1))
			}
		}
		v := map[string]any{"duration_us": m.end(), "warnings": warnings}
		if !save {
			return Result{Value: v, MIME: "audio/mpeg", Media: data}, nil
		}
		mime := "audio/mpeg"
		if m.Format == "wav" {
			mime = "audio/wav"
		}
		blob, err := s.SaveBlob(ctx, data, mime)
		v["blob"] = blob
		v["mime"] = mime
		return Result{Value: v}, err
	}
}

func audioStems(ctx context.Context, s Service, p Project, in map[string]any) (Result, error) {
	var w audioWindow
	if err := audioDecode(in, &w); err != nil {
		return Result{}, err
	}
	if w.Duration == 0 {
		w.Duration = 30e6
	}
	if w.Start < 0 || w.Start > 7*86400e6 || w.Duration < 100000 || w.Duration > 120e6 {
		return Result{}, errors.New("select 0.1–120 seconds for local separation")
	}
	path, err := s.Source(ctx, p, w.Source)
	if err != nil {
		return Result{}, err
	}
	switch vstr(in, "method") {
	case "demucs":
		return demucsStems(ctx, s, w, path)
	case "", "bands":
	default:
		return Result{}, errors.New("choose bands or demucs")
	}
	var out []map[string]any
	for _, part := range []struct {
		name    string
		effects []audioEffect
	}{
		{"Vocal range", []audioEffect{{"center", 0}, {"highpass", 160}, {"lowpass", 4500}}},
		{"Bass", []audioEffect{{"lowpass", 160}}},
		{"Percussion highs", []audioEffect{{"highpass", 4500}}},
		{"Side accompaniment", []audioEffect{{"side", 0}, {"highpass", 160}, {"lowpass", 4500}}},
	} {
		m := audioMixSpec{Clips: []audioClip{{Source: w.Source, In: w.Start, Duration: w.Duration, Effects: part.effects}}}
		data, err := m.render(ctx, func(string) (string, error) { return path, nil }, false)
		if err != nil {
			return Result{}, err
		}
		id, err := s.SaveBlob(ctx, data, "audio/mpeg")
		if err != nil {
			return Result{}, err
		}
		out = append(out, map[string]any{"name": part.name, "source": w.Source, "start_us": w.Start, "duration_us": w.Duration, "effects": part.effects, "blob": id, "mime": "audio/mpeg"})
	}
	return Result{Value: out}, nil
}

func (m audioMixSpec) document(p Project) (stitch.Document, error) {
	if err := m.validate(); err != nil {
		return stitch.Document{}, err
	}
	if m.Title == "" {
		m.Title = p.Name + " • Audio"
	}
	d := stitch.Document{Version: stitch.CurrentVersion, Title: m.Title, FPS: 30, Width: 1920, Height: 1080, Segments: []stitch.Segment{{ID: "bed", Type: "gap", DurationUS: m.end()}}}
	for i, c := range m.Clips {
		video, err := musicSource(p, c.Source)
		if err != nil {
			return d, err
		}
		if item, ok := p.Items[video]; ok {
			video, _ = item.Data["video_id"].(string)
			if video == "" && item.Kind == "music_take" {
				// A linked media item may have completed archive ingest
				// after the take was added. Only follow the identical file.
				original := p.Items[vstr(item.Data, "source")]
				for _, key := range []string{"blob", "bed_id"} {
					if vstr(item.Data, key) != "" && vstr(item.Data, key) == vstr(original.Data, key) {
						video = vstr(original.Data, "video_id")
					}
				}
			}
		}
		videoID, err := uuid.Parse(video)
		if err != nil {
			return d, errors.New("Stitch lanes need archive video IDs. Use Add to shared archive for Stitch in Library, then check the archive job")
		}
		video = videoID.String()
		if c.length() != c.Duration || c.Pitch != 0 || len(c.Effects) > 0 || m.Target != 0 {
			return d, errors.New("render rack effects, stretching or normalization with audio_render, or clear them before creating Stitch lanes")
		}
		name := c.Name
		if name == "" {
			name = fmt.Sprintf("Audio %d", i+1)
		}
		t := stitch.Track{ID: fmt.Sprintf("lane-%d", i), Kind: "audio", Name: name, Mute: c.Mute, Solo: c.Solo}
		vol := c.Volume
		if c.FadeIn > 0 || c.FadeOut > 0 {
			if len(vol) > 0 || c.FadeIn+c.FadeOut > c.Duration {
				return d, errors.New("use a single volume curve for combined fades and automation in Stitch")
			}
			if c.FadeIn > 0 {
				vol = append(vol, stitch.AutomationPoint{TimeUS: 0, Value: -60}, stitch.AutomationPoint{TimeUS: c.FadeIn})
			}
			if c.FadeOut > 0 {
				if c.Duration-c.FadeOut != c.FadeIn || c.FadeIn == 0 {
					vol = append(vol, stitch.AutomationPoint{TimeUS: c.Duration - c.FadeOut})
				}
				vol = append(vol, stitch.AutomationPoint{TimeUS: c.Duration, Value: -60})
			}
		}
		for j := 0; j < max(c.Loops, 1); j++ {
			t.Clips = append(t.Clips, stitch.TrackClip{ID: fmt.Sprintf("clip-%d-%d", i, j), VideoID: video, SourceInUS: c.In, StartUS: c.Start + int64(j)*c.Duration, DurationUS: c.Duration, GainDB: c.Gain, Volume: vol})
		}
		d.Tracks = append(d.Tracks, t)
	}
	for i, mark := range m.Markers {
		if mark.Time < 0 || mark.Time >= m.end() {
			continue
		}
		kind := mark.Kind
		if kind == "pause" {
			kind = "section"
		}
		d.AudioMarkers = append(d.AudioMarkers, stitch.AudioMarker{ID: fmt.Sprintf("mark-%d", i), Kind: kind, TimeUS: mark.Time, EndUS: min(m.end(), mark.End), Label: mark.Label, Value: mark.Value})
	}
	return d, stitch.Validate(d)
}

func audioStitch(ctx context.Context, s Service, p Project, in map[string]any) (Result, error) {
	var m audioMixSpec
	if err := audioDecode(in, &m); err != nil {
		return Result{}, err
	}
	d, err := m.document(p)
	if err != nil {
		return Result{}, err
	}
	for _, lane := range d.Tracks {
		if s.AllowVideo != nil && !s.AllowVideo(lane.Clips[0].VideoID) {
			return Result{}, errors.New("recording unavailable")
		}
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return Result{}, err
	}
	id := pgtype.UUID{Bytes: uuid.NewSHA1(s.UserID.Bytes, append([]byte("audio:"+p.ID+":"), raw...)), Valid: true}
	snap, err := stitch.NewStore(s.DB).CreateProduction(ctx, s.UserID, id, s.Actor, d, nil, "")
	return Result{Value: map[string]any{"project_id": snap.ID.String(), "revision": snap.Revision}}, err
}
