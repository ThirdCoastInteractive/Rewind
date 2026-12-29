package ffmpeg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Cross-timeline sound edits and overlapping lanes must share one composition
// graph. If its input list alone is too wide, pack the selected streams into
// lossless NUT containers first. The final graph still sees independent streams
// and applies every original filter at its original position on the timeline.
type stitchInputPack struct {
	path string
	pads []string // original graph input labels, in mux order
}

func packStitchInputs(ctx context.Context, args []string, parent string, start func(*Process) error) ([]string, func(), error) {
	var blocks [][]string
	last := 2 // StitchCommand begins with -hide_banner -y.
	graph := -1
	bytes := 0
	for i := 2; i+1 < len(args); i++ {
		if args[i] == "-filter_complex" {
			graph = i + 1
			break
		}
		if args[i] != "-i" {
			continue
		}
		i++
		block := args[last : i+1]
		blocks = append(blocks, block)
		for _, arg := range block {
			bytes += len(arg) + 3
		}
		last = i + 1
	}
	const budget = 16 * 1024
	if graph < 0 || (len(blocks) <= 32 && bytes < budget) {
		return args, func() {}, nil
	}
	dir, err := os.MkdirTemp(parent, ".stitch-inputs-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(dir) }
	prepared, err := buildStitchInputPacks(ctx, dir, args, blocks, last, graph, start)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return prepared, cleanup, nil
}

// Match only unquoted filtergraph link labels. A quoted filename or title can
// itself contain square brackets.
func stitchGraphPads(graph string, replace func(string) string) string {
	var out strings.Builder
	quoted := false
	for i := 0; i < len(graph); i++ {
		c := graph[i]
		if c == '\\' && i+1 < len(graph) {
			out.WriteString(graph[i : i+2])
			i++
			continue
		}
		if c == '\'' {
			quoted = !quoted
		}
		if c == '[' && !quoted {
			if n := strings.IndexByte(graph[i+1:], ']'); n >= 0 {
				pad := graph[i+1 : i+1+n]
				out.WriteByte('[')
				out.WriteString(replace(pad))
				out.WriteByte(']')
				i += n + 1
				continue
			}
		}
		out.WriteByte(c)
	}
	return out.String()
}

func buildStitchInputPacks(ctx context.Context, dir string, args []string, blocks [][]string, last, graph int, start func(*Process) error) ([]string, error) {
	used := map[string]bool{}
	stitchGraphPads(args[graph], func(pad string) string { used[pad] = true; return pad })
	writePack := func(path string, input, maps, codecs []string) error {
		cmd := append([]string{"-hide_banner", "-y", "-filter_threads", "1"}, input...)
		cmd = append(cmd, maps...)
		cmd = append(cmd, codecs...)
		cmd = append(cmd, path)
		if err := RunWithEncoderRetry(ctx, cmd, nil, start, nil); err != nil {
			return fmt.Errorf("prepare stitch input streams: %w", err)
		}
		return nil
	}
	var packs []stitchInputPack
	for first := 0; first < len(blocks); {
		var input, maps, pads []string
		end := first
		size := 0
		for ; end < len(blocks) && end-first < stitchBatchSize; end++ {
			block := blocks[end]
			blockSize := 0
			for _, arg := range block {
				blockSize += len(arg) + 3
			}
			if end > first && size+blockSize > 16*1024 {
				break
			}
			size += blockSize
			input = append(input, block...)
			for _, kind := range []string{"v", "a"} {
				pad := strconv.Itoa(end) + ":" + kind
				if used[pad] {
					pads = append(pads, pad)
					maps = append(maps, "-map", strconv.Itoa(end-first)+":"+kind+":0")
				}
			}
		}
		if len(pads) > 0 {
			path := filepath.Join(dir, fmt.Sprintf("inputs-%d.nut", first))
			codecs := []string{"-c:v", "ffv1", "-threads:v", "1", "-fps_mode", "passthrough", "-enc_time_base:v", "-1", "-c:a", "pcm_f32le"}
			if err := writePack(path, input, maps, codecs); err != nil {
				return nil, err
			}
			packs = append(packs, stitchInputPack{path, pads})
		}
		first = end
	}
	// Joining full stream sets is a packet copy. Each command has constant
	// fan-in regardless of the number of original timeline inputs.
	for level := 0; len(packs) > stitchBatchSize; level++ {
		var next []stitchInputPack
		for i := 0; i < len(packs); i += stitchBatchSize {
			group := packs[i:min(i+stitchBatchSize, len(packs))]
			var input, maps, pads []string
			for j, p := range group {
				input = append(input, "-max_streams", strconv.Itoa(len(p.pads)), "-i", p.path)
				maps = append(maps, "-map", strconv.Itoa(j))
				pads = append(pads, p.pads...)
			}
			path := filepath.Join(dir, fmt.Sprintf("merged-%d-%d.nut", level, i))
			if err := writePack(path, input, maps, []string{"-c", "copy"}); err != nil {
				return nil, err
			}
			next = append(next, stitchInputPack{path, pads})
			for _, p := range group {
				if err := os.Remove(p.path); err != nil {
					return nil, err
				}
			}
		}
		packs = next
	}
	replacements := map[string]string{}
	out := append([]string(nil), args[:2]...)
	for i, p := range packs {
		out = append(out, "-threads", "1", "-max_streams", strconv.Itoa(len(p.pads)), "-i", p.path)
		for j, pad := range p.pads {
			replacements[pad] = fmt.Sprintf("%d:%d", i, j)
		}
	}
	out = append(out, args[last:graph]...)
	out = append(out, stitchGraphPads(args[graph], func(pad string) string {
		if label, ok := replacements[pad]; ok {
			return label
		}
		return pad
	}))
	return append(out, args[graph+1:]...), nil
}
