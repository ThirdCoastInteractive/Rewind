package stitch

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// ExtensionRange identifies a particular occurrence, even for repeated source.
type ExtensionRange struct {
	SegmentID string `json:"segment_id"`
	VideoID   string `json:"video_id"`
	In        int64  `json:"source_in_us"`
	Out       int64  `json:"source_out_us"`
	Added     int64  `json:"added_us"`
}
type ExtensionPlan struct {
	Hash     string           `json:"preview_hash"`
	Before   int64            `json:"before_us"`
	After    int64            `json:"after_us"`
	Changes  []ExtensionRange `json:"changes"`
	Moved    map[string]int   `json:"moved"`
	Warnings []string         `json:"warnings"`
	Proposed Document         `json:"proposed"`
	Chapters []YouTubeChapter `json:"chapters"`
	changed  []string
}

type sourceShift struct{ at, by int64 }

// PlanExtension is pure. Timeline positions move at the insertion boundaries,
// but attached captions follow their own occurrence across a dissolve.
func PlanExtension(s Snapshot, ranges []ExtensionRange) (ExtensionPlan, error) {
	v := ExtensionPlan{Proposed: clone(s.Document), Chapters: clone(s.Chapters), Warnings: []string{}, Moved: map[string]int{"chapters": 0, "captions": 0, "overlays": 0, "censor_marks": 0}}
	old, e := ProjectTimeline(s.Document, nil)
	if e != nil {
		return v, e
	}
	v.Before = old.DurationUS
	if len(ranges) == 0 || len(ranges) > 100 {
		return v, errors.New("provide 1–100 occurrences to extend")
	}
	pending := map[string]ExtensionRange{}
	for _, c := range ranges {
		if _, ok := pending[c.SegmentID]; ok || c.SegmentID == "" || c.VideoID == "" || c.In < 0 || c.In >= c.Out || c.Out > maxDocumentUS {
			return v, errors.New("each range needs a unique segment ID and valid source bounds")
		}
		pending[c.SegmentID] = c
	}
	d := &v.Proposed
	idx := map[string]int{}
	for i, x := range d.Segments {
		idx[x.ID] = i
	}
	offsets := map[string]int64{}
	shifts := []sourceShift{}
	var delta int64
	ordered := OrderedSegments(s.Document)
	for i, x := range ordered {
		y := &d.Segments[idx[x.ID]]
		y.StartUS += delta
		offsets[x.ID] = delta
		if delta != 0 {
			v.changed = append(v.changed, x.ID)
		}
		c, ok := pending[x.ID]
		if !ok {
			continue
		}
		delete(pending, x.ID)
		rate := x.sourceRate()
		if rate == 0 {
			rate = 1
		}
		out := x.SourceInUS + int64(math.Round(float64(x.DurationUS)*rate))
		if c.VideoID != x.VideoID || (x.Type != "clip" && x.Type != "video") || c.In > x.SourceInUS || c.Out < out {
			return v, fmt.Errorf("new range must contain the original recording interval for %s", x.ID)
		}
		pre := int64(math.Round(float64(x.SourceInUS-c.In) / rate))
		post := int64(math.Round(float64(c.Out-out) / rate))
		if pre+post <= 0 {
			return v, errors.New("the proposed range does not extend the timeline")
		}
		if delta == 0 {
			v.changed = append(v.changed, x.ID)
		}
		y.SourceInUS = c.In
		y.DurationUS += pre + post
		if x.Type == "clip" {
			y.Type = "video"
			y.ClipID = ""
			y.Legacy = nil
			v.Warnings = append(v.Warnings, "Extended clip "+x.ID+" now references its original recording.")
		}
		if len(y.Shots) > 0 && y.ClipStartUS == 0 {
			for k := range y.Shots {
				shift := float64(x.SourceInUS-c.In) / 1e6
				y.Shots[k].Start += shift
				y.Shots[k].End += shift
			}
		}
		if y.Layout != nil {
			for k := range y.Layout.Keyframes {
				y.Layout.Keyframes[k].At += float64(pre) / 1e6
			}
		}
		if y.AudioSplit {
			v.Warnings = append(v.Warnings, "Split audio keeps its original source bounds on "+x.ID+". Inspect the new edge.")
		}
		if pre > 0 {
			shifts = append(shifts, sourceShift{x.StartUS, pre})
		}
		edge := x.StartUS + x.DurationUS
		if i+1 < len(ordered) && ordered[i+1].StartUS < edge {
			edge = ordered[i+1].StartUS
			v.Warnings = append(v.Warnings, "The outgoing transition moves with the next segment. Check marks in the overlap.")
		}
		if post > 0 {
			shifts = append(shifts, sourceShift{edge, post})
		}
		offsets[x.ID] += pre
		delta += pre + post
		c.Added = pre + post
		v.Changes = append(v.Changes, c)
	}
	if len(pending) > 0 {
		return v, errors.New("the requested segment no longer exists")
	}
	sort.SliceStable(shifts, func(i, j int) bool { return shifts[i].at < shifts[j].at })
	for i := 1; i < len(shifts); i++ {
		shifts[i].by += shifts[i-1].by
	}
	offset := func(t int64) int64 {
		i := sort.Search(len(shifts), func(i int) bool { return shifts[i].at > t })
		if i == 0 {
			return 0
		}
		return shifts[i-1].by
	}
	move := func(kind, id string, a, b *int64) {
		left, right := offset(*a), offset(*b-1)
		if left == 0 && right == 0 {
			return
		}
		*a += left
		*b += right
		v.Moved[kind]++
		v.changed = append(v.changed, id)
		if left != right {
			v.Warnings = append(v.Warnings, id+" crosses an inserted range. Inspect its adjusted duration.")
		}
	}
	for i := range d.Captions {
		a := &d.Captions[i]
		n, ok := offsets[a.SegmentID]
		if !ok {
			n = offset(a.StartUS)
		}
		if n == 0 {
			continue
		}
		a.StartUS += n
		a.EndUS += n
		for j := range a.Words {
			a.Words[j].StartUS += n
			a.Words[j].EndUS += n
		}
		v.Moved["captions"]++
		v.changed = append(v.changed, a.ID)
	}
	for i := range d.Overlays {
		a := &d.Overlays[i]
		move("overlays", a.ID, &a.StartUS, &a.EndUS)
		for j := range a.Keyframes {
			a.Keyframes[j].AtUS += offset(a.Keyframes[j].AtUS)
		}
	}
	for i := range d.CensorMarks {
		a := &d.CensorMarks[i]
		move("censor_marks", a.ID, &a.StartUS, &a.EndUS)
	}
	for i := range d.Effects {
		a := &d.Effects[i]
		move("effects", a.ID, &a.StartUS, &a.EndUS)
	}
	for i := range d.AudioMarkers {
		a := &d.AudioMarkers[i]
		if a.EndUS != 0 {
			move("audio_markers", a.ID, &a.TimeUS, &a.EndUS)
		} else if n := offset(a.TimeUS); n != 0 {
			a.TimeUS += n
			v.Moved["audio_markers"]++
			v.changed = append(v.changed, a.ID)
		}
	}
	for i := range d.Tracks {
		for j := range d.Tracks[i].Clips {
			a := &d.Tracks[i].Clips[j]
			n := offset(a.StartUS)
			if offset(a.StartUS+a.DurationUS-1) != n {
				v.Warnings = append(v.Warnings, "Track clip "+a.ID+" keeps its duration across an insertion. Review synchronization.")
			}
			if n != 0 {
				a.StartUS += n
				v.Moved["track_clips"]++
				v.changed = append(v.changed, a.ID)
			}
		}
	}
	for i := range v.Chapters {
		a := &v.Chapters[i]
		if a.StartSeconds == 0 {
			continue
		}
		if n := offset(int64(math.Round(a.StartSeconds * 1e6))); n > 0 {
			a.StartSeconds += float64(n) / 1e6
			v.Moved["chapters"]++
		}
	}
	tl, e := ProjectTimeline(*d, nil)
	if e != nil {
		return v, e
	}
	v.After = tl.DurationUS
	if len(d.Captions) > 0 {
		v.Warnings = append(v.Warnings, "Existing captions follow the source. Caption new speech in the restored ranges.")
	}
	b, e := json.Marshal([]any{s.ID, s.Revision, s.Chapters, v})
	if e != nil {
		return v, e
	}
	v.Hash = fmt.Sprintf("%x", sha256.Sum256(b))
	return v, nil
}

