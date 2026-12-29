package stitch

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

func applySplitEdit(n *Document, op Operation) ([]string, error) {
	left, right, err := hardCutNext(n.Segments, op.TargetID)
	if err != nil {
		return nil, err
	}
	if err := requireMedia(left); err != nil {
		return nil, err
	}
	if err := requireMedia(right); err != nil {
		return nil, err
	}
	if op.DeltaUS == 0 {
		lockAudio(left)
		lockAudio(right)
		return []string{left.ID, right.ID}, nil
	}
	ensureSplit(left)
	ensureSplit(right)
	left.AudioOutUS += op.DeltaUS
	right.AudioInUS += op.DeltaUS
	if right.AudioInUS < 0 {
		return nil, fmt.Errorf("not enough media before the incoming cut")
	}
	if left.AudioOutUS <= left.AudioInUS || right.AudioOutUS <= right.AudioInUS {
		return nil, fmt.Errorf("sound range must be positive")
	}
	if left.SoundTimelineStartUS() < 0 || right.SoundTimelineStartUS() < 0 {
		return nil, fmt.Errorf("sound starts before the project")
	}
	clearAudioSplitIfLocked(left)
	clearAudioSplitIfLocked(right)
	return []string{left.ID, right.ID}, nil
}

func applySetAudioRange(n *Document, op Operation) (string, error) {
	s := segmentPtr(n.Segments, op.TargetID)
	if s == nil {
		return "", fmt.Errorf("segment missing")
	}
	if err := requireMedia(s); err != nil {
		return "", err
	}
	if op.StartUS < 0 || op.EndUS <= op.StartUS {
		return "", fmt.Errorf("sound range must be positive")
	}
	if op.StartUS == s.SourceInUS && op.EndUS == s.SourceInUS+s.DurationUS {
		lockAudio(s)
		return s.ID, nil
	}
	s.AudioSplit = true
	s.AudioInUS = op.StartUS
	s.AudioOutUS = op.EndUS
	if s.SoundTimelineStartUS() < 0 {
		return "", fmt.Errorf("segment %s sound starts before the project", s.ID)
	}
	return s.ID, nil
}

func applyLockAudio(n *Document, op Operation) (string, error) {
	s := segmentPtr(n.Segments, op.TargetID)
	if s == nil {
		return "", fmt.Errorf("segment missing")
	}
	lockAudio(s)
	return s.ID, nil
}

func applySlip(n *Document, op Operation) (string, error) {
	s := segmentPtr(n.Segments, op.TargetID)
	if s == nil {
		return "", fmt.Errorf("segment missing")
	}
	if err := requireMedia(s); err != nil {
		return "", err
	}
	if op.DeltaUS == 0 {
		return s.ID, nil
	}
	if s.SourceInUS+op.DeltaUS < 0 || (s.AudioSplit && s.AudioInUS+op.DeltaUS < 0) {
		return "", fmt.Errorf("slip starts before the source")
	}
	s.SourceInUS += op.DeltaUS
	if s.AudioSplit {
		s.AudioInUS += op.DeltaUS
		s.AudioOutUS += op.DeltaUS
	}
	return s.ID, nil
}

func applyRoll(n *Document, op Operation) ([]string, error) {
	left, right, err := hardCutNext(n.Segments, op.TargetID)
	if err != nil {
		return nil, err
	}
	if err := requireMedia(left); err != nil {
		return nil, err
	}
	if err := requireMedia(right); err != nil {
		return nil, err
	}
	d := op.DeltaUS
	if d == 0 {
		return []string{left.ID, right.ID}, nil
	}
	if left.DurationUS+d <= 0 || right.DurationUS-d <= 0 {
		return nil, fmt.Errorf("roll exceeds the clips")
	}
	if right.SourceInUS+d < 0 || right.StartUS+d < 0 {
		return nil, fmt.Errorf("not enough media before the incoming cut")
	}
	left.DurationUS += d
	right.StartUS += d
	right.SourceInUS += d
	right.DurationUS -= d
	return []string{left.ID, right.ID}, nil
}

func applySlide(n *Document, op Operation) ([]string, error) {
	prev, cur, next, err := hardCutNeighbors(n.Segments, op.TargetID)
	if err != nil {
		return nil, err
	}
	if err := requireMedia(prev); err != nil {
		return nil, err
	}
	if err := requireMedia(cur); err != nil {
		return nil, err
	}
	if err := requireMedia(next); err != nil {
		return nil, err
	}
	d := op.DeltaUS
	if d == 0 {
		return []string{prev.ID, cur.ID, next.ID}, nil
	}
	if prev.DurationUS+d <= 0 || next.DurationUS-d <= 0 {
		return nil, fmt.Errorf("slide exceeds the neighboring clips")
	}
	if next.SourceInUS+d < 0 {
		return nil, fmt.Errorf("not enough media before the incoming cut")
	}
	if cur.StartUS+d < 0 {
		return nil, fmt.Errorf("slide starts before the project")
	}
	prev.DurationUS += d
	cur.StartUS += d
	next.StartUS += d
	next.SourceInUS += d
	next.DurationUS -= d
	return []string{prev.ID, cur.ID, next.ID}, nil
}

