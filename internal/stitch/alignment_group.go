package stitch

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/alignment"
)

type captionGroupAligner interface {
	Align(context.Context, alignment.Request) (alignment.Result, error)
}
type captionAlignmentGroup struct {
	Revision       int64     `json:"revision"`
	AllowExpansion bool      `json:"allow_expansion,omitempty"`
	Segment        Segment   `json:"segment"`
	Captions       []Caption `json:"captions"`
	SourceWords    []Word    `json:"source_words"`
}

var captionAlignmentTokens = regexp.MustCompile(`[\pL\pN']+`)

func prepareCaptionAlignmentGroup(doc Document, claim AlignmentClaim) (*captionAlignmentGroup, string, error) {
	var target *Caption
	for i := range doc.Captions {
		if doc.Captions[i].ID == claim.CaptionID {
			target = &doc.Captions[i]
			break
		}
	}
	if target == nil {
		return nil, "", fmt.Errorf("caption missing")
	}
	var segment *Segment
	for i := range doc.Segments {
		if doc.Segments[i].ID == target.SegmentID {
			segment = &doc.Segments[i]
			break
		}
	}
	if segment == nil || segment.VideoID != claim.SourceVideoID {
		return nil, "", fmt.Errorf("alignment source segment missing")
	}
	// The client reserves up to 2.5 seconds on each side for automatic retry.
	if segment.DurationUS > 115_000_000 {
		return nil, "", nil
	}
	g := &captionAlignmentGroup{Segment: *segment}
	for _, c := range doc.Captions {
		if c.SegmentID == segment.ID && c.Language == target.Language {
			if c.SourceVideoID != segment.VideoID || c.StartUS < segment.StartUS || c.EndUS > segment.StartUS+segment.DurationUS {
				return nil, "", fmt.Errorf("caption group source mapping changed")
			}
			if len(captionAlignmentTokens.FindAllString(c.Text, -1)) == 0 {
				return nil, "", fmt.Errorf("caption group has empty spoken text")
			}
			g.Captions = append(g.Captions, c)
		}
	}
	sort.SliceStable(g.Captions, func(i, j int) bool { return g.Captions[i].StartUS < g.Captions[j].StartUS })
	text := make([]string, 0, len(g.Captions))
	for _, c := range g.Captions {
		text = append(text, strings.Join(strings.Fields(c.Text), " "))
	}
	g.AllowExpansion = captionGroupExpansionSafe(doc, *g)
	return g, strings.Join(text, " "), nil
}

func runCaptionAlignmentGroup(ctx context.Context, aligner captionGroupAligner, path string, claim AlignmentClaim, g *captionAlignmentGroup, text string) (alignmentResult, error) {
	result, err := aligner.Align(ctx, alignment.Request{AudioPath: path, Text: text, Language: claim.Language, StartUS: g.Segment.SourceInUS, EndUS: g.Segment.SourceInUS + g.Segment.DurationUS})
	if err != nil {
		return alignmentResult{}, err
	}
	for _, w := range result.Words {
		g.SourceWords = append(g.SourceWords, Word{Text: w.Text, StartUS: w.StartUS, EndUS: w.EndUS})
	}
	if _, err = partitionCaptionAlignmentGroup(*g); err != nil {
		return alignmentResult{}, err
	}
	return alignmentResult{State: "valid", Group: g}, nil
}

