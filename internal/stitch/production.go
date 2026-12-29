package stitch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// CreateProduction initializes a canonical timeline, including its image assets,
// in one database transaction. The caller derives project from the source recipe.
// A retry reopens the current timeline and never replaces subsequent hand edits.
func (s *Store) CreateProduction(ctx context.Context, owner, project pgtype.UUID, actor Actor, doc Document, images map[string][]byte, exportsDir string) (Snapshot, error) {
	var empty Snapshot
	if !owner.Valid || !project.Valid || actor.Kind == "" || actor.ID == "" {
		return empty, fmt.Errorf("project, owner and actor required")
	}
	if err := Validate(doc); err != nil {
		return empty, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(ctx)
	if err = markBot(ctx, tx, actor.Kind); err != nil {
		return empty, err
	}
	agent := "manual"
	if botKind(actor.Kind) {
		agent = actor.Name
		if agent == "" {
			agent = "agent"
		}
	}
	q := db.New(tx)
	n, err := q.CreateStitchProjectWithID(ctx, &db.CreateStitchProjectWithIDParams{ID: project, CreatedBy: owner, Title: doc.Title, CreatedByAgent: agent})
	if err != nil {
		return empty, err
	}
	if n == 0 {
		snap, _, _, err := s.snapshot(ctx, tx, owner, project, false)
		if err != nil {
			return empty, err
		}
		snap.Document, err = validateSources(ctx, tx, owner, snap.Document)
		return snap, err
	}
	for _, segment := range doc.Segments {
		if len(segment.Legacy) > 0 {
			return empty, fmt.Errorf("legacy metadata is not supported on new productions")
		}
	}
	doc, err = validateSourcesWithExistingExports(ctx, tx, owner, doc, nil)
	if err != nil {
		return empty, err
	}
	// Apply the source workspace, duration and discard checks to extra lanes too.
	checked := doc
	checked.Segments = append([]Segment(nil), doc.Segments...)
	for _, track := range doc.Tracks {
		for _, c := range track.Clips {
			seg := Segment{ID: c.ID, Type: "video", VideoID: c.VideoID, SourceInUS: c.SourceInUS, DurationUS: c.DurationUS}
			if _, err = validateSources(ctx, tx, owner, Document{Width: doc.Width, Height: doc.Height, FPS: doc.FPS, Segments: []Segment{seg}}); err != nil {
				return empty, fmt.Errorf("track %s: %w", track.Name, err)
			}
			checked.Segments = append(checked.Segments, seg)
		}
	}
	if err = s.checkDiscardedChanges(ctx, tx, owner, Document{}, checked, nil); err != nil {
		return empty, err
	}
	if err = initializeShowCensor(ctx, q, &doc); err != nil {
		return empty, err
	}
	mapped := make(map[string]string)
	doc.Overlays = append([]Overlay(nil), doc.Overlays...)
	for i := range doc.Overlays {
		o := &doc.Overlays[i]
		if o.Kind != "image" && o.AssetID == "" {
			continue
		}
		if mapped[o.AssetID] == "" {
			data, ok := images[o.AssetID]
			if !ok || exportsDir == "" {
				return empty, fmt.Errorf("missing image %s", o.AssetID)
			}
			a, e := addAssetTx(ctx, tx, owner, project, bytes.NewReader(data), exportsDir)
			if e != nil {
				return empty, e
			}
			mapped[o.AssetID] = a.ID.String()
		}
		o.AssetID = mapped[o.AssetID]
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return empty, err
	}
	err = q.CompilationInitializeFromLegacy2(ctx, &db.CompilationInitializeFromLegacy2Params{ID: project, CreatedBy: owner, Title: doc.Title, Format: doc.Settings.Format, Quality: doc.Settings.Quality, Segments: []byte("[]"), GlobalFilters: []byte("[]"), Document: raw})
	if err != nil {
		return empty, err
	}
	if err = RefuseSameWork(ctx, tx, project, Document{}, doc, actor); err != nil {
		return empty, err
	}
	if err = tx.Commit(ctx); err != nil {
		return empty, err
	}
	NoteProjectChange(ctx, s.db, project, true)
	return Snapshot{ID: project, Document: doc, Enabled: true}, nil
}

// PlaceShotSound gives generated sound its own editable clip. Transitions
// overlap, so neighboring shots may need a second lane.
func PlaceShotSound(d *Document, seg Segment) (string, error) {
	id := "sound~" + seg.ID
	if c := findTrackClip(d, id); c != nil {
		c.VideoID = seg.VideoID
		c.SourceInUS = seg.SourceInUS + c.StartUS - seg.StartUS
		if c.SourceInUS < 0 {
			return "", fmt.Errorf("sound starts before the replacement source")
		}
		return findTrackClipOwner(d, id).ID, nil
	}
	for n := 1; n <= maxTracks; n++ {
		lane := fmt.Sprintf("story~sound%d", n)
		t := findTrack(d, lane)
		if t == nil {
			d.Tracks = append(d.Tracks, Track{ID: lane, Kind: TrackAudio, Name: fmt.Sprintf("Shot sound %d", n)})
			t = &d.Tracks[len(d.Tracks)-1]
		}
		if t.Kind != TrackAudio {
			continue
		}
		free := true
		for _, other := range t.Clips {
			if other.StartUS < seg.StartUS+seg.DurationUS && other.StartUS+other.DurationUS > seg.StartUS {
				free = false
				break
			}
		}
		if !free {
			continue
		}
		t.Clips = append(t.Clips, TrackClip{ID: id, VideoID: seg.VideoID, StartUS: seg.StartUS, SourceInUS: seg.SourceInUS, DurationUS: seg.DurationUS})
		return lane, nil
	}
	return "", fmt.Errorf("no room for another shot sound lane")
}

func conformShot(d *Document, op Operation, changed map[string]bool) error {
	seg := findSOn(d, op.TargetID)
	if seg == nil || op.Segment == nil || op.Segment.VideoID == "" || op.Segment.SourceInUS < 0 {
		return fmt.Errorf("conform_shot needs a target, segment.video_id and nonnegative source_in_us")
	}
	found := false
	for _, marker := range d.AudioMarkers {
		if marker.ID == "shot~"+seg.ID && marker.Kind == MarkerSection {
			found = true
			break
		}
	}
	if !found || (seg.Type != "gap" && seg.Type != "video") || seg.ClipID != "" || seg.ExportJobID != "" || seg.AudioSplit || len(seg.Legacy) != 0 || seg.Speed != 0 && seg.Speed != 1 {
		return fmt.Errorf("conform_shot requires an unretimed storyboard shot without split sound")
	}
	for i := len(d.Overlays) - 1; i >= 0; i-- {
		o := d.Overlays[i]
		if o.ID != "in~"+seg.ID && o.ID != "out~"+seg.ID {
			continue
		}
		if o.Locked || o.Kind != "image" {
			return fmt.Errorf("guide frame %s was locked or repurposed", o.ID)
		}
		d.Overlays = append(d.Overlays[:i], d.Overlays[i+1:]...)
		changed[o.ID] = true
	}
	if op.Kind != "" && op.Kind != "separate_audio" {
		return fmt.Errorf("conform_shot kind must be empty or separate_audio")
	}
	seg.Type = "video"
	seg.VideoID = op.Segment.VideoID
	seg.SourceInUS = op.Segment.SourceInUS
	changed[seg.ID] = true
	// Preserve a hand-edited sound lane, including automation, solo and mute.
	// Keep native sound attached unless the new take needs its own clip.
	existing := findTrackClip(d, "sound~"+seg.ID)
	if existing == nil && op.Kind == "" {
		return nil
	}
	lane, err := PlaceShotSound(d, *seg)
	if err != nil {
		return err
	}
	changed[lane] = true
	changed["sound~"+seg.ID] = true
	if existing == nil {
		findTrackClip(d, "sound~"+seg.ID).GainDB = seg.GainDB
		seg.GainDB = -60
	}
	return nil
}
