package censor

import (
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"
)

// EnableExpr is an ffmpeg expression that is true during spans.
// Commas inside between() are escaped so the result can sit inside one -af filter.
func EnableExpr(spans []Span) string {
	parts := make([]string, 0, len(spans))
	for _, s := range spans {
		if s.End <= s.Start {
			continue
		}
		parts = append(parts, fmt.Sprintf("between(t\\,%.3f\\,%.3f)", s.Start, s.End))
	}
	return strings.Join(parts, "+")
}

// exprChunk is how many windows one ffmpeg expression may hold.
// One aeval with 104 between() calls fails to configure: Cannot allocate memory.
const exprChunk = 32

// SilenceFilter mutes the source during spans. Empty when there is nothing to mute.
// A long list is several volume filters, each muting its own windows.
func SilenceFilter(spans []Span) string {
	var out []string
	// volume evaluates enable once per incoming frame. A decoder frame can
	// be longer than the onset of a word. Bound the frame to 4 ms at 32 kHz
	// (less at 44.1/48 kHz) and cover the frame straddling each onset.
	spans = append([]Span(nil), spans...)
	for i := range spans {
		if spans[i].End > spans[i].Start {
			spans[i].Start = max(0, spans[i].Start-.004)
		}
	}
	for _, group := range chunkSpans(spans, exprChunk) {
		e := EnableExpr(group)
		if e == "" {
			continue
		}
		out = append(out, "volume=0:enable='"+e+"'")
	}
	if len(out) == 0 {
		return ""
	}
	return "asetnsamples=n=128:p=0," + strings.Join(out, ",")
}

// ToneFilter replaces spanned samples with a sine tone and leaves the rest alone.
// A long list is several aeval filters. Each one tones only its own windows.
func ToneFilter(spans []Span, hz float64) string {
	if hz < 200 || hz > 4000 {
		hz = 1000
	}
	var out []string
	for _, group := range chunkSpans(spans, exprChunk) {
		e := EnableExpr(group)
		if e == "" {
			continue
		}
		out = append(out, fmt.Sprintf("aeval=val(ch)*(1-(%s))+0.075*sin(6.28318530718*%g*t)*(%s):c=same", e, hz, e))
	}
	return strings.Join(out, ",")
}

// PitchFilter mixes the original and pitch-shifted tracks at sample boundaries.
// Rubber Band does not support FFmpeg's timeline enable option. Run it once,
// even on long shows, and use the original track to clock the output.
func PitchFilter(spans []Span, ratio float64) string {
	if !(ratio >= 0.5 && ratio <= 2) {
		ratio = 0.75
	}
	var windows []Span
	for _, s := range spans {
		if s.End > max(0, s.Start) && !math.IsInf(s.End, 0) {
			windows = append(windows, Span{Start: max(0, s.Start), End: s.End})
		}
	}
	if len(windows) == 0 {
		return ""
	}
	sort.Slice(windows, func(i, j int) bool { return windows[i].Start < windows[j].Start })
	windows = mergeClose(windows, 0)
	var dry, wet []string
	groups := chunkSpans(windows, exprChunk)
	for i, group := range groups {
		test := EnableExpr(group)
		dry = append(dry, "aeval='if("+test+",0,val(ch))':c=same")
		// Divide the wet track into adjacent, half-open blocks. A gate
		// outside its block must leave the other gates' samples alone.
		if i > 0 {
			test += fmt.Sprintf("+lt(t,%.3f)", group[0].Start)
		}
		if i+1 < len(groups) {
			test += fmt.Sprintf("+gte(t,%.3f)", groups[i+1][0].Start)
		}
		wet = append(wet, "aeval='if("+test+",val(ch),0)':c=same")
	}
	// Padding keeps both inputs present for the default 50/50 mix, even
	// if Rubber Band returns a few samples less than the source.
	return fmt.Sprintf("asplit[rwraw][rwcopy];[rwraw]%s[rwdry];[rwcopy]rubberband=pitch=%.3f,%s,apad[rwwet];[rwwet][rwdry]amix=inputs=2:duration=shortest,volume=2", strings.Join(dry, ","), ratio, strings.Join(wet, ","))
}

