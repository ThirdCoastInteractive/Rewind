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
	"regexp"
	"sort"
	"strconv"
	"time"
)

func init() {
	register("audio_analyze", "Analyze a recording. source=item ID or archive UUID, optional start_us, duration_us (default 60s, max 600s), tempo=[{start_us,bpm,meter,unit,swing}] to correct beats. Returns source-time markers, waveform, energy, estimated arrangement, tempo and EBU R128 measurements.", false, audioAnalyze)
	register("audio_compare", "Compare recordings or locate repeated passages. source, start_us?, duration_us?, other?, other_start_us?, other_duration_us?. Omit other for self comparison. Returns matching source ranges, level matching gains and differences.", false, audioCompare)
}

type audioWindow struct {
	Source   string        `json:"source"`
	Start    int64         `json:"start_us"`
	Duration int64         `json:"duration_us"`
	Tempo    []tempoRegion `json:"tempo"`
}

type tempoRegion struct {
	Start      int64   `json:"start_us"`
	BPM        float64 `json:"bpm"`
	Meter      int     `json:"meter"`
	Unit       int     `json:"unit"`
	Swing      float64 `json:"swing"`
	Confidence float64 `json:"confidence"`
}

type audioMark struct {
	Time       int64   `json:"time_us"`
	End        int64   `json:"end_us,omitempty"`
	Kind       string  `json:"kind"`
	Label      string  `json:"label"`
	Value      float64 `json:"value"`
	Confidence float64 `json:"confidence"`
}

type energyPoint struct {
	Time       int64   `json:"time_us"`
	DB         float64 `json:"db"`
	Brightness float64 `json:"brightness"`
	Density    float64 `json:"density"`
	Tension    float64 `json:"tension"`
}

type audioReport struct {
	audioWindow
	Waveform  []float64        `json:"waveform"`
	Energy    []energyPoint    `json:"energy"`
	Markers   []audioMark      `json:"markers"`
	Mastering audioMaster      `json:"mastering"`
	Warnings  []string         `json:"warnings"`
	Direction []audioDirection `json:"direction"`
	// Private, higher resolution features for matching and beat analysis.
	frames []audioFrame
}

type audioDirection struct {
	Start      int64  `json:"start_us"`
	End        int64  `json:"end_us"`
	ShotLength int64  `json:"suggested_shot_us"`
	Movement   string `json:"camera"`
}

type audioMaster struct {
	Integrated  float64   `json:"integrated_lufs"`
	Peak        float64   `json:"true_peak_db"`
	Range       float64   `json:"lra"`
	Correlation float64   `json:"correlation"`
	Clipped     int       `json:"clipped_samples"`
	Short       []float64 `json:"short_term_lufs"`
}

type audioFrame struct{ rms, peak, low, high, onset float64 }

