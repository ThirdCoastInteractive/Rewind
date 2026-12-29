package poster

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Video is one archive file. Box is a stored face box in source pixels.
// A nil Box means no face box is stored. BestReactionFrames does not call a model.
type Video struct {
	ID     string
	Path   string
	Width  int
	Height int
	Box    *Crop
}

// ReactionFrame is one picked timestamp. Partial marks a face crop that had
// no stored box and fell back to the center square.
type ReactionFrame struct {
	T       float64 `json:"t"`
	Crop    *Crop   `json:"crop,omitempty"`
	Partial bool    `json:"partial,omitempty"`
	Score   float64 `json:"score,omitempty"`
}

// Reaction is up to three scene-change timestamps inside a range.
type Reaction struct {
	Frames  []ReactionFrame `json:"frames"`
	Partial bool            `json:"partial"`
	Note    string          `json:"note,omitempty"`
}

// BestReactionFrames samples real frames in [start, end) and returns up to
// three timestamps with the highest average luma change between neighbors.
// It does not call a model. When person is set and Box is nil, the same
// frames are returned with partial set and the note "no face box is stored".
// The face crop is then the center square.
func BestReactionFrames(ctx context.Context, video Video, start, end float64, person string) (Reaction, error) {
	if strings.TrimSpace(video.Path) == "" {
		return Reaction{}, ErrNotFound
	}
	st, err := os.Stat(video.Path)
	if err != nil || !st.Mode().IsRegular() {
		return Reaction{}, ErrNotFound
	}
	if !(end > start) {
		return Reaction{}, fmt.Errorf("range is empty")
	}
	times, luma, err := sampleLuma(ctx, video.Path, start, end)
	if err != nil {
		return Reaction{}, err
	}
	picks := make([]float64, 0, 3)
	indices := PickCuts(luma, 3)
	for _, i := range indices {
		if i >= 0 && i < len(times) {
			picks = append(picks, times[i])
		}
	}
	w, h := video.Width, video.Height
	if (w <= 0 || h <= 0) && strings.TrimSpace(person) != "" && video.Box == nil {
		if pw, ph, perr := probeSize(ctx, video.Path); perr == nil {
			w, h = pw, ph
		}
	}
	reaction := LabelReaction(picks, person, video.Box, w, h)
	changes := NeighborLumaChange(luma)
	for i, index := range indices {
		if i < len(reaction.Frames) && index >= 0 && index < len(changes) {
			reaction.Frames[i].Score = changes[index] / 255
		}
	}
	return reaction, nil
}

// NeighborLumaChange is the absolute change from the previous average luma.
// Index 0 is 0. A high score is a scene cut.
func NeighborLumaChange(luma []float64) []float64 {
	out := make([]float64, len(luma))
	for i := 1; i < len(luma); i++ {
		out[i] = math.Abs(luma[i] - luma[i-1])
	}
	return out
}

// PickCuts returns up to n indexes with the highest neighbor change, in time
// order. Ties keep the earlier index. The first sample is not a cut when
// another sample exists.
func PickCuts(luma []float64, n int) []int {
	if n <= 0 || len(luma) == 0 {
		return nil
	}
	scores := NeighborLumaChange(luma)
	idx := make([]int, len(luma))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		if scores[idx[a]] == scores[idx[b]] {
			return idx[a] < idx[b]
		}
		return scores[idx[a]] > scores[idx[b]]
	})
	picked := make([]int, 0, n)
	for _, i := range idx {
		if i == 0 && len(luma) > 1 {
			continue
		}
		picked = append(picked, i)
		if len(picked) == n {
			break
		}
	}
	if len(picked) == 0 {
		picked = append(picked, 0)
	}
	sort.Ints(picked)
	return picked
}

// LabelReaction attaches a face crop. Without a stored box the crop is the
// center square and partial is set.
func LabelReaction(times []float64, person string, box *Crop, w, h int) Reaction {
	out := Reaction{Frames: make([]ReactionFrame, 0, len(times))}
	partial := strings.TrimSpace(person) != "" && box == nil
	var crop *Crop
	if strings.TrimSpace(person) != "" && box != nil {
		c := *box
		crop = &c
	} else if partial && w > 0 && h > 0 {
		c := CenterSquare(w, h)
		crop = &c
	}
	for _, t := range times {
		fr := ReactionFrame{T: t, Partial: partial}
		if crop != nil {
			c := *crop
			fr.Crop = &c
		}
		out.Frames = append(out.Frames, fr)
	}
	out.Partial = partial
	if partial {
		out.Note = "no face box is stored"
	}
	return out
}

// CenterSquare is the largest square centered in a frame.
func CenterSquare(w, h int) Crop {
	side := w
	if h < side {
		side = h
	}
	if side < 0 {
		side = 0
	}
	return Crop{X: (w - side) / 2, Y: (h - side) / 2, W: side, H: side}
}

func sampleLuma(ctx context.Context, path string, start, end float64) ([]float64, []float64, error) {
	dur := end - start
	frames := int(dur * 2)
	if frames < 2 {
		frames = 2
	}
	if frames > 48 {
		frames = 48
	}
	fps := float64(frames) / dur
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-ss", strconv.FormatFloat(start, 'f', 3, 64),
		"-t", strconv.FormatFloat(dur, 'f', 3, 64),
		"-i", path,
		"-an",
		"-vf", fmt.Sprintf("fps=%g,scale=32:18", fps),
		"-frames:v", strconv.Itoa(frames),
		"-f", "rawvideo", "-pix_fmt", "gray", "pipe:1",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String()
		if len(msg) > 400 {
			msg = msg[:400]
		}
		return nil, nil, fmt.Errorf("ffmpeg sample: %w: %s", err, msg)
	}
	const fw, fh = 32, 18
	raw := stdout.Bytes()
	n := len(raw) / (fw * fh)
	if n == 0 {
		return nil, nil, fmt.Errorf("ffmpeg sample: no frames")
	}
	times := make([]float64, n)
	luma := make([]float64, n)
	step := dur / float64(n)
	for i := 0; i < n; i++ {
		chunk := raw[i*fw*fh : (i+1)*fw*fh]
		sum := 0
		for _, p := range chunk {
			sum += int(p)
		}
		luma[i] = float64(sum) / float64(len(chunk))
		times[i] = start + (float64(i)+0.5)*step
	}
	return times, luma, nil
}

func probeSize(ctx context.Context, path string) (int, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=width,height",
		"-of", "csv=p=0:s=x",
		path,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, 0, err
	}
	parts := strings.Split(strings.TrimSpace(stdout.String()), "x")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("ffprobe size")
	}
	w, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, errH := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("ffprobe size")
	}
	return w, h, nil
}