func applyUpsertCensorMark(n *Document, op Operation) (string, error) {
	label := strings.TrimSpace(op.Label)
	if label == "" {
		label = "bleep"
	}
	if utf8.RuneCountInString(label) > 80 {
		return "", fmt.Errorf("censor mark label is too long")
	}
	if op.StartUS < 0 || op.EndUS <= op.StartUS {
		return "", fmt.Errorf("invalid censor mark range")
	}
	id := op.TargetID
	if id == "" {
		id = newID()
	}
	for i := range n.CensorMarks {
		if n.CensorMarks[i].ID == id {
			n.CensorMarks[i].StartUS = op.StartUS
			n.CensorMarks[i].EndUS = op.EndUS
			n.CensorMarks[i].Label = label
			return id, nil
		}
	}
	n.CensorMarks = append(n.CensorMarks, CensorMark{ID: id, StartUS: op.StartUS, EndUS: op.EndUS, Label: label})
	return id, nil
}

func applyDeleteCensorMark(n *Document, op Operation) (string, error) {
	if op.TargetID == "" {
		return "", fmt.Errorf("censor mark missing")
	}
	for i := range n.CensorMarks {
		if n.CensorMarks[i].ID != op.TargetID {
			continue
		}
		n.CensorMarks = append(n.CensorMarks[:i], n.CensorMarks[i+1:]...)
		return op.TargetID, nil
	}
	return "", fmt.Errorf("censor mark missing")
}

// divideSegmentAudio splits a saved sound range at splitSource.
// A piece whose sound misses the cut, or whose remaining sound matches its picture, locks to the picture.
func divideSegmentAudio(left, right *Segment, audioIn, audioOut, splitSource int64, wasSplit bool) {
	if !wasSplit {
		lockAudio(left)
		lockAudio(right)
		return
	}
	switch {
	case audioOut <= splitSource:
		setSegmentAudio(left, audioIn, audioOut)
		lockAudio(right)
	case audioIn >= splitSource:
		lockAudio(left)
		setSegmentAudio(right, audioIn, audioOut)
	default:
		setSegmentAudio(left, audioIn, splitSource)
		setSegmentAudio(right, splitSource, audioOut)
	}
}

func setSegmentAudio(s *Segment, in, out int64) {
	s.AudioSplit = true
	s.AudioInUS = in
	s.AudioOutUS = out
	clearAudioSplitIfLocked(s)
}

func ensureSplit(s *Segment) {
	if s.AudioSplit {
		return
	}
	s.AudioSplit = true
	s.AudioInUS = s.SourceInUS
	s.AudioOutUS = s.SourceInUS + s.DurationUS
}

func lockAudio(s *Segment) {
	s.AudioSplit = false
	s.AudioInUS = 0
	s.AudioOutUS = 0
}

func clearAudioSplitIfLocked(s *Segment) {
	if s.AudioSplit && s.AudioInUS == s.SourceInUS && s.AudioOutUS == s.SourceInUS+s.DurationUS {
		lockAudio(s)
	}
}

func requireMedia(s *Segment) error {
	if s == nil {
		return fmt.Errorf("segment missing")
	}
	if s.Type == "title" || s.Type == "gap" {
		return fmt.Errorf("only supported for media segments")
	}
	return nil
}

func segmentPtr(segs []Segment, id string) *Segment {
	for i := range segs {
		if segs[i].ID == id {
			return &segs[i]
		}
	}
	return nil
}

func segmentsByTime(segs []Segment) []*Segment {
	idx := make([]int, len(segs))
	for i := range segs {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return segs[idx[a]].StartUS < segs[idx[b]].StartUS })
	out := make([]*Segment, len(idx))
	for i, j := range idx {
		out[i] = &segs[j]
	}
	return out
}

func hardCutNext(segs []Segment, id string) (*Segment, *Segment, error) {
	ordered := segmentsByTime(segs)
	pos := -1
	for i, s := range ordered {
		if s.ID == id {
			pos = i
			break
		}
	}
	if pos < 0 {
		return nil, nil, fmt.Errorf("segment missing")
	}
	if pos+1 >= len(ordered) {
		return nil, nil, fmt.Errorf("split edit needs a following clip")
	}
	left, right := ordered[pos], ordered[pos+1]
	if right.Transition != nil {
		return nil, nil, fmt.Errorf("split edit cannot cross a picture fade")
	}
	if right.StartUS != left.StartUS+left.DurationUS {
		return nil, nil, fmt.Errorf("split edit needs a hard cut with no gap")
	}
	return left, right, nil
}

func hardCutNeighbors(segs []Segment, id string) (*Segment, *Segment, *Segment, error) {
	ordered := segmentsByTime(segs)
	pos := -1
	for i, s := range ordered {
		if s.ID == id {
			pos = i
			break
		}
	}
	if pos < 0 {
		return nil, nil, nil, fmt.Errorf("segment missing")
	}
	if pos == 0 || pos+1 >= len(ordered) {
		return nil, nil, nil, fmt.Errorf("slide needs a clip on both sides")
	}
	prev, cur, next := ordered[pos-1], ordered[pos], ordered[pos+1]
	if cur.Transition != nil || next.Transition != nil {
		return nil, nil, nil, fmt.Errorf("slide cannot cross a picture fade")
	}
	if cur.StartUS != prev.StartUS+prev.DurationUS || next.StartUS != cur.StartUS+cur.DurationUS {
		return nil, nil, nil, fmt.Errorf("slide needs hard cuts with no gaps")
	}
	return prev, cur, next, nil
}
