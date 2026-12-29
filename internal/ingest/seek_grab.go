package ingest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

const (
	seekGrabParallel   = 8
	seekLinearParallel = 2
)

type seekCommand func(context.Context, []string) error

type seekLevelKey struct{}

// Count verified levels and completed cells within this level. A long DVR
// recording can spend hours in the first level alone. The existing heartbeat
// persists the latest value without adding a database write per frame.
func withSeekLevelProgress(ctx context.Context, ready, levels int) context.Context {
	st := progressState(ctx)
	if st == nil || levels <= 0 {
		return ctx
	}
	completed := 0
	advance := func(cells, total int) {
		st.mu.Lock()
		defer st.mu.Unlock()
		completed += cells
		// Reserve the last cell until the manifest has been published.
		fraction := float64(min(completed, total-1)) / float64(total)
		st.percent = clampPercent(100 * (float64(ready) + fraction) / float64(levels))
	}
	advance(0, 1)
	return context.WithValue(ctx, seekLevelKey{}, advance)
}

func advanceSeekLevel(ctx context.Context, cells, total int) {
	if advance, ok := ctx.Value(seekLevelKey{}).(func(int, int)); ok && total > 0 {
		advance(cells, total)
	}
}

func seekStrategy(interval, gopSeconds float64) string {
	if interval > 0 && gopSeconds > 0 && interval >= gopSeconds*1.5 {
		return "seek"
	}
	return "linear"
}

func seekCellOrigin(cue, cols, rows, thumbW, thumbH int) (sheet, x, y int) {
	frames := cols * rows
	if frames < 1 || cols < 1 {
		return 0, 0, 0
	}
	sheet = cue / frames
	cell := cue % frames
	x = (cell % cols) * thumbW
	y = (cell / cols) * thumbH
	return
}

func formatSeekSeconds(v float64) string {
	return strconv.FormatFloat(v, 'f', 3, 64)
}

func seekScaleCrop(lvl seekLevelSpec) string {
	return fmt.Sprintf(
		"scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d",
		lvl.ThumbWidth, lvl.ThumbHeight, lvl.ThumbWidth, lvl.ThumbHeight,
	)
}

func seekGrabArgs(video string, lvl seekLevelSpec, timestamp float64, dest string) []string {
	return []string{
		"-hide_banner", "-y",
		"-hwaccel", "none",
		"-threads", "1",
		"-filter_threads", "1",
		"-accurate_seek",
		"-ss", formatSeekSeconds(timestamp),
		"-i", video,
		"-frames:v", "1",
		"-an",
		"-vf", seekScaleCrop(lvl),
		"-f", "rawvideo",
		"-pix_fmt", "rgb24",
		dest,
	}
}

func linearSheetArgs(video string, lvl seekLevelSpec, sheetStart, chunkSeconds float64, dest string) []string {
	vf := fmt.Sprintf(
		"fps=1/%g:eof_action=pass,%s,tile=%dx%d",
		lvl.IntervalSeconds, seekScaleCrop(lvl), lvl.Cols, lvl.Rows,
	)
	return []string{
		"-hide_banner", "-y",
		"-hwaccel", "none",
		"-threads", "4",
		"-filter_threads", "4",
		"-accurate_seek",
		"-ss", formatSeekSeconds(sheetStart),
		"-i", video,
		"-t", formatSeekSeconds(chunkSeconds),
		"-an",
		"-vf", vf,
		"-frames:v", "1",
		"-q:v", "4",
		dest,
	}
}

func sheetEncodeArgs(rawPath string, lvl seekLevelSpec, dest string) []string {
	return []string{
		"-hide_banner", "-y",
		"-hwaccel", "none",
		"-threads", "1",
		"-f", "rawvideo",
		"-pix_fmt", "rgb24",
		"-s", fmt.Sprintf("%dx%d", lvl.ThumbWidth, lvl.ThumbHeight),
		"-i", rawPath,
		"-vf", fmt.Sprintf("tile=%dx%d", lvl.Cols, lvl.Rows),
		"-frames:v", "1",
		"-q:v", "4",
		dest,
	}
}

func probeKeyframeGap(ctx context.Context, videoPath string) float64 {
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "packet=pts_time,flags",
		"-of", "csv=p=0",
		"-read_intervals", "0%+30",
		videoPath,
	)
	out, err := cmd.Output()
	if err != nil {
		slog.Warn("seek keyframe probe failed; using a linear pass", "error", err)
		return 0
	}
	gap := seekKeyframeGap(string(out))
	if gap == 0 {
		slog.Warn("seek keyframe probe returned no gap; using a linear pass")
	}
	return gap
}

