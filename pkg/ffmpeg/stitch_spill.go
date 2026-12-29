package ffmpeg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// spillStitchTransitions materializes long transition prefixes as lossless
// streams. It cuts the compiled graph, not the timeline: no durations are
// rounded again, and captions, effects and master audio remain on the final pass.
func spillStitchTransitions(ctx context.Context, args []string, parent string, start func(*Process) error) ([]string, func(), error) {
	original := args
	graphAt := -1
	for i, arg := range args {
		if arg == "-filter_complex" && i+1 < len(args) {
			graphAt = i
			break
		}
	}
	if graphAt < 0 {
		return args, func() {}, nil
	}
	graph := args[graphAt+1]
	var dir string
	var previousPath string
	cleanup := func() {
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
	}
	for pass := 0; ; pass++ {
		stage, rest, picture, sound, timebase := stitchTransitionPrefix(graph)
		if stage == "" {
			break
		}
		if dir == "" {
			var err error
			dir, err = os.MkdirTemp(parent, ".stitch-transitions-")
			if err != nil {
				return nil, cleanup, err
			}
		}
		path := filepath.Join(dir, fmt.Sprintf("prefix-%d.nut", pass))
		// Preserve native pixels, float samples and timestamps at the graph cut.
		cmd := append([]string(nil), args[:graphAt]...)
		cmd = append(cmd, "-filter_complex", stage, "-map", "["+picture+"]", "-map", "["+sound+"]",
			"-c:v", "ffv1", "-level", "3", "-threads:v", "1", "-fps_mode", "passthrough", "-enc_time_base:v", "1:1000000",
			"-c:a", "pcm_f32le", "-avoid_negative_ts", "disabled", path)
		cmd = pruneStitchGraphInputs(cmd)
		if err := RunWithEncoderRetry(ctx, cmd, nil, start, nil); err != nil {
			cleanup()
			return nil, func() {}, fmt.Errorf("stitch transition disk pass: %w", err)
		}
		probe, err := Probe(ctx, path)
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
		// Very short overlapping fades can yield an empty prefix even though
		// downstream padding produces a valid program. Keep that graph intact.
		picturePresent := false
		if streams, ok := probe.RawJSON["streams"].([]any); ok {
			for _, raw := range streams {
				if stream, ok := raw.(map[string]any); ok && stream["codec_type"] == "video" {
					if pix, ok := stream["pix_fmt"].(string); ok && pix != "" {
						picturePresent = true
					}
				}
			}
		}
		if !picturePresent {
			cleanup()
			return original, func() {}, nil
		}
		if previousPath != "" {
			_ = os.Remove(previousPath)
		}
		previousPath = path
		input := countInputs(args[:graphAt])
		prefix := append([]string(nil), args[:graphAt]...)
		prefix = append(prefix, "-threads", "1", "-i", path)
		graph = fmt.Sprintf("[%d:v]settb=expr=%s[%s];[%d:a]aformat=sample_fmts=fltp[%s];%s", input, timebase, picture, input, sound, rest)
		tail := append([]string(nil), args[graphAt+2:]...)
		graphAt = len(prefix)
		args = append(prefix, "-filter_complex", graph)
		args = append(args, tail...)
	}
	return pruneStitchGraphInputs(args), cleanup, nil
}

// Unused original inputs must not retain decoder pools after a prefix is on disk.
func pruneStitchGraphInputs(args []string) []string {
	graphAt := -1
	for i, arg := range args {
		if arg == "-filter_complex" && i+1 < len(args) {
			graphAt = i
			break
		}
	}
	if graphAt < 0 {
		return args
	}
	used := map[int]bool{}
	stitchGraphPads(args[graphAt+1], func(p string) string {
		head, _, found := strings.Cut(p, ":")
		if n, e := strconv.Atoi(head); found && e == nil {
			used[n] = true
		}
		return p
	})
	out := append([]string(nil), args[:2]...)
	last, index := 2, 0
	remap := map[int]int{}
	for i := 2; i < graphAt; i++ {
		if args[i] != "-i" {
			continue
		}
		i++
		if used[index] {
			remap[index] = len(remap)
			out = append(out, args[last:i+1]...)
		}
		last = i + 1
		index++
	}
	out = append(out, args[last:graphAt+1]...)
	graph := stitchGraphPads(args[graphAt+1], func(p string) string {
		head, tail, found := strings.Cut(p, ":")
		if n, e := strconv.Atoi(head); found && e == nil {
			if next, ok := remap[n]; ok {
				return strconv.Itoa(next) + ":" + tail
			}
		}
		return p
	})
	out = append(out, graph)
	return append(out, args[graphAt+2:]...)
}

type stitchGraphNode struct {
	text            string
	inputs, outputs []string
}

// Split only outside filter quoting/escaping (paths and ASS text may contain ;).
func splitStitchGraph(graph string) []stitchGraphNode {
	var nodes []stitchGraphNode
	first := 0
	quoted := false
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		n := stitchGraphNode{text: s}
		end := len(s)
		for end > 0 && s[end-1] == ']' {
			at := strings.LastIndexByte(s[:end], '[')
			if at < 0 {
				break
			}
			n.outputs = append(n.outputs, s[at+1:end-1])
			end = at
		}
		stitchGraphPads(s[:end], func(p string) string { n.inputs = append(n.inputs, p); return p })
		nodes = append(nodes, n)
	}
	for i := 0; i < len(graph); i++ {
		if graph[i] == '\\' && i+1 < len(graph) {
			i++
			continue
		}
		if graph[i] == '\'' {
			quoted = !quoted
		}
		if graph[i] == ';' && !quoted {
			add(graph[first:i])
			first = i + 1
		}
	}
	add(graph[first:])
	return nodes
}

func stitchTransitionPrefix(graph string) (stage, rest, picture, sound, timebase string) {
	nodes := splitStitchGraph(graph)
	producer := map[string]int{}
	var joins []int
	for i, n := range nodes {
		for _, out := range n.outputs {
			producer[out] = i
			if strings.HasPrefix(out, "xn") {
				if j, e := strconv.Atoi(strings.TrimPrefix(out, "xn")); e == nil {
					joins = append(joins, j)
				}
			}
		}
	}
	// Keep at most eight transition joins in one graph. Hard-cut batches already
	// have their own disk path. Split-audio graphs without paired joins stay intact.
	if len(joins) <= 8 {
		return
	}
	for _, join := range joins[7:] {
		v, a := fmt.Sprintf("xn%d", join), fmt.Sprintf("xa%d", join-1)
		if _, ok := producer[a]; !ok {
			continue
		}
		selected := map[int]bool{}
		var visit func(string)
		visit = func(p string) {
			i, ok := producer[p]
			if !ok || selected[i] {
				return
			}
			selected[i] = true
			for _, in := range nodes[i].inputs {
				visit(in)
			}
		}
		visit(v)
		visit(a)
		valid := true
		for i, n := range nodes {
			if selected[i] {
				continue
			}
			for _, in := range n.inputs {
				if p, ok := producer[in]; ok && selected[p] && in != v && in != a {
					valid = false
				}
			}
		}
		if !valid {
			continue
		}
		var left, right []string
		for i, n := range nodes {
			if selected[i] {
				left = append(left, n.text)
			} else {
				right = append(right, n.text)
			}
		}
		if len(right) == 0 {
			continue
		}
		_, tb, ok := strings.Cut(nodes[producer[v]].text, "settb=expr=")
		if !ok {
			continue
		}
		tb, _, _ = strings.Cut(tb, ",")
		return strings.Join(left, ";"), strings.Join(right, ";"), v, a, tb
	}
	return
}