func audioDecode(in map[string]any, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func audioAnalyze(ctx context.Context, s Service, p Project, in map[string]any) (Result, error) {
	var w audioWindow
	if err := audioDecode(in, &w); err != nil {
		return Result{}, err
	}
	r, err := w.analyze(ctx, s, p)
	if err == nil {
		_, speech := audioTranscript(ctx, s, p, r.audioWindow)
		prev := int64(-1e6)
		for _, span := range speech {
			if span.Start >= r.Start && span.Start-prev >= 700000 {
				r.Markers = append(r.Markers, audioMark{span.Start, 0, "hit", "vocal entry (transcript)", 0, .75})
			}
			prev = max(prev, span.End)
		}
		sort.SliceStable(r.Markers, func(i, j int) bool { return r.Markers[i].Time < r.Markers[j].Time })
	}
	return Result{Value: r}, err
}

func (w audioWindow) analyze(ctx context.Context, s Service, p Project) (audioReport, error) {
	if w.Duration == 0 {
		w.Duration = 60e6
	}
	if w.Start < 0 || w.Start > 7*86400e6 || w.Duration < 100000 || w.Duration > 600e6 || len(w.Tempo) > 128 {
		return audioReport{}, errors.New("select 0.1–600 seconds and at most 128 tempo regions")
	}
	path, err := s.Source(ctx, p, w.Source)
	if err != nil {
		return audioReport{}, err
	}
	return w.analyzeFile(ctx, path)
}

func audioSeconds(us int64) string { return strconv.FormatFloat(float64(us)/1e6, 'f', 6, 64) }
func audioRound(v float64) float64 { return math.Round(v*1000) / 1000 }

// Measure R128 at source resolution, before downsampling the stereo analysis signal.
// Accept media files only. Do not permit playlists to open other files or network streams.
func audioInput(path string, start, duration int64) []string {
	return []string{"-protocol_whitelist", "file,pipe", "-format_whitelist", "mov,matroska,webm,avi,wav,mp3,flac,ogg,aac,mp4,m4a,3gp,3g2,mj2,mpeg,mpegts,aiff,asf,flv,opus", "-ss", audioSeconds(start), "-t", audioSeconds(duration), "-i", path}
}

var audioEBU = regexp.MustCompile(`(?m)^\s*(I|LRA|Peak):\s*(-?[0-9.]+|-inf) (?:LUFS|LU|dBFS)`)
var audioShort = regexp.MustCompile(`TARGET:.*?\sS:\s*(-?[0-9.]+)`)

func (w audioWindow) analyzeFile(ctx context.Context, path string) (audioReport, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	args := append([]string{"-nostdin", "-hide_banner", "-nostats"}, audioInput(path, w.Start, w.Duration)...)
	args = append(args, "-filter_complex", "[0:a:0]asplit[a][m];[m]ebur128=peak=true,anullsink;[a]anull[out]", "-map", "[out]", "-ar", "16000", "-ac", "2", "-t", audioSeconds(w.Duration), "-f", "s16le", "pipe:1")
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	var log bytes.Buffer
	cmd.Stderr = &log
	samples, err := cmd.Output()
	if err != nil || len(samples) < 640 {
		return audioReport{}, errors.New("audio unavailable at this range or FFmpeg could not decode this media")
	}
	w.Duration = int64(len(samples)/4) * 1e6 / 16000
	a := audioReport{audioWindow: w, Mastering: audioMaster{Peak: -120}}
	for _, m := range audioEBU.FindAllSubmatch(log.Bytes(), -1) {
		n, err := strconv.ParseFloat(string(m[2]), 64)
		if err != nil || math.IsInf(n, 0) {
			continue
		}
		switch string(m[1]) {
		case "I":
			a.Mastering.Integrated = n
		case "Peak":
			a.Mastering.Peak = n
		case "LRA":
			a.Mastering.Range = n
		}
	}
	for i, m := range audioShort.FindAllSubmatch(log.Bytes(), -1) {
		if i%10 == 9 {
			v, _ := strconv.ParseFloat(string(m[1]), 64)
			a.Mastering.Short = append(a.Mastering.Short, v)
		}
	}
	a.extract(samples)
	if err := a.detect(); err != nil {
		return audioReport{}, err
	}
	return a, nil
}

func (a *audioReport) extract(pcm []byte) {
	var ll, rr, lr, low, mid, last float64
	for i := 0; i+640 <= len(pcm); i += 640 {
		var f audioFrame
		for j := i; j < i+640; j += 4 {
			l := float64(int16(binary.LittleEndian.Uint16(pcm[j:]))) / 32768
			r := float64(int16(binary.LittleEndian.Uint16(pcm[j+2:]))) / 32768
			ll += l * l
			rr += r * r
			lr += l * r
			v := max(math.Abs(l), math.Abs(r))
			if v >= 32767.0/32768 {
				a.Mastering.Clipped++
			}
			f.peak = max(f.peak, v)
			f.rms += (l*l + r*r) / 2
			x := (l + r) / 2
			low += .055 * (x - low)
			mid += .6 * (x - mid)
			f.low += low * low
			f.high += (x - mid) * (x - mid)
		}
		f.rms = math.Sqrt(f.rms / 160)
		f.low = math.Sqrt(f.low / 160)
		f.high = math.Sqrt(f.high / 160)
		level := f.rms + f.low + 2*f.high
		f.onset = max(0, level-last)
		last = level
		a.frames = append(a.frames, f)
	}
	if ll*rr > 0 {
		a.Mastering.Correlation = audioRound(lr / math.Sqrt(ll*rr))
	}
	for i, step := 0, (len(a.frames)+1199)/1200; i < len(a.frames); i += step {
		peak := 0.
		for _, f := range a.frames[i:min(i+step, len(a.frames))] {
			peak = max(peak, f.peak)
		}
		a.Waveform = append(a.Waveform, audioRound(peak))
	}
	if a.Mastering.Correlation < -.2 {
		a.Warnings = append(a.Warnings, "Out of phase stereo may cancel in mono")
	}
	if a.Mastering.Peak > -.9 {
		a.Warnings = append(a.Warnings, "True peak exceeds −1 dBTP")
	}
	for i := 1; i < len(a.Mastering.Short); i++ {
		lo, hi := a.Mastering.Short[i-1], a.Mastering.Short[i]
		if min(lo, hi) > -65 && math.Abs(hi-lo) >= 6 {
			a.Warnings = append(a.Warnings, fmt.Sprintf("Level changed %.1f LU at %.2fs", hi-lo, float64(a.Start)/1e6+float64(i+1)))
		}
	}
}

// Beat intervals are estimated per local window, using actual pulses for phase.
// An unaccented pulse train carries no evidence of meter. Keep the bar count
// unknown until an accent repeats, or the editor provides it explicitly.
func audioTempo(fr []audioFrame, origin int64) tempoRegion {
	best, lag := 0., 0
	for k := 24; k <= 120 && k < len(fr)/3; k++ {
		var xy, xx, yy float64
		for i := k; i < len(fr); i++ {
			x, y := fr[i].onset, fr[i-k].onset
			xy += x * y
			xx += x * x
			yy += y * y
		}
		score := xy / (math.Sqrt(xx*yy) + 1e-9) * (1 - float64(k)/float64(len(fr)))
		if score > best {
			best, lag = score, k
		}
	}
	if best < .1 {
		return tempoRegion{Start: origin}
	}
	phase, peak := 0, 0.
	for i := 0; i < lag; i++ {
		sum := 0.
		for j := i; j < len(fr); j += lag {
			sum += fr[j].onset
		}
		if sum > peak {
			phase, peak = i, sum
		}
	}
	accents := []float64{}
	var swingSum float64
	var swingN int
	for j := phase; j < len(fr); j += lag {
		accents = append(accents, fr[j].onset)
		largest := fr[j].onset * .2
		off := 0
		for k := lag * 4 / 10; k <= lag*3/4 && j+k < len(fr); k++ {
			if fr[j+k].onset > largest {
				largest = fr[j+k].onset
				off = k
			}
		}
		if off > 0 {
			swingSum += float64(off) / float64(lag)
			swingN++
		}
	}
	meter, offset := 0, 0
	contrast := .15
	for m := 2; m <= 12 && 2*m <= len(accents); m++ {
		for h := 0; h < m; h++ {
			var down, weak float64
			count := 0
			for i, v := range accents {
				if i%m == h {
					down += v
					count++
				} else {
					weak += v
				}
			}
			down /= float64(count)
			weak /= float64(len(accents) - count)
			score := (down - weak) / (down + weak + 1e-6)
			if score > contrast+.01 {
				contrast, meter, offset = score, m, h
			}
		}
	}
	unit := 4
	if lag < 35 {
		unit = 8
	}
	swing := .5
	if swingN >= 3 {
		swing = audioRound(swingSum / float64(swingN))
	}
	return tempoRegion{origin + int64(phase+offset*lag)*10000, audioRound(6000 / float64(lag)), meter, unit, swing, audioRound(best)}
}

func (a *audioReport) detect() error {
	fs := a.frames
	auto := len(a.Tempo) == 0
	if auto {
		for i := 0; i < len(fs); i += 1200 {
			t := audioTempo(fs[i:min(i+1200, len(fs))], a.Start+int64(i)*10000)
			if t.BPM == 0 || t.Meter == 0 || t.Confidence < .35 {
				a.Warnings = append(a.Warnings, fmt.Sprintf("Verify pulse or meter near %.2fs", float64(t.Start)/1e6))
			}
			if n := len(a.Tempo); n > 0 {
				prev := a.Tempo[n-1]
				if math.Abs(prev.BPM-t.BPM) < 1.5 && prev.Meter == t.Meter && math.Abs(t.Swing-prev.Swing) < .1 {
					continue
				}
			}
			a.Tempo = append(a.Tempo, t)
		}
	}
	end := a.Start + a.Duration
	for i, t := range a.Tempo {
		stop := end
		if i+1 < len(a.Tempo) {
			stop = a.Tempo[i+1].Start
		}
		if t.Start < a.Start || t.Start >= stop || t.Start >= end || t.Meter < 0 || t.Meter > 16 || t.BPM > 400 || t.BPM < 20 && t.BPM != 0 || t.Unit != 0 && t.Unit != 4 && t.Unit != 8 && t.Unit != 16 || t.Swing != 0 && (t.Swing < .35 || t.Swing > .8) {
			return errors.New("tempo needs ascending in-range start_us, bpm 20–400 (0 unknown), meter 0–16, unit 4/8/16, swing 0.35–0.8")
		}
		if t.BPM == 0 {
			continue
		}
		if !auto {
			t.Confidence = 1
			a.Tempo[i].Confidence = 1
		}
		for n := 0; ; n++ {
			at := t.Start + int64(math.Round(float64(n)*60e6/t.BPM))
			if at >= stop {
				break
			}
			kind := "beat"
			if t.Meter > 0 && n%t.Meter == 0 {
				kind = "downbeat"
			}
			a.Markers = append(a.Markers, audioMark{at, 0, kind, "", t.BPM, t.Confidence})
			if t.Swing > .51 {
				off := at + int64(t.Swing*60e6/t.BPM)
				if off < stop {
					a.Markers = append(a.Markers, audioMark{off, 0, "hit", "swing", 0, t.Confidence})
				}
			}
		}
	}
	quiet, lastHit := -1, -10
	for i := 0; i < len(fs); i += 25 {
		var square, hi float64
		hits := 0
		for j := i; j < min(i+25, len(fs)); j++ {
			f := fs[j]
			square += f.rms * f.rms
			hi += f.high * f.high
			at := a.Start + int64(j)*10000
			if f.rms < .003 {
				if quiet < 0 {
					quiet = j
				}
			} else if quiet >= 0 {
				if j-quiet >= 30 {
					a.Markers = append(a.Markers, audioMark{a.Start + int64(quiet)*10000, at, "pause", "pause", 0, .9})
				}
				quiet = -1
			}
			if f.onset < .018 || j-lastHit < 10 {
				continue
			}
			mean := 0.
			for k := max(0, j-40); k < j; k++ {
				mean += fs[k].onset / 40
			}
			if f.onset < mean*3 {
				continue
			}
			label := "impact"
			switch {
			case f.low > .7*f.rms && f.rms > .16:
				label = "bass drop"
			case f.low > .55*f.rms:
				label = "kick"
			case f.high > .42*f.rms:
				label = "scratch"
			case f.high > .2*f.rms:
				label = "snare"
			}
			a.Markers = append(a.Markers, audioMark{at, 0, "hit", label, audioRound(f.onset), audioRound(min(.85, f.onset/(mean*6+.03)))})
			lastHit = j
			hits++
		}
		db := 10 * math.Log10(max(1e-10, square/float64(min(25, len(fs)-i))))
		brightness := math.Sqrt(hi / max(1e-10, square))
		tension := min(1, max(0, (db+50)/80)+brightness*.4+float64(hits)*.08)
		a.Energy = append(a.Energy, energyPoint{a.Start + int64(i)*10000, audioRound(db), audioRound(brightness), float64(hits) * 4, audioRound(tension)})
	}
	if quiet >= 0 && len(fs)-quiet >= 30 {
		a.Markers = append(a.Markers, audioMark{a.Start + int64(quiet)*10000, end, "pause", "stop", 0, .9})
	}
	a.arrangement()
	sort.SliceStable(a.Markers, func(i, j int) bool { return a.Markers[i].Time < a.Markers[j].Time })
	return nil
}

// Locate sustained changes in texture and level; section names are review hints.
func (a *audioReport) arrangement() {
	pts := a.Energy
	avg := func(s []energyPoint) float64 {
		var sum float64
		for _, p := range s {
			sum += p.Tension
		}
		return sum / float64(len(s))
	}
	cuts := []int{0}
	for i := 16; i+16 < len(pts); i++ {
		if math.Abs(avg(pts[i:i+8])-avg(pts[i-8:i])) > .19 {
			cuts = append(cuts, i)
			i += 15
		}
	}
	for j, i := range cuts {
		next := len(pts)
		end := a.Start + a.Duration
		if j+1 < len(cuts) {
			next = cuts[j+1]
			end = pts[next].Time
		}
		energy := avg(pts[i:next])
		name := "verse"
		switch {
		case len(cuts) == 1:
			name = "passage"
		case j == 0:
			name = "intro"
		case j == len(cuts)-1:
			name = "outro"
		case energy < .25:
			name = "break"
		case energy > .65:
			name = "chorus"
		case j*2 > len(cuts):
			name = "bridge"
		}
		a.Markers = append(a.Markers, audioMark{pts[i].Time, end, "section", name, audioRound(energy), .35})
		movement := "hold or slow push"
		if energy > .65 {
			movement = "track accents with short moves"
		} else if energy > .4 {
			movement = "moderate tracking"
		}
		shot := int64((6 - 5*energy) * 1e6)
		for _, t := range a.Tempo {
			if t.Start > pts[i].Time || t.BPM == 0 {
				continue
			}
			pulse := 60e6 / t.BPM
			shot = int64(math.Round(max(1, math.Round(float64(shot)/pulse)) * pulse))
		}
		a.Direction = append(a.Direction, audioDirection{pts[i].Time, end, min(end-pts[i].Time, shot), movement})
	}
}
