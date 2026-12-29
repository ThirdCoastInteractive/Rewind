package ffmpeg

import (
	"runtime"
	"strconv"
)

// ExportThreadCount is the thread budget for one export encode.
// configured <= 0 uses runtime.NumCPU() clamped to 1..16.
// configured > 0 is clamped to 1..32.
// Ingest host-share caps are a different knob and are not applied here.
func ExportThreadCount(configured int) int {
	if configured <= 0 {
		n := runtime.NumCPU()
		if n < 1 {
			return 1
		}
		if n > 16 {
			return 16
		}
		return n
	}
	if configured > 32 {
		return 32
	}
	return configured
}

// ExportThreads sets the thread budget on one export command.
// n <= 0 leaves thread flags off so unrelated ffmpeg commands stay unchanged.
// -filter_complex_threads is emitted immediately before -filter_complex.
// -threads is emitted beside libx264 and libvpx-vp9, not as a post-graph global.
func ExportThreads(n int) Option {
	return OptionFunc(func(cmd *Command) {
		if n > 0 {
			cmd.exportThreads = n
		}
	})
}

func appendFilterComplex(args []string, graph string, threads int) []string {
	if threads > 0 {
		args = append(args, "-filter_complex_threads", strconv.Itoa(threads))
	}
	return append(args, "-filter_complex", graph)
}

// withCodecThreads inserts -threads N immediately after -c:v libx264 or
// libvpx-vp9. Other codecs, including stream copy, are left alone.
// It does not add sliced-threads or -cpu-used.
func withCodecThreads(args []string, threads int) []string {
	if threads < 1 || len(args) == 0 {
		return args
	}
	n := strconv.Itoa(threads)
	out := make([]string, 0, len(args)+2)
	for i := 0; i < len(args); i++ {
		if args[i] == "-c:v" && i+1 < len(args) {
			codec := args[i+1]
			out = append(out, "-c:v", codec)
			i++
			if (codec == "libx264" || codec == "libvpx-vp9") && (i+1 >= len(args) || args[i+1] != "-threads") {
				out = append(out, "-threads", n)
			}
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// withDecoderThreads bounds decoder fan-out in multi-input exports.
// FFmpeg treats thread options before an input as that input's decoder budget.
func withDecoderThreads(args []string, threads int) []string {
	if threads < 1 || len(args) == 0 {
		return args
	}
	out := make([]string, 0, len(args)+2)
	blockStart := 0
	for i, arg := range args {
		if arg == "-i" {
			// Keep a caller's input-specific thread choice. Options for the
			// current input appear after the prior input and before this -i.
			if !hasFlag(args[blockStart:i], "-threads") {
				out = append(out, "-threads", strconv.Itoa(threads))
			}
			if i+1 < len(args) {
				blockStart = i + 2
			} else {
				blockStart = i + 1
			}
		}
		out = append(out, arg)
	}
	return out
}