func seekKeyframeGap(packets string) float64 {
	var first float64
	foundFirst := false
	for _, line := range strings.Split(packets, "\n") {
		pts, flags, ok := strings.Cut(strings.TrimSpace(line), ",")
		// AV1 decoders can emit non-key frames even with -skip_frame nokey.
		// Packet flags identify real seek points without decoding frames.
		if !ok || !strings.HasPrefix(flags, "K") {
			continue
		}
		seconds, err := strconv.ParseFloat(pts, 64)
		if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
			continue
		}
		if !foundFirst {
			first, foundFirst = seconds, true
		} else if seconds > first {
			return seconds - first
		}
	}
	return 0
}

func runFFmpegArgs(ctx context.Context, args []string) error {
	return ffmpeg.WithHostShareSlot(ctx, func() error {
		cmd := exec.CommandContext(ctx, "ffmpeg", args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				return fmt.Errorf("ffmpeg: %w", err)
			}
			return fmt.Errorf("ffmpeg: %w (%s)", err, msg)
		}
		return nil
	})
}

func completeJPEG(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 4 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var head [2]byte
	if _, err := io.ReadFull(f, head[:]); err != nil || head[0] != 0xFF || head[1] != 0xD8 {
		return false
	}
	if _, err := f.Seek(-2, io.SeekEnd); err != nil {
		return false
	}
	var tail [2]byte
	if _, err := io.ReadFull(f, tail[:]); err != nil {
		return false
	}
	return tail[0] == 0xFF && tail[1] == 0xD9
}

func removeSeekPartials(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".partial") || strings.HasSuffix(name, ".part.jpg") || strings.HasSuffix(name, ".raw") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func trimSeekCheckpoint(dir string) (int, error) {
	removeSeekPartials(dir)
	prefix := 0
	for completeJPEG(filepath.Join(dir, fmt.Sprintf("seek-%03d.jpg", prefix))) {
		prefix++
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "seek-") || !strings.HasSuffix(name, ".jpg") {
			continue
		}
		n, convErr := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "seek-"), ".jpg"))
		if convErr != nil || n < prefix {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return prefix, err
		}
	}
	return prefix, nil
}

func renameCompleteJPEG(temp, dest string) error {
	if !completeJPEG(temp) {
		_ = os.Remove(temp)
		return fmt.Errorf("incomplete jpeg %s", filepath.Base(dest))
	}
	_ = os.Remove(dest)
	return os.Rename(temp, dest)
}

func writePaddedRawSheet(framePaths []string, width, height, cols, rows int, dest string) error {
	if width < 1 || height < 1 || cols < 1 || rows < 1 {
		return fmt.Errorf("invalid raw sheet")
	}
	frameBytes := width * height * 3
	total := cols * rows
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	blank := make([]byte, frameBytes)
	for i := 0; i < total; i++ {
		var writeErr error
		if i < len(framePaths) && framePaths[i] != "" {
			raw, readErr := os.ReadFile(framePaths[i])
			if readErr != nil {
				_ = out.Close()
				return readErr
			}
			if len(raw) != frameBytes {
				_ = out.Close()
				return fmt.Errorf("raw frame %s is %d bytes, want %d", framePaths[i], len(raw), frameBytes)
			}
			_, writeErr = out.Write(raw)
		} else {
			_, writeErr = out.Write(blank)
		}
		if writeErr != nil {
			_ = out.Close()
			return writeErr
		}
	}
	return out.Close()
}

func parallelDo(ctx context.Context, parallel, n int, fn func(context.Context, int) error) error {
	if n < 1 {
		return nil
	}
	if parallel < 1 {
		parallel = 1
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	sem := make(chan struct{}, parallel)
	var mu sync.Mutex
	var first error
	record := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if first == nil {
			first = err
			cancel()
		}
		mu.Unlock()
	}
	for i := 0; i < n; i++ {
		select {
		case <-ctx.Done():
			wg.Wait()
			if first != nil {
				return first
			}
			return ctx.Err()
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			record(fn(ctx, i))
		}(i)
	}
	wg.Wait()
	return first
}

func generateSeekSheets(ctx context.Context, videoPath, workDir string, lvl seekLevelSpec, duration, gop float64, run seekCommand) error {
	if err := os.MkdirAll(workDir, 0755); err != nil {
		return err
	}
	prefix, err := trimSeekCheckpoint(workDir)
	if err != nil {
		return err
	}
	cues := seekCueCount(duration, lvl.IntervalSeconds)
	framesPer := lvl.Cols * lvl.Rows
	sheets := seekSheetCount(cues, framesPer)
	if sheets == 0 {
		return fmt.Errorf("seek level %s has no sheets", lvl.Name)
	}
	advanceSeekLevel(ctx, prefix*framesPer, cues)
	if prefix >= sheets {
		return nil
	}
	strategy := seekStrategy(lvl.IntervalSeconds, gop)
	slog.Info("seek level", "level", lvl.Name, "strategy", strategy, "resume_sheet", prefix, "sheets", sheets)
	if strategy == "seek" {
		return generateSeekByGrab(ctx, videoPath, workDir, lvl, cues, framesPer, prefix, run)
	}
	return generateSeekLinear(ctx, videoPath, workDir, lvl, cues, framesPer, prefix, run)
}

