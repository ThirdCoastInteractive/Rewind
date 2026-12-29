package creative

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"thirdcoast.systems/rewind/internal/stitch"
)

func init() {
	register("story_patch", "Preview field-level edits to a board and shots. Supply board_id, expected_revision and updates:[{id,name?,data:{duration_us?,cast?,prompt?,...},status?}]. Delete a field with null. Edit board data.shot_ids to reorder. Add commit:true and operation_key to save atomically.", true, storyPatch)
}

func storyPatch(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	var in struct {
		Board    string `json:"board_id"`
		Updates  []Item `json:"updates"`
		Revision int64  `json:"expected_revision"`
		Key      string `json:"operation_key"`
		Commit   bool   `json:"commit"`
	}
	if err := storyRead(a, &in); err != nil {
		return Result{}, err
	}
	if in.Revision < 1 || len(in.Updates) < 1 || len(in.Updates) > 1000 || in.Commit && in.Key == "" {
		return Result{}, fmt.Errorf("supply expected_revision, 1–1000 updates and operation_key to commit")
	}
	if in.Revision != p.Revision {
		if !in.Commit {
			return Result{}, ErrConflict
		}
		prior, err := s.Read(ctx, p.ID, in.Revision)
		if err != nil {
			return Result{}, err
		}
		p = prior
	}
	c := Change{ExpectedRevision: in.Revision, OperationKey: in.Key, Summary: "Edit storyboard"}
	for _, update := range in.Updates {
		row := p.Items[update.ID]
		if row.Kind != "shot" && row.Kind != "storyboard" {
			return Result{}, fmt.Errorf("unknown storyboard or shot %s", update.ID)
		}
		row.Data = maps.Clone(row.Data)
		for k, v := range update.Data {
			if v == nil {
				delete(row.Data, k)
			} else {
				row.Data[k] = v
			}
		}
		if update.Name != "" {
			row.Name = update.Name
		}
		if update.Status != "" {
			row.Status = update.Status
		} else if len(update.Data) > 0 || update.Name != "" {
			row.Status = "draft"
		}
		if row.Kind == "storyboard" {
			if _, ok := update.Data["shot_ids"]; ok {
				var old, board storyBoard
				if err := storyRead(p.Items[row.ID].Data, &old); err != nil {
					return Result{}, err
				}
				if err := storyRead(row.Data, &board); err != nil {
					return Result{}, err
				}
				row.Refs = slices.DeleteFunc(slices.Clone(row.Refs), func(id string) bool { return slices.Contains(old.ShotIDs, id) })
				row.Refs = append(row.Refs, board.ShotIDs...)
			}
		}
		c.Put = append(c.Put, row)
	}
	next, err := revise(p, c, nil)
	if err != nil {
		return Result{}, err
	}
	q, err := resolveStory(next, in.Board)
	if err != nil {
		return Result{}, err
	}
	if in.Commit {
		next, err = s.Apply(ctx, p.ID, c)
		if err != nil {
			return Result{}, err
		}
	}
	return Result{Value: map[string]any{"committed": in.Commit, "resulting_revision": next.Revision, "plan": q}}, nil
}

// Validate explicit automation on the persisted board without requiring a
// soundtrack. A saved envelope can then be reused with another take.
func checkStoryEnvelope(b storyBoard) error {
	if len(b.Envelope) == 0 {
		return nil
	}
	doc := stitch.Document{FPS: 30, Width: 1920, Height: 1080, Tracks: []stitch.Track{{
		ID: "score", Kind: "audio", Clips: []stitch.TrackClip{{ID: "mix", VideoID: "source", DurationUS: 604800000000, Volume: b.Envelope}},
	}}}
	return stitch.Validate(doc)
}
