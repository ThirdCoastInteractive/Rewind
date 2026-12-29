//go:build integration

package integration

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/creative"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestCreativeStoryboardStitch(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	dir := t.TempDir()
	t.Setenv("EXPORTS_DIR", dir)
	dbc, ctx := creatorTestDB(t)
	uid := insertCreatorTestUser(t, dbc)
	_, channels := creatorFixture(t, dbc, "production", 1)
	vid := insertCreatorTestVideo(t, dbc, uid, channels[0], "Producer", 20, 1000)
	s := creative.Service{DB: dbc, UserID: uid, TenantID: db.OSSTenant(), Actor: stitch.Actor{Kind: "user", ID: uid.String()}}
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 24, 24))); err != nil {
		t.Fatal(err)
	}
	key, err := s.SaveBlob(ctx, img.Bytes(), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	board := creative.Item{ID: "film", Name: "Film", Kind: "storyboard", Status: "draft", Data: map[string]any{"shot_ids": []string{"intro", "close"}}}
	p, err := s.Apply(ctx, "", creative.Change{Name: "Preproduction", OperationKey: "new", Put: []creative.Item{
		board,
		{ID: "still", Kind: "media", Status: "approved", Name: "Frame", Data: map[string]any{"mime": "image/png", "blob": key}},
		{ID: "score", Kind: "media", Status: "approved", Name: "Score", Data: map[string]any{"video_id": vid.String()}},
		{ID: "end", Kind: "end_card", Status: "approved", Name: "Credits", Data: map[string]any{"video": []float64{0, 0, .4, .4}, "subscribe": []float64{.6, 0, .3, .3}, "heading": []float64{0, .5, .6, .3}, "title": "Credits", "image_id": "still", "music_id": "score"}},
		{ID: "intro", Kind: "shot", Name: "Opening", Status: "approved", Data: map[string]any{"start_frame_id": "still", "dialogue": "Opening", "duration_us": 2000000}},
		{ID: "close", Kind: "shot", Name: "End card", Status: "approved", Data: map[string]any{"end_card_id": "end", "duration_us": 3000000}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"board_id": "film", "expected_revision": 1}
	if _, err = s.Run(ctx, p.ID, "story_stitch", args, true); err == nil {
		t.Fatal("unapproved board accepted")
	}
	board.Status = "approved"
	p, err = s.Apply(ctx, p.ID, creative.Change{ExpectedRevision: p.Revision, OperationKey: "approve", Put: []creative.Item{board}})
	if err != nil {
		t.Fatal(err)
	}
	args["expected_revision"] = p.Revision
	if _, err = s.Run(ctx, p.ID, "story_stitch", args, false); err == nil {
		t.Fatal("read-only session created a project")
	}
	other := s
	other.UserID = insertCreatorTestUser(t, dbc)
	if _, err = other.Run(ctx, p.ID, "story_stitch", args, true); !errors.Is(err, creative.ErrMissing) {
		t.Fatal(err)
	}
	output, err := s.Run(ctx, p.ID, "story_stitch", args, true)
	if err != nil {
		t.Fatal(err)
	}
	var project pgtype.UUID
	if err = project.Scan(output.Value.(map[string]any)["stitch_id"]); err != nil {
		t.Fatal(err)
	}
	store := stitch.NewStore(dbc)
	snap, err := store.ReadSnapshot(ctx, uid, project)
	if err != nil {
		t.Fatal(err)
	}
	d := snap.Document
	if snap.Revision != 0 || len(d.Overlays) != 3 || d.Overlays[0].AssetID != d.Overlays[1].AssetID || d.Overlays[2].Text != "Credits" || len(d.Tracks) != 1 || len(d.Captions) != 1 || len(d.AudioMarkers) != 2 || stitch.DocumentEndUS(d) != 5000000 {
		t.Fatalf("bad animatic %+v", snap)
	}
	var imageID pgtype.UUID
	if err = imageID.Scan(d.Overlays[0].AssetID); err != nil {
		t.Fatal(err)
	}
	asset, err := store.GetAsset(ctx, uid, project, imageID)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(dir, asset.Path)
	if err != nil || !filepath.IsLocal(rel) {
		t.Fatal("asset outside test exports", asset.Path)
	}
	if _, err = os.Stat(asset.Path); err != nil {
		t.Fatal(err)
	}
	if _, err = store.GetAsset(ctx, other.UserID, project, imageID); err == nil {
		t.Fatal("asset disclosed")
	}
	replace := map[string]any{"stitch_id": project.String(), "stitch_revision": 0, "segment_id": "intro", "video_id": vid.String(), "source_in_us": 1000000, "separate_audio": true}
	if _, err = s.Run(ctx, p.ID, "story_replace", replace, true); err != nil {
		t.Fatal(err)
	}
	if rev, err := store.ProjectRevision(ctx, uid, project); err != nil || rev != 0 {
		t.Fatal(rev, err)
	}
	replace["commit"] = true
	replace["operation_key"] = "take"
	for attempt := 0; attempt < 2; attempt++ {
		if _, err = s.Run(ctx, p.ID, "story_replace", replace, true); err != nil {
			t.Fatal(err)
		}
	}
	retry, err := s.Run(ctx, p.ID, "story_stitch", args, true)
	if err != nil || retry.Value.(map[string]any)["stitch_id"] != project.String() {
		t.Fatal(retry, err)
	}
	final, err := store.ReadSnapshot(ctx, uid, project)
	if err != nil {
		t.Fatal(err)
	}
	if final.Revision != 1 || len(final.Document.Overlays) != 2 || len(final.Document.Tracks) != 2 || final.Document.Segments[0].VideoID != vid.String() || final.Document.Captions[0].Text != "Opening" {
		t.Fatalf("replacement lost persisted state: %+v", final)
	}
}