func partitionCaptionAlignmentGroup(g captionAlignmentGroup) ([]Caption, error) {
	segment, err := captionGroupVerifiedSegment(g)
	if err != nil {
		return nil, err
	}
	doc := Document{Segments: []Segment{segment}}
	caps := make([]Caption, 0, len(g.Captions))
	offset := 0
	prev := segment.SourceInUS
	for _, before := range g.Captions {
		tokens := captionAlignmentTokens.FindAllString(strings.ToLower(before.Text), -1)
		if len(tokens) == 0 || offset+len(tokens) > len(g.SourceWords) {
			return nil, fmt.Errorf("caption group word count mismatch")
		}
		words := g.SourceWords[offset : offset+len(tokens)]
		for i, w := range words {
			actual := captionAlignmentTokens.FindAllString(strings.ToLower(w.Text), -1)
			if len(actual) != 1 || actual[0] != tokens[i] {
				return nil, fmt.Errorf("caption group token mismatch at caption %s token %d: expected %q got %q", before.ID, i, tokens[i], w.Text)
			}
			if w.EndUS <= w.StartUS {
				return nil, fmt.Errorf("caption group non-positive word span at token %d", offset+i)
			}
			if w.StartUS < prev {
				if offset+i == 0 {
					return nil, fmt.Errorf("caption group first verified word starts %d microseconds before source segment", prev-w.StartUS)
				}
				return nil, fmt.Errorf("caption group overlapping verified words at token %d", offset+i)
			}
			prev = w.EndUS
		}
		aligned, err := captionFromSegmentWords(doc, before, words, false)
		if err != nil {
			return nil, err
		}
		caps = append(caps, aligned)
		offset += len(tokens)
	}
	if offset != len(g.SourceWords) {
		return nil, fmt.Errorf("caption group has extra words")
	}
	return caps, nil
}

func (s *Store) applyCaptionAlignmentGroup(ctx context.Context, owner, project pgtype.UUID, snap Snapshot, claim AlignmentClaim, g captionAlignmentGroup) (Result, error) {
	if err := validateCaptionAlignmentGroup(snap.Document, g); err != nil {
		return Result{}, err
	}
	caps, err := partitionCaptionAlignmentGroup(g)
	if err != nil {
		return Result{}, err
	}
	expanded, err := captionGroupVerifiedSegment(g)
	if err != nil {
		return Result{}, err
	}
	ops := make([]Operation, 0, 2*len(caps)+2)
	if expanded.SourceInUS != g.Segment.SourceInUS || expanded.DurationUS != g.Segment.DurationUS {
		if !captionGroupExpansionSafe(snap.Document, g) {
			return Result{}, fmt.Errorf("caption group expansion unsupported after document change")
		}
		head := g.Segment.SourceInUS - expanded.SourceInUS
		if head > 0 {
			ops = append(ops, Operation{Type: "move_segment", TargetID: g.Segment.ID, DeltaUS: head})
		}
		ops = append(ops, Operation{Type: "trim_segment", TargetID: g.Segment.ID, StartUS: -head, EndUS: expanded.DurationUS - head})
	}
	for i := range caps {
		c := caps[i]
		ops = append(ops, Operation{Type: "upsert_caption", Caption: &c}, Operation{Type: "upsert_caption", Caption: &c})
	}
	result, err := s.Commit(ctx, owner, project, snap.Revision, "alignment:"+claim.ID.String(), Actor{Kind: "alignment", ID: claim.ID.String()}, "Align complete caption passage", ops)
	if err != nil {
		return Result{}, err
	}
	if err = s.completeCaptionAlignmentGroup(ctx, project, g); err != nil {
		return Result{}, err
	}
	return result, nil
}

func (s *Store) completeCaptionAlignmentGroup(ctx context.Context, project pgtype.UUID, g captionAlignmentGroup) error {
	if _, err := partitionCaptionAlignmentGroup(g); err != nil {
		return err
	}
	offset := 0
	for _, before := range g.Captions {
		count := len(captionAlignmentTokens.FindAllString(before.Text, -1))
		raw, err := json.Marshal(alignmentResult{State: "valid", SourceWords: g.SourceWords[offset : offset+count]})
		if err != nil {
			return err
		}
		// Each immutable sibling request receives its own verified token slice.
		if err = sqlcQueries(s.db).AlignmentGroupCompleteCaptionAlignmentGroupArgs(ctx, project, before.ID, before.AlignmentKey, raw); err != nil {
			return err
		}
		offset += count
	}
	return nil
}

