package censor

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"math"
	"os"
	"os/exec"
	"sort"
	"time"
)

const AudioVerificationMethod = "rendered_pcm_censor_windows_v3"

// AudioVerification checks the rendered signal inside every applied censor
// interval. It verifies replacement, not transcript completeness or alignment.
type AudioVerification struct {
	Status         string         `json:"status"`
	Method         string         `json:"method"`
	Reason         string         `json:"reason,omitempty"`
	Checked        int            `json:"checked_spans"`
	Required       int            `json:"required_spans"`
	MaxResidualRMS float64        `json:"max_residual_rms"`
	Failures       []AudioFailure `json:"failures,omitempty"`
	Skipped        []Span         `json:"skipped_spans,omitempty"`
}

type AudioFailure struct {
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Channel int     `json:"channel"`
	Reason  string  `json:"reason"`
}

type audioWindow struct {
	span                   Span
	start, end             float64
	channel, n             int
	xx, xs, xc, ss, cc, sc float64
}

func VerifyRenderedAudio(ctx context.Context, path string, spans []Span, options Options) AudioVerification {
	r := AudioVerification{Status: "unchecked", Method: AudioVerificationMethod, Required: len(spans)}
	options.Normalize()
	if !options.Enabled {
		r.Reason = "censor disabled"
		return r
	}
	if options.Mode == "pitch" {
		r.Reason = "automatic verification does not support pitch shifting"
		return r
	}
	if options.Mode != "tone" && options.Mode != "silence" {
		r.Reason = "automatic verification does not yet support replacement clips"
		return r
	}
	if len(spans) == 0 {
		r.Status = "passed"
		r.Reason = "no flagged intervals in verified timing evidence"
		return r
	}
	windows := make([]audioWindow, 0, len(spans))
	for _, s := range spans {
		// Leave room for codec smear. Muting uses short frames, so check
		// closer to both edges than the tone fit requires.
		margin := math.Min(.08, (s.End-s.Start)/4)
		if options.Mode == "silence" {
			margin = min(.018, margin)
		}
		if math.IsNaN(s.Start) || math.IsNaN(s.End) || math.IsInf(s.Start, 0) || math.IsInf(s.End, 0) || s.Start < 0 || s.End <= s.Start {
			r.Reason = "invalid censor interval"
			return r
		}
		if s.End-s.Start-2*margin < .04 {
			// A tiny piece left by a cut must not hide failures elsewhere.
			r.Skipped = append(r.Skipped, s)
			r.Reason = "censor interval too short to verify"
			continue
		}
		for channel := 0; channel < 2; channel++ {
			windows = append(windows, audioWindow{span: s, start: s.Start + margin, end: s.End - margin, channel: channel})
		}
	}
	if len(windows) == 0 {
		return r
	}
	sort.SliceStable(windows, func(i, j int) bool { return windows[i].start < windows[j].start })
	ctx, cancel := context.WithTimeout(ctx, censorAudioVerifyBudget(path))
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-i", path, "-vn", "-ac", "2", "-ar", "16000", "-f", "f32le", "pipe:1")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		r.Reason = "audio decoder unavailable"
		return r
	}
	if cmd.Start() != nil {
		r.Reason = "audio decoder could not start"
		return r
	}
	reader := bufio.NewReaderSize(pipe, 65536)
	var sample [8]byte
	var index int64
	first := 0
	for {
		_, err = io.ReadFull(reader, sample[:])
		if err != nil {
			break
		}
		at := float64(index) / 16000
		index++
		for first < len(windows) && windows[first].end < at {
			first++
		}
		if first == len(windows) {
			_, err = io.Copy(io.Discard, reader)
			break
		}
		for i := first; i < len(windows) && windows[i].start <= at; i++ {
			w := &windows[i]
			if at > w.end {
				continue
			}
			x := float64(math.Float32frombits(binary.LittleEndian.Uint32(sample[w.channel*4:])))
			if math.IsNaN(x) || math.IsInf(x, 0) {
				r.Status = "failed"
				r.Reason = "non-finite decoded audio"
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return r
			}
			w.n++
			w.xx += x * x
			if options.Mode == "silence" {
				continue
			}
			s, c := math.Sincos(2 * math.Pi * options.ToneHz * at)
			w.xs += x * s
			w.xc += x * c
			w.ss += s * s
			w.cc += c * c
			w.sc += s * c
		}
	}
	if waitErr := cmd.Wait(); waitErr != nil || (err != nil && err != io.EOF) {
		r.Reason = "rendered audio decoding failed"
		return r
	}
	if len(r.Skipped) == 0 {
		r.Status = "passed"
	}
	fail := func(w audioWindow, reason string) {
		r.Status, r.Reason = "failed", reason
		r.Failures = append(r.Failures, AudioFailure{Start: w.span.Start, End: w.span.End, Channel: w.channel + 1, Reason: reason})
	}
	pairOK := true
	for _, w := range windows {
		if w.channel == 0 {
			pairOK = true
		}
		if w.n < int((w.end-w.start)*16000)-2 {
			fail(w, "rendered audio does not cover every censor interval")
			pairOK = false
			continue
		}
		residual, amplitude := math.Sqrt(w.xx/float64(w.n)), 0.0
		if options.Mode == "tone" {
			residual, amplitude = windowSignal(w)
		}
		r.MaxResidualRMS = math.Max(r.MaxResidualRMS, residual)
		if !censorWindowOK(options.Mode, residual, amplitude) {
			fail(w, "rendered censor interval contains unexpected audio or is missing its tone")
			pairOK = false
		}
		if pairOK && w.channel == 1 {
			r.Checked++
		}
	}
	return r
}

