package ffmpeg

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// TimedEffect changes the composed picture over a half-open project time range.
type TimedEffect struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	StartUS int64  `json:"start_us"`
	EndUS   int64  `json:"end_us"`
}

type EffectPreset struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

func StitchEffectPresets() []EffectPreset {
	return []EffectPreset{
		{"punch_in", "Punch in"}, {"push_in", "Push in"}, {"freeze", "Freeze frame"},
		{"slow_mo", "Half-speed slow motion"}, {"smooth_slow_mo", "Smooth half-speed"}, {"speed_ramp", "Speed ramp"},
		{"reverse", "Reverse"}, {"rewind_stutter", "Rewind stutter"},
		{"glitch", "Glitch"}, {"vhs", "VHS trails"}, {"shake", "Camera shake"},
		{"flash", "Flash"}, {"color_pop", "Color pop"}, {"negative", "Negative"},
		{"ghost", "Ghost trails"}, {"grain", "Film grain"},
	}
}

// WithTimedEffects applies effects before captions. trimStartUS and trimDurationUS
// discard the picture and sound context needed to reconstruct a partial effect.
func WithTimedEffects(effects []TimedEffect, trimStartUS, trimDurationUS int64) Option {
	return OptionFunc(func(cmd *Command) {
		cmd.effects = effects
		cmd.effectTrimStartUS = trimStartUS
		cmd.effectTrimDurationUS = trimDurationUS
	})
}

// Effects consume a finite number of input frames and deliver exactly the same
// number of output frames. The sound branch never passes through these filters.
func timedEffectFilter(kind string, frames, width, height int, fps float64) string {
	size := fmt.Sprintf(":d=1:s=%dx%d:fps=%g", width, height, fps)
	center := ":x='iw/2-iw/zoom/2':y='ih/2-ih/zoom/2'"
	switch kind {
	case "punch_in":
		return "zoompan=z=1.25" + center + size
	case "push_in":
		return fmt.Sprintf("zoompan=z='1+0.25*on/%d'", max(1, frames-1)) + center + size
	case "shake":
		return "zoompan=z=1.08:x='(iw-iw/zoom)*(0.5+0.48*sin(on*2.7))':y='(ih-ih/zoom)*(0.5+0.48*sin(on*1.9+1))'" + size
	case "freeze":
		// Drain every frame in the segment. An early trim can signal EOF
		// to the upstream segment filter before its next output opens.
		return "select='eq(n,0)'"
	case "reverse":
		return "reverse"
	case "rewind_stutter":
		chunk := max(1, (frames+2)/3)
		return fmt.Sprintf("select='lt(n,%d)',reverse,loop=loop=2:size=%d:start=0", chunk, chunk)
	case "slow_mo":
		return fmt.Sprintf("setpts=2*PTS,fps=%g", fps)
	case "smooth_slow_mo":
		return fmt.Sprintf("tpad=stop_mode=clone:stop=2,setpts=2*PTS,minterpolate=fps=%g:mi_mode=blend", fps)
	case "speed_ramp":
		// Output time bends from 1.6x to 0.4x the input frame interval.
		return fmt.Sprintf("settb=AVTB,setpts='PTS*(1.6-0.6*N/%d)',fps=%g", max(1, frames-1), fps)
	case "glitch":
		return "rgbashift=rh=6:bh=-5:rv=2,noise=alls=10:allf=t:all_seed=17"
	case "vhs":
		return "chromashift=cbh=3:crh=-3,lagfun=decay=0.94,noise=alls=8:allf=t:all_seed=23,vignette"
	case "flash":
		return "eq=brightness=0.55"
	case "color_pop":
		return "hue=h=35:s=1.8"
	case "negative":
		return "negate"
	case "ghost":
		return "lagfun=decay=0.85,tmix=frames=5:weights='1 1 1 1 1'"
	case "grain":
		return "noise=alls=12:allf=t:all_seed=11"
	}
	return "null"
}

// segment sends frames downstream in order and closes each finished branch.
// In particular, reverse can buffer only the short effect slice.
func timedEffectChains(input string, effects []TimedEffect, width, height int, fps float64, totalFrames int) ([]string, string) {
	type span struct {
		start, frames int
		kind          string
	}
	var spans []span
	cursor := 0
	for _, effect := range effects {
		first := max(cursor, int(math.Round(float64(effect.StartUS)*fps/1e6)))
		if first >= totalFrames {
			break
		}
		last := min(totalFrames, max(first+1, int(math.Round(float64(effect.EndUS)*fps/1e6))))
		if first > cursor {
			spans = append(spans, span{start: cursor, frames: first - cursor})
		}
		spans = append(spans, span{first, last - first, effect.Kind})
		cursor = last
	}
	if len(spans) == 0 {
		return nil, input
	}
	if cursor < totalFrames {
		spans = append(spans, span{start: cursor})
	}
	var cuts, inputs, outputs []string
	var chains []string
	for i, s := range spans {
		if i > 0 {
			cuts = append(cuts, strconv.Itoa(s.start))
		}
		in, out := fmt.Sprintf("[fxin%d]", i), fmt.Sprintf("[fxout%d]", i)
		inputs = append(inputs, in)
		outputs = append(outputs, out)
		filter := "setpts=PTS-STARTPTS"
		if s.kind != "" {
			filter += "," + timedEffectFilter(s.kind, s.frames, width, height, fps)
			filter += fmt.Sprintf(",format=yuv420p,setsar=1,tpad=stop_mode=clone:stop=%d,select='lt(n,%d)'", s.frames, s.frames)
		}
		chains = append(chains, in+filter+out)
	}
	split := fmt.Sprintf("[%s]settb=1/%g,setpts=N,format=yuv420p,setsar=1", input, fps)
	if len(cuts) > 0 {
		split += fmt.Sprintf(",segment=frames='%s'", strings.Join(cuts, "|"))
	}
	split += strings.Join(inputs, "")
	chains = append([]string{split}, chains...)
	chains = append(chains, fmt.Sprintf("%sconcat=n=%d:v=1:a=0,settb=1/%g,setpts=N[fxpicture]", strings.Join(outputs, ""), len(spans), fps))
	return chains, "fxpicture"
}