type extensionCommit struct {
	tx     pgx.Tx
	ranges []ExtensionRange
	hash   string
}
type extensionHistory struct {
	Type    string           `json:"type"`
	Changes []ExtensionRange `json:"changes"`
	Before  []YouTubeChapter `json:"chapters_before"`
	After   []YouTubeChapter `json:"chapters_after"`
}

func (s *Store) CommitExtension(ctx context.Context, tx pgx.Tx, user, project pgtype.UUID, expected int64, key string, actor Actor, ranges []ExtensionRange, previewHash string) (Result, error) {
	if plugin.LiveIngest() != nil || previewHash == "" {
		return Result{}, errors.New("preview the extension before applying it")
	}
	owner, e := s.ResolveOwner(ctx, user, project)
	if e != nil {
		return Result{}, e
	}
	args, e := json.Marshal(ranges)
	if e != nil {
		return Result{}, e
	}
	return s.commit(ctx, owner, project, expected, key, actor, "Extend source ranges", "edit", []Operation{{Type: "extend_source", TargetID: previewHash, Title: string(args)}}, nil, extensionCommit{tx, ranges, previewHash})
}

// CommitPackagingTitle writes the live title under the outer artwork transaction.
func (s *Store) CommitPackagingTitle(ctx context.Context, tx pgx.Tx, user, project pgtype.UUID, expected int64, key string, actor Actor, title string) (Result, error) {
	if tx == nil || plugin.LiveIngest() != nil {
		return Result{}, ErrNotFound
	}
	owner, e := s.ResolveOwner(ctx, user, project)
	if e != nil {
		return Result{}, e
	}
	return s.commit(ctx, owner, project, expected, key, actor, "Select title and cover", "edit", []Operation{{Type: "set_title", Title: title}}, nil, extensionCommit{tx: tx})
}