// censorAudioVerifyBudget is how long a full-file decode may run.
// A fixed two minutes expires on a one-to-two hour export after the file
// is already encoded. The estimate treats the file as 192 kbps and allows
// fifteen seconds of wall clock per media minute, with a floor and a cap.
func censorAudioVerifyBudget(path string) time.Duration {
	const minBudget = 15 * time.Minute
	const maxBudget = 2 * time.Hour
	info, err := os.Stat(path)
	if err != nil || info.Size() < 1 {
		return minBudget
	}
	minutes := float64(info.Size()) / (192000.0 / 8.0 * 60.0)
	budget := time.Duration(minutes * 15 * float64(time.Second))
	if budget < minBudget {
		return minBudget
	}
	if budget > maxBudget {
		return maxBudget
	}
	return budget
}

const (
	// silenceResidualMax is the absolute RMS allowed inside a silenced window.
	silenceResidualMax = 0.003
	// minToneAmplitude is the fitted sine level below which the beep is missing.
	minToneAmplitude = 0.02
	// toneResidualRatio is leftover energy allowed relative to that sine.
	// Rejected Kino Casino exports still had a dominant tone; the dirtiest
	// window was about 0.07 of the tone after AAC and loudnorm. A window that
	// still contains the spoken word measures several times the tone.
	toneResidualRatio = 0.25
)

// censorWindowOK reports whether one measured channel was actually replaced.
func censorWindowOK(mode string, residual, amplitude float64) bool {
	if mode == "silence" {
		return residual <= silenceResidualMax
	}
	if math.IsNaN(amplitude) || math.IsInf(amplitude, 0) || amplitude < minToneAmplitude {
		return false
	}
	return residual <= amplitude*toneResidualRatio
}

func windowSignal(w audioWindow) (residual, amplitude float64) {
	det := w.ss*w.cc - w.sc*w.sc
	if w.n == 0 || det <= 0 {
		return math.Inf(1), 0
	}
	a, b := (w.xs*w.cc-w.xc*w.sc)/det, (w.xc*w.ss-w.xs*w.sc)/det
	return math.Sqrt(math.Max(0, (w.xx-a*w.xs-b*w.xc)/float64(w.n))), math.Hypot(a, b)
}
