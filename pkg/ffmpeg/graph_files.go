package ffmpeg

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// FFmpeg 5 (the worker image) accepts graph files. Keep filter text off
// exec's argument list, including a single large graph on a small project.
func fileBackedGraphs(args []string) ([]string, func(), error) {
	size := 0
	for _, arg := range args {
		size += len(arg) + 3
	}
	if size < 16*1024 {
		return args, func() {}, nil
	}
	var dir string
	cleanup := func() {
		if dir != "" {
			os.RemoveAll(dir)
		}
	}
	var out []string
	lavfi := false
	for i := 0; i < len(args); i++ {
		flag := ""
		switch args[i] {
		case "-f":
			lavfi = i+1 < len(args) && args[i+1] == "lavfi"
		case "-i":
			if lavfi && i+1 < len(args) && len(args[i+1]) > 1024 {
				flag = "-graph_file"
			}
			lavfi = false
		case "-filter_complex":
			flag = "-filter_complex_script"
		case "-vf":
			flag = "-filter_script:v"
		case "-af":
			flag = "-filter_script:a"
		}
		if flag == "" || i+1 >= len(args) {
			out = append(out, args[i])
			continue
		}
		if dir == "" {
			var err error
			dir, err = os.MkdirTemp("", "rewind-graph-")
			if err != nil {
				return nil, nil, fmt.Errorf("create FFmpeg graph directory: %w", err)
			}
		}
		i++
		path := filepath.Join(dir, strconv.Itoa(i)+".ffgraph")
		if err := os.WriteFile(path, []byte(args[i]), 0600); err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("write FFmpeg graph: %w", err)
		}
		out = append(out, flag, path)
		if flag == "-graph_file" {
			out = append(out, "-i", "graph")
		}
	}
	return out, cleanup, nil
}
