//go:build integration

package stitch

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
)

func TestDiscardGuardsNewCutsLayoutsAndMovesButAllowsTitleEdits(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err = dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	other := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true),($4,$5,$6,'fixture',true)", owner, owner.String(), owner.String()+"@test", other, other.String(), other.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,uploader,media,video_path,duration_seconds) VALUES($1,$2,$3,'discard fixture','fixture','video','/fixture.mp4',120)", video, video.String(), owner); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM users WHERE id=ANY($1::uuid[])", []pgtype.UUID{owner, other})
	store := NewStore(dbc)
	layout := DefaultTeaserLayout()
	makeInput := func(key string, ownerID pgtype.UUID, segments ...Segment) TeaserCreateInput {
		return TeaserCreateInput{Owner: ownerID, OperationKey: key, Title: key, Segments: segments, Actor: Actor{Kind: "agent", ID: "bot:test", Name: "test"}}
	}
	seg := Segment{ID: "one", Type: "video", VideoID: video.String(), StartUS: 0, SourceInUS: 10_000_000, DurationUS: 10_000_000, Layout: layout}
	created, err := store.CreateTeaser(ctx, makeInput("discard-source", owner, seg))
	if err != nil {
		t.Fatal(err)
	}
	svc := discard.New(pool)
	writeDiscard := func(itemType, identity, layoutID string, start, end int64) {
		t.Helper()
		tx, e := pool.Begin(ctx)
		if e != nil {
			t.Fatal(e)
		}
		defer tx.Rollback(ctx)
		if e = svc.LockSource(ctx, tx, uuid.UUID(video.Bytes)); e != nil {
			t.Fatal(e)
		}
		_, e = svc.Create(ctx, tx, discard.Item{Type: itemType, ItemIdentity: identity, SourceVideoID: uuid.UUID(video.Bytes), StartUS: start, EndUS: end, LayoutIdentity: layoutID, Reason: "editor rejected this", OwnerID: owner.String(), AuthorID: "human:fixture", AuthorName: "Editor", AuthorKind: discard.Human})
		if e != nil {
			t.Fatal(e)
		}
		if e = tx.Commit(ctx); e != nil {
			t.Fatal(e)
		}
	}
	writeDiscard("segment", "fixture#one", "", seg.SourceInUS, seg.SourceInUS+seg.DurationUS)
	if _, err = store.CreateTeaser(ctx, makeInput("recut-overlap", owner, Segment{ID: "new", Type: "video", VideoID: video.String(), StartUS: 0, SourceInUS: 19_000_000, DurationUS: 5_000_000, Layout: layout})); err == nil {
		t.Fatal("overlapping bot recut was accepted")
	} else {
		var refusal *discard.RefusalError
		if !errors.As(err, &refusal) || refusal.Record.Reason != "editor rejected this" {
			t.Fatalf("recut error=%v", err)
		}
	}
	title, err := store.Commit(ctx, owner, created.Snapshot.ID, created.Snapshot.Revision, "title-only", Actor{Kind: "agent", ID: "bot:test"}, "title edit", []Operation{{Type: "set_title", Title: "Renamed"}})
	if err != nil {
		t.Fatalf("unrelated title edit was refused: %v", err)
	}
	layoutJSON, _ := json.Marshal(layout)
	writeDiscard("layout", "fixture#one", discard.CanonicalLayoutIdentity(layoutJSON), 0, 0)
	_, err = store.Commit(ctx, owner, created.Snapshot.ID, title.Revision, "layout-reapply", Actor{Kind: "agent", ID: "bot:test"}, "reapply", []Operation{{Type: "set_segment_layout", TargetID: "one", Layout: layout}})
	var refusal *discard.RefusalError
	if !errors.As(err, &refusal) || refusal.Record.Reason != "editor rejected this" {
		t.Fatalf("layout reapply error=%v", err)
	}
	moveLayout := &TeaserLayout{Mode: TeaserLayoutSingleSpeaker, Crops: []TeaserCrop{{X: 0, Y: 0, Width: 1, Height: 1}}}
	moveSegs := []Segment{{ID: "one", Type: "video", VideoID: video.String(), StartUS: 0, SourceInUS: 60_000_000, DurationUS: 10_000_000, Layout: moveLayout}, {ID: "two", Type: "video", VideoID: video.String(), StartUS: 10_000_000, SourceInUS: 40_000_000, DurationUS: 10_000_000, Layout: moveLayout}}
	movedProject, err := store.CreateTeaser(ctx, makeInput("move-fixture", owner, moveSegs...))
	if err != nil {
		t.Fatal(err)
	}
	writeDiscard("segment", "fixture#two", "", 40_000_000, 50_000_000)
	_, err = store.Commit(ctx, owner, movedProject.Snapshot.ID, movedProject.Snapshot.Revision, "move-discarded", Actor{Kind: "agent", ID: "bot:test"}, "move", []Operation{{Type: "move_segment", TargetID: "two", DeltaUS: 20_000_000}})
	if !errors.As(err, &refusal) {
		t.Fatalf("moving discarded segment error=%v", err)
	}
	noRipple := false
	if _, err = store.Commit(ctx, owner, movedProject.Snapshot.ID, movedProject.Snapshot.Revision, "remove-discarded", Actor{Kind: "agent", ID: "bot:test"}, "remove", []Operation{{Type: "remove_segment", TargetID: "two", Ripple: &noRipple}}); err != nil {
		t.Fatalf("removing discarded segment was refused: %v", err)
	}
	if _, err = store.CreateTeaser(ctx, makeInput("other-owner", other, Segment{ID: "other", Type: "video", VideoID: video.String(), SourceInUS: 19_000_000, DurationUS: 5_000_000, Layout: layout})); err != nil {
		t.Fatalf("other owner was blocked by scoped discard: %v", err)
	}
	undoLayout := &TeaserLayout{Mode: TeaserLayoutSingleSpeaker, Crops: []TeaserCrop{{X: 0.1, Y: 0, Width: 0.9, Height: 1}}}
	undoProject, err := store.CreateTeaser(ctx, makeInput("undo-fixture", owner, Segment{ID: "undo-seg", Type: "video", VideoID: video.String(), SourceInUS: 70_000_000, DurationUS: 5_000_000, Layout: undoLayout}))
	if err != nil {
		t.Fatal(err)
	}
	edit, err := store.Commit(ctx, owner, undoProject.Snapshot.ID, undoProject.Snapshot.Revision, "move-before-discard", Actor{Kind: "agent", ID: "bot:test"}, "move", []Operation{{Type: "move_segment", TargetID: "undo-seg", DeltaUS: 10_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	writeDiscard("segment", "undo-fixture#undo-seg", "", 70_000_000, 75_000_000)
	if _, err = store.Undo(ctx, owner, undoProject.Snapshot.ID, edit.Revision, "undo-after-discard", Actor{Kind: "agent", ID: "bot:test"}, "undo"); !errors.As(err, &refusal) {
		t.Fatalf("undo reintroduced discarded source range: %v", err)
	}
	clip, err := dbc.Queries(ctx).CreateClip(ctx, &db.CreateClipParams{VideoID: video, StartTs: 90, EndTs: 95, Duration: 5, Title: "clip-only segment", Description: "", Color: "#6ea8fe", Tags: []byte("[]"), CreatedBy: owner})
	if err != nil {
		t.Fatal(err)
	}
	clipOnly, err := store.CreateTeaser(ctx, makeInput("clip-only-fixture", owner, Segment{ID: "clip-only", Type: "clip", ClipID: clip.ID.String(), DurationUS: 5_000_000, Layout: undoLayout}))
	if err != nil {
		t.Fatalf("create clip-only segment project: %v", err)
	}
	writeDiscard("segment", "clip-only-fixture#clip-only", "", 90_000_000, 95_000_000)
	if _, err = store.Commit(ctx, owner, clipOnly.Snapshot.ID, clipOnly.Snapshot.Revision, "move-clip-only", Actor{Kind: "agent", ID: "bot:test"}, "move", []Operation{{Type: "move_segment", TargetID: "clip-only", DeltaUS: 1_000_000}}); !errors.As(err, &refusal) {
		t.Fatalf("clip-only segment bypassed discard guard: %v", err)
	}
	if _, err = store.Commit(ctx, owner, clipOnly.Snapshot.ID, clipOnly.Snapshot.Revision, "title-clip-only", Actor{Kind: "agent", ID: "bot:test"}, "title", []Operation{{Type: "set_title", Title: "Clip metadata edit"}}); err != nil {
		t.Fatalf("unrelated title edit was refused for a clip-only segment: %v", err)
	}
}