func chunkSpans(spans []Span, n int) [][]Span {
	if n < 1 {
		n = 1
	}
	var out [][]Span
	var cur []Span
	for _, s := range spans {
		if s.End <= s.Start {
			continue
		}
		cur = append(cur, s)
		if len(cur) == n {
			out = append(out, cur)
			cur = nil
		}
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// BedGraph builds one filter_complex that places the uploaded sample on each
// span and silence in the gaps. The result label is [bed]. One sample input
// is split only when more than one span needs it.
func BedGraph(samplePath string, spans []Span, duration float64) (string, error) {
	return BedGraphWithPrefix(samplePath, spans, duration, "")
}

// BedGraphWithPrefix builds an in-memory replacement bed graph whose labels
// are unique when several project segments share one FFmpeg command.
func BedGraphWithPrefix(samplePath string, spans []Span, duration float64, prefix string) (string, error) {
	if strings.TrimSpace(samplePath) == "" {
		return "", errf("censor bed needs a sample")
	}
	durMS := int(math.Round(duration * 1000))
	if durMS < 1 {
		return "", errf("censor bed needs a duration")
	}
	type piece struct {
		silence bool
		ms      int
	}
	var pieces []piece
	cursor := 0
	for _, s := range spans {
		a := int(math.Round(s.Start * 1000))
		b := int(math.Round(s.End * 1000))
		if a < cursor {
			a = cursor
		}
		if b > durMS {
			b = durMS
		}
		if b <= a {
			continue
		}
		if a > cursor {
			pieces = append(pieces, piece{silence: true, ms: a - cursor})
		}
		pieces = append(pieces, piece{ms: b - a})
		cursor = b
	}
	if cursor < durMS {
		pieces = append(pieces, piece{silence: true, ms: durMS - cursor})
	}
	nSample := 0
	for _, p := range pieces {
		if !p.silence && p.ms > 0 {
			nSample++
		}
	}
	if nSample == 0 {
		return "", errf("censor bed has no spans")
	}
	if prefix != "" {
		for _, r := range prefix {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
				return "", errf("censor bed graph prefix is invalid")
			}
		}
	}
	label := func(name string) string { return "[" + prefix + name + "]" }
	var b strings.Builder
	movie := "amovie=" + escapeMovie(samplePath) + ",aformat=sample_fmts=fltp:channel_layouts=stereo,asetpts=PTS-STARTPTS"
	if nSample == 1 {
		b.WriteString(movie + label("src") + ";")
	} else {
		var labels strings.Builder
		for i := 0; i < nSample; i++ {
			labels.WriteString(label(fmt.Sprintf("s%d", i)))
		}
		fmt.Fprintf(&b, "%s,asplit=%d%s;", movie, nSample, labels.String())
	}
	si := 0
	outLabels := make([]string, 0, len(pieces))
	pi := 0
	for _, p := range pieces {
		if p.ms <= 0 {
			continue
		}
		sec := float64(p.ms) / 1000
		lab := label(fmt.Sprintf("p%d", pi))
		pi++
		outLabels = append(outLabels, lab)
		if p.silence {
			fmt.Fprintf(&b, "anullsrc=r=48000:cl=stereo,aformat=sample_fmts=fltp:channel_layouts=stereo,atrim=0:%.3f,asetpts=PTS-STARTPTS%s;", sec, lab)
			continue
		}
		src := label("src")
		if nSample > 1 {
			src = label(fmt.Sprintf("s%d", si))
			si++
		}
		fmt.Fprintf(&b, "%satrim=0:%.3f,apad=whole_dur=%.3f,aformat=sample_fmts=fltp:channel_layouts=stereo,asetpts=PTS-STARTPTS%s;", src, sec, sec, lab)
	}
	fmt.Fprintf(&b, "%sconcat=n=%d:v=0:a=1%s", strings.Join(outLabels, ""), len(outLabels), label("bed"))
	return b.String(), nil
}

// BedArgs is the ffmpeg invocation that writes a PCM bed of duration seconds.
func BedArgs(samplePath, outPath string, spans []Span, duration float64) ([]string, error) {
	graph, err := BedGraph(samplePath, spans, duration)
	if err != nil {
		return nil, err
	}
	return []string{
		"-hide_banner", "-y",
		"-filter_complex", graph,
		"-map", "[bed]",
		"-t", fmt.Sprintf("%.3f", duration),
		"-c:a", "pcm_s16le",
		outPath,
	}, nil
}

// duckFilter wraps one between() expression. A SilenceFilter chain is already
// a list of volume filters and must not be wrapped a second time.
func duckFilter(enable string) string {
	enable = strings.TrimSpace(enable)
	if strings.HasPrefix(enable, "volume=") || strings.HasPrefix(enable, "asetnsamples=") {
		return enable
	}
	return "volume=0:enable='" + enable + "'"
}

// SplitBed divides sorted spans into pieces small enough for one replacement
// graph. Piece times are local, and the pieces concatenate to duration.
func SplitBed(spans []Span, duration float64, chunk int) []BedPiece {
	if chunk < 1 {
		chunk = 32
	}
	if duration <= 0 || len(spans) == 0 {
		return nil
	}
	var pieces []BedPiece
	for i := 0; i < len(spans); {
		j := i + chunk
		if j > len(spans) {
			j = len(spans)
		}
		start := 0.0
		if i > 0 {
			start = spans[i].Start
		}
		end := duration
		if j < len(spans) {
			end = spans[j].Start
		}
		if end < start {
			end = start
		}
		group := make([]Span, 0, j-i)
		width := end - start
		for _, s := range spans[i:j] {
			s.Start -= start
			s.End -= start
			if s.Start < 0 {
				s.Start = 0
			}
			if width > 0 && s.End > width {
				s.End = width
			}
			if s.End > s.Start {
				group = append(group, s)
			}
		}
		if width <= 0 {
			width = 0.001
			end = start + width
		}
		pieces = append(pieces, BedPiece{Spans: group, Start: start, End: end})
		i = j
	}
	return pieces
}

// BedPiece is one replacement-bed slice. Start and End are source times.
// Spans are relative to Start.
type BedPiece struct {
	Spans      []Span
	Start, End float64
}

// MixGraph ducks input 0 during enable and mixes a prebuilt bed from input 1.
// Video filters, when present, are folded into the same graph.
func MixGraph(videoFilters, audioFilters []string, enable string, duration float64) (string, []string) {
	var b strings.Builder
	maps := []string{"0:v", "[aout]"}
	if len(videoFilters) > 0 {
		fmt.Fprintf(&b, "[0:v]%s[vout];", strings.Join(videoFilters, ","))
		maps = []string{"[vout]", "[aout]"}
	}
	af := append([]string{}, audioFilters...)
	af = append(af, duckFilter(enable))
	fmt.Fprintf(&b, "[0:a]%s[ducked];", strings.Join(af, ","))
	if duration > 0 {
		fmt.Fprintf(&b, "[1:a]atrim=end=%.3f,asetpts=PTS-STARTPTS,aformat=sample_fmts=fltp:channel_layouts=stereo[bed];", duration)
	} else {
		b.WriteString("[1:a]asetpts=PTS-STARTPTS,aformat=sample_fmts=fltp:channel_layouts=stereo[bed];")
	}
	// 48 kHz follows loudnorm. The AAC encoder lists 96 kHz first and would
	// otherwise negotiate that rate with a filter that accepts every rate.
	b.WriteString("[ducked][bed]amix=inputs=2:duration=first:normalize=0:dropout_transition=0[mixed];[mixed]loudnorm=I=-14:TP=-1:LRA=11,aformat=sample_rates=48000:sample_fmts=fltp:channel_layouts=stereo[aout]")
	return b.String(), maps
}

func escapeMovie(p string) string {
	p = filepath.ToSlash(p)
	p = strings.ReplaceAll(p, `'`, `\'`)
	p = strings.ReplaceAll(p, `:`, `\:`)
	return "'" + p + "'"
}