// Expansion is only safe when the complete isolated cut is represented by this
// passage. Timed shots, transitions, overlays and other tracks require editing.
func captionGroupExpansionSafe(doc Document, g captionAlignmentGroup) bool {
	if len(g.Captions) == 0 || (g.Segment.Layout != nil && len(g.Segment.Layout.Keyframes) > 0) || len(doc.Segments) != 1 || len(doc.Overlays) != 0 || len(doc.Captions) != len(g.Captions) || g.Segment.Type != "video" || g.Segment.Transition != nil || len(g.Segment.Shots) != 0 || g.Segment.ClipID != "" || g.Segment.ExportJobID != "" {
		return false
	}
	for _, c := range doc.Captions {
		if c.SegmentID != g.Segment.ID || c.Language != g.Captions[0].Language {
			return false
		}
	}
	return true
}

func captionGroupVerifiedSegment(g captionAlignmentGroup) (Segment, error) {
	s := g.Segment
	if len(g.SourceWords) == 0 {
		return s, fmt.Errorf("caption group has no verified words")
	}
	first, last := g.SourceWords[0].StartUS, g.SourceWords[len(g.SourceWords)-1].EndUS
	head, tail := s.SourceInUS-first, last-(s.SourceInUS+s.DurationUS)
	if head < 0 {
		head = 0
	}
	if tail < 0 {
		tail = 0
	}
	if head == 0 && tail == 0 {
		return s, nil
	}
	if !g.AllowExpansion || head > 2_500_000 || tail > 2_500_000 || first < 0 {
		return s, fmt.Errorf("caption group verified words require unsupported source expansion")
	}
	s.SourceInUS -= head
	s.DurationUS += head + tail
	return s, nil
}

func validateCaptionAlignmentGroup(doc Document, g captionAlignmentGroup) error {
	var segment *Segment
	for i := range doc.Segments {
		if doc.Segments[i].ID == g.Segment.ID {
			segment = &doc.Segments[i]
			break
		}
	}
	if segment == nil || !reflect.DeepEqual(*segment, g.Segment) {
		return fmt.Errorf("stale alignment result: segment changed")
	}
	current := map[string]Caption{}
	for _, c := range doc.Captions {
		if c.SegmentID == g.Segment.ID && len(g.Captions) > 0 && c.Language == g.Captions[0].Language {
			current[c.ID] = c
		}
	}
	if len(current) != len(g.Captions) {
		return fmt.Errorf("stale alignment result: caption group changed")
	}
	for _, before := range g.Captions {
		if !reflect.DeepEqual(current[before.ID], before) {
			return fmt.Errorf("stale alignment result: grouped caption changed")
		}
	}

	return nil
}

// Persist one passage failure for unchanged sibling requests. Lock the project
// while checking provenance so edits cannot race the terminal job updates.
func (s *Store) failCaptionAlignmentGroup(ctx context.Context, owner, project pgtype.UUID, g captionAlignmentGroup, failure string) (Result, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	snap, _, _, err := s.snapshot(ctx, tx, owner, project, true)
	if err != nil {
		return Result{}, err
	}
	if snap.Revision != g.Revision {
		return Result{}, fmt.Errorf("stale alignment result: group request revision changed")
	}
	if err = validateCaptionAlignmentGroup(snap.Document, g); err != nil {
		return Result{}, err
	}
	raw, err := json.Marshal(alignmentResult{State: "error", Error: failure})
	if err != nil {
		return Result{}, err
	}
	for _, before := range g.Captions {
		if before.AlignmentKey == "" {
			continue
		}
		if err = sqlcQueries(tx).AlignmentGroupFailCaptionAlignmentGroupArgs(ctx, project, before.ID, before.AlignmentKey, raw, failure); err != nil {
			return Result{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	return Result{Snapshot: snap}, nil
}
