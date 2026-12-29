package creative

import (
	"context"
	"errors"
	"math"
	"slices"
	"sort"

	"thirdcoast.systems/rewind/internal/stitch"
)

func init() {
	register("audio_edit", "Preview a nondestructive mix edit. clips, index (zero based), edit=split|trim_in|trim_out|fit|crossfade|move|snap. Supply one of at_us, sample (48kHz), beat, bar, word (one based with markers from audio_analyze or words from audio_align). Optional snap_us, modes. Returns clips for audio_mix or apply to an audio_mix item.", false, audioEdit)
}

type audioEditSpec struct {
	audioMixSpec
	Index  int           `json:"index"`
	Edit   string        `json:"edit"`
	At     *int64        `json:"at_us"`
	Sample *int64        `json:"sample"`
	Beat   int           `json:"beat"`
	Bar    int           `json:"bar"`
	Word   int           `json:"word"`
	Words  []stitch.Word `json:"words"`
	Modes  []string      `json:"modes"`
	Snap   int64         `json:"snap_us"`
}

func (e audioEditSpec) position() (int64, []audioMark, error) {
	var positions []int64
	if e.At != nil {
		positions = append(positions, *e.At)
	}
	if e.Sample != nil {
		if *e.Sample < 0 || *e.Sample > 28800000 {
			return 0, nil, errors.New("sample exceeds ten minutes at 48 kHz")
		}
		positions = append(positions, (*e.Sample*1000+24)/48)
	}
	if e.Word > 0 && e.Word <= len(e.Words) {
		positions = append(positions, e.Words[e.Word-1].StartUS)
	}
	sort.SliceStable(e.Markers, func(i, j int) bool { return e.Markers[i].Time < e.Markers[j].Time })
	var beat, bar int
	for _, m := range e.Markers {
		if m.Kind == "beat" || m.Kind == "downbeat" {
			beat++
			if e.Beat == beat {
				positions = append(positions, m.Time)
			}
		}
		if m.Kind == "downbeat" {
			bar++
			if e.Bar == bar {
				positions = append(positions, m.Time)
			}
		}
	}
	if len(positions) != 1 || positions[0] < 0 || positions[0] > 600e6 {
		return 0, nil, errors.New("select one valid at_us, sample, word, beat or bar within ten minutes")
	}
	at := positions[0]
	var candidates []audioMark
	if e.Snap > 0 || e.Edit == "snap" {
		if e.Snap == 0 {
			e.Snap = 200000
		}
		for _, w := range e.Words {
			e.Markers = append(e.Markers, audioMark{w.StartUS, w.EndUS, "word", w.Text, 0, 1})
		}
		distance := func(m audioMark) float64 { return math.Abs(float64(m.Time) - float64(at)) }
		for _, m := range e.Markers {
			if distance(m) <= float64(e.Snap) && (len(e.Modes) == 0 || slices.Contains(e.Modes, m.Kind)) {
				candidates = append(candidates, m)
			}
		}
		sort.SliceStable(candidates, func(i, j int) bool { return distance(candidates[i]) < distance(candidates[j]) })
		if len(candidates) > 0 {
			at = candidates[0].Time
		}
	}
	return at, candidates[:min(len(candidates), 30)], nil
}

func audioEdit(ctx context.Context, s Service, p Project, in map[string]any) (Result, error) {
	var e audioEditSpec
	if err := audioDecode(in, &e); err != nil {
		return Result{}, err
	}
	at, candidates, err := e.position()
	if err != nil {
		return Result{}, err
	}
	out := map[string]any{"at_us": at, "sample": audioSamples(at), "candidates": candidates}
	if e.Edit == "snap" {
		return Result{Value: out}, nil
	}
	if err := e.validate(); err != nil {
		return Result{}, err
	}
	if e.Index < 0 || e.Index >= len(e.Clips) {
		return Result{}, errors.New("select a clip")
	}
	c := e.Clips[e.Index]
	switch e.Edit {
	case "move":
		c.Start = at
	case "crossfade":
		if e.Index+1 >= len(e.Clips) || at < c.Start || at >= c.Start+c.length() || c.Loops > 1 {
			return Result{}, errors.New("choose a position in the outgoing unlooped clip, followed by another clip")
		}
		c.FadeOut = c.Start + c.length() - at
		next := &e.Clips[e.Index+1]
		next.Start = at
		next.FadeIn = c.FadeOut
	case "fit":
		if at <= c.Start {
			return Result{}, errors.New("select the new end after clip start")
		}
		c.Fit = at - c.Start
		// Stretch the envelope and fade lengths with the edge.
		ratio := float64(c.Fit) / float64(e.Clips[e.Index].length())
		for i, v := range c.Volume {
			c.Volume[i].TimeUS = int64(math.Round(float64(v.TimeUS) * ratio))
		}
		c.FadeIn = int64(math.Round(float64(c.FadeIn) * ratio))
		c.FadeOut = int64(math.Round(float64(c.FadeOut) * ratio))
		out["tempo_ratio"] = float64(c.Duration) / float64(c.Fit)
		if math.Abs(float64(c.Fit)/float64(c.Duration)-1) > .1 {
			out["warning"] = "Stretch exceeds 10%. Check transients."
		}
	case "split", "trim_in", "trim_out":
		cut := at - c.Start
		if cut <= 0 || cut >= c.length() || c.Loops > 1 {
			return Result{}, errors.New("select a point inside an unlooped clip")
		}
		if cut < c.FadeIn || cut > c.length()-c.FadeOut {
			return Result{}, errors.New("move the cut outside the fade")
		}
		left, right := c, c
		left.Duration = int64(math.Round(float64(c.Duration) * float64(cut) / float64(c.length())))
		left.Fit = cut
		left.FadeOut = 0
		left.Volume = stitch.TrimAutomation(c.Volume, 0, cut)
		right.Start = at
		right.In += left.Duration
		right.Duration -= left.Duration
		right.Fit = c.length() - cut
		right.FadeIn = 0
		right.Volume = stitch.TrimAutomation(c.Volume, cut, right.Fit)
		c = left
		if e.Edit == "trim_in" {
			c = right
		}
		if e.Edit == "split" {
			e.Clips = slices.Insert(e.Clips, e.Index+1, right)
		}
	default:
		return Result{}, errors.New("edit must be split, trim_in, trim_out, crossfade, fit, move or snap")
	}
	e.Clips[e.Index] = c
	if err := e.validate(); err != nil {
		return Result{}, err
	}
	out["clips"] = e.Clips
	return Result{Value: out}, nil
}