func writeChapters(ctx context.Context, q *db.Queries, p pgtype.UUID, chapters []YouTubeChapter) error {
	if chapters == nil {
		chapters = []YouTubeChapter{}
	}
	raw, e := json.Marshal(chapters)
	if e != nil {
		return e
	}
	return q.WriteExtendedChapters(ctx, &db.WriteExtendedChaptersParams{ID: p, Chapters: raw})
}
func moveChapterHistory(ctx context.Context, q *db.Queries, s Snapshot, target pgtype.UUID, redo bool) error {
	if plugin.LiveIngest() != nil {
		return nil
	}
	raw, e := q.EditorialEditOps(ctx, &db.EditorialEditOpsParams{ID: target, ProjectID: s.ID})
	if e != nil {
		return e
	}
	var ops []extensionHistory
	if json.Unmarshal(raw, &ops) != nil || len(ops) != 1 || ops[0].Type != "extend_source" {
		return nil
	}
	want, next := ops[0].After, ops[0].Before
	if redo {
		want, next = next, want
	}
	if slices.Equal(want, next) {
		return nil
	}
	if !slices.Equal(s.Chapters, want) {
		return errors.New("chapters changed since the extension, restore their timestamps before moving history")
	}
	return writeChapters(ctx, q, s.ID, next)
}