func generateSeekByGrab(ctx context.Context, videoPath, workDir string, lvl seekLevelSpec, cues, framesPer, prefix int, run seekCommand) error {
	framesDir := filepath.Join(workDir, "frames")
	if err := os.MkdirAll(framesDir, 0755); err != nil {
		return err
	}
	sheets := seekSheetCount(cues, framesPer)
	frameBytes := lvl.ThumbWidth * lvl.ThumbHeight * 3
	for sheet := prefix; sheet < sheets; sheet++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		start := sheet * framesPer
		end := start + framesPer
		if end > cues {
			end = cues
		}
		slog.Info("seek sheet", "level", lvl.Name, "sheet", sheet, "sheets", sheets, "strategy", "seek")
		count := end - start
		if err := parallelDo(ctx, seekGrabParallel, count, func(ctx context.Context, i int) error {
			cue := start + i
			dest := filepath.Join(framesDir, fmt.Sprintf("cue-%06d.rgb", cue))
			if info, statErr := os.Stat(dest); statErr == nil && info.Size() == int64(frameBytes) {
				advanceSeekLevel(ctx, 1, cues)
				return nil
			}
			if err := run(ctx, seekGrabArgs(videoPath, lvl, float64(cue)*lvl.IntervalSeconds, dest)); err != nil {
				return err
			}
			info, statErr := os.Stat(dest)
			if statErr != nil {
				return statErr
			}
			if info.Size() != int64(frameBytes) {
				return fmt.Errorf("seek frame %d is %d bytes, want %d", cue, info.Size(), frameBytes)
			}
			advanceSeekLevel(ctx, 1, cues)
			return nil
		}); err != nil {
			return err
		}
		if err := encodeRawSheet(ctx, workDir, framesDir, lvl, sheet, start, end, run); err != nil {
			return err
		}
		for cue := start; cue < end; cue++ {
			_ = os.Remove(filepath.Join(framesDir, fmt.Sprintf("cue-%06d.rgb", cue)))
		}
	}
	_ = os.RemoveAll(framesDir)
	return nil
}

func encodeRawSheet(ctx context.Context, workDir, framesDir string, lvl seekLevelSpec, sheet, start, end int, run seekCommand) error {
	paths := make([]string, 0, end-start)
	for cue := start; cue < end; cue++ {
		paths = append(paths, filepath.Join(framesDir, fmt.Sprintf("cue-%06d.rgb", cue)))
	}
	rawPath := filepath.Join(workDir, fmt.Sprintf("seek-%03d.raw", sheet))
	if err := writePaddedRawSheet(paths, lvl.ThumbWidth, lvl.ThumbHeight, lvl.Cols, lvl.Rows, rawPath); err != nil {
		return err
	}
	defer os.Remove(rawPath)
	partial := filepath.Join(workDir, fmt.Sprintf("seek-%03d.part.jpg", sheet))
	if err := run(ctx, sheetEncodeArgs(rawPath, lvl, partial)); err != nil {
		return err
	}
	return renameCompleteJPEG(partial, filepath.Join(workDir, fmt.Sprintf("seek-%03d.jpg", sheet)))
}

func generateSeekLinear(ctx context.Context, videoPath, workDir string, lvl seekLevelSpec, cues, framesPer, prefix int, run seekCommand) error {
	sheets := seekSheetCount(cues, framesPer)
	indexes := make([]int, 0, sheets-prefix)
	for sheet := prefix; sheet < sheets; sheet++ {
		indexes = append(indexes, sheet)
	}
	return parallelDo(ctx, seekLinearParallel, len(indexes), func(ctx context.Context, i int) error {
		sheet := indexes[i]
		framesIn := framesPer
		if remain := cues - sheet*framesPer; remain < framesIn {
			framesIn = remain
		}
		start := float64(sheet*framesPer) * lvl.IntervalSeconds
		chunk := float64(framesIn) * lvl.IntervalSeconds
		slog.Info("seek sheet", "level", lvl.Name, "sheet", sheet, "sheets", sheets, "strategy", "linear")
		partial := filepath.Join(workDir, fmt.Sprintf("seek-%03d.part.jpg", sheet))
		if err := run(ctx, linearSheetArgs(videoPath, lvl, start, chunk, partial)); err != nil {
			return err
		}
		if err := renameCompleteJPEG(partial, filepath.Join(workDir, fmt.Sprintf("seek-%03d.jpg", sheet))); err != nil {
			return err
		}
		advanceSeekLevel(ctx, framesIn, cues)
		return nil
	})
}
