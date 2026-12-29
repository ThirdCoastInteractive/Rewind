package ffmpeg

import (
	"fmt"
	"strings"
	"unicode"
)

// audioChainFilters are one-input audio filters a raw chain may append.
var audioChainFilters = map[string]bool{
	"volume": true, "highpass": true, "lowpass": true, "bass": true, "treble": true,
	"equalizer": true, "acompressor": true, "alimiter": true, "loudnorm": true,
	"agate": true, "afade": true, "atempo": true, "dynaudnorm": true, "afftdn": true,
	"aecho": true, "chorus": true, "flanger": true, "crystalizer": true,
	"extrastereo": true, "silenceremove": true, "anlmdn": true,
}

// blockedChainFilters read files, open devices, or need more than one input.
var blockedChainFilters = map[string]bool{
	"movie": true, "amovie": true, "sendcmd": true, "asendcmd": true, "zmq": true, "azmq": true,
	"afir": true, "anullsrc": true, "sine": true, "anoisesrc": true, "aevalsrc": true, "flite": true,
	"sofalizer": true, "arnndn": true, "ladspa": true, "lv2": true, "ass": true, "subtitles": true,
	"overlay": true, "blend": true, "concat": true, "hstack": true, "vstack": true, "xstack": true,
	"maskedmerge": true, "alphamerge": true, "scale2ref": true, "lut": true, "lut1d": true,
	"lut3d": true, "haldclut": true, "signature": true, "vmaf": true, "psnr": true, "ssim": true,
	"msad": true, "drawtext": true, "testsrc": true, "testsrc2": true, "smptebars": true,
	"color": true, "nullsrc": true, "mandelbrot": true, "cellauto": true, "life": true,
	"haldclutsrc": true, "allrgb": true, "allyuv": true, "rgbtestsrc": true, "yuvtestsrc": true,
	"pal75bars": true, "pal100bars": true, "coreimagesrc": true, "openclsrc": true,
	"gradients": true, "mptestsrc": true, "zoneplate": true, "perlin": true, "ddagrab": true,
	"kmsgrab": true, "amix": true, "amerge": true, "acrossfade": true, "join": true,
}

// SplitFilterChain checks a comma-separated FFmpeg filter chain and splits it
// into video and audio filters. Each piece is one filter name plus its own options.
// Filters that read files, open devices, or need another input are rejected.
func SplitFilterChain(chain string) (video, audio []string, err error) {
	chain = strings.TrimSpace(chain)
	if chain == "" {
		return nil, nil, nil
	}
	if len(chain) > 480 {
		return nil, nil, fmt.Errorf("filter chain is longer than 480 characters")
	}
	if strings.ContainsAny(chain, ";[]{}\\\"'`\n\r") || strings.Contains(chain, "..") || strings.Contains(chain, "/") {
		return nil, nil, fmt.Errorf("filter chain may only list filters separated by commas")
	}
	parts := strings.Split(chain, ",")
	if len(parts) > 8 {
		return nil, nil, fmt.Errorf("filter chain has more than 8 filters")
	}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, nil, fmt.Errorf("filter chain has an empty filter")
		}
		name, _, _ := strings.Cut(part, "=")
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || !filterChainName(name) {
			return nil, nil, fmt.Errorf("filter name %q is not allowed", name)
		}
		if blockedChainFilters[name] || strings.Contains(part, "filename") || strings.Contains(part, "textfile") || strings.Contains(part, "fontfile") || strings.Contains(part, "fontsdir") {
			return nil, nil, fmt.Errorf("filter %q is not available in a chain", name)
		}
		if audioChainFilters[name] {
			audio = append(audio, part)
			continue
		}
		video = append(video, part)
	}
	return video, audio, nil
}

func filterChainName(name string) bool {
	for i, r := range name {
		if i == 0 && !unicode.IsLetter(r) {
			return false
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return name != ""
}
