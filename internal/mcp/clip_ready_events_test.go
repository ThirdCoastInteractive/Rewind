package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

type fakeShowCreators struct {
	byID       *db.Creator
	byName     *db.Creator
	idErr      error
	nameErr    error
	idCalled   bool
	nameCalled bool
}

func (f *fakeShowCreators) GetCreator(context.Context, pgtype.UUID) (*db.Creator, error) {
	f.idCalled = true
	if f.idErr != nil {
		return nil, f.idErr
	}
	return f.byID, nil
}

func (f *fakeShowCreators) GetCreatorByNameCI(context.Context, string) (*db.Creator, error) {
	f.nameCalled = true
	if f.nameErr != nil {
		return nil, f.nameErr
	}
	return f.byName, nil
}

func TestResolveShowCreatorMissingID(t *testing.T) {
	const id = "77dd420f-36ba-4a80-84d6-3cda5047ffae"
	missing := &fakeShowCreators{idErr: fmt.Errorf("no rows")}
	_, err := resolveShowCreator(context.Background(), missing, id)
	if !missing.idCalled {
		t.Fatal("uuid did not load the creator")
	}
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing id: %v", err)
	}

	absent := &fakeShowCreators{}
	_, err = resolveShowCreator(context.Background(), absent, id)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("nil creator: %v", err)
	}

	parsed, err := parseUUID(id)
	if err != nil {
		t.Fatal(err)
	}
	found := &fakeShowCreators{byID: &db.Creator{ID: parsed}}
	got, err := resolveShowCreator(context.Background(), found, strings.ToUpper(id))
	if err != nil {
		t.Fatal(err)
	}
	if got != id || !found.idCalled {
		t.Fatalf("found %q called %v", got, found.idCalled)
	}

	nameMiss := &fakeShowCreators{nameErr: fmt.Errorf("no rows")}
	_, err = resolveShowCreator(context.Background(), nameMiss, "Kino Casino")
	if err == nil || !strings.Contains(err.Error(), "not found") || !nameMiss.nameCalled || nameMiss.idCalled {
		t.Fatalf("name: %v idCalled=%v nameCalled=%v", err, nameMiss.idCalled, nameMiss.nameCalled)
	}
}

func TestListEventsDescriptionHasTypesAndHasMore(t *testing.T) {
	names := listedToolDescriptions(t, newServer(nil))
	desc, ok := names["list_events"]
	if !ok {
		t.Fatal("missing list_events")
	}
	for _, kind := range []string{
		"video.created",
		"video.download_failed",
		"job.completed",
		"job.failed",
		"video.ready_for_clipping",
		"stitch.project_created",
		"stitch.project_updated",
		"stitch.review_submitted",
		"stitch.review_sent_back",
		"stitch.review_approved",
		"stitch.review_dropped",
		"stitch.review_returned",
		"stitch.review_withdrawn",
		"stitch.review_reopened",
		"stitch.review_revised",
		"stitch.review_unlocked",
		"export.completed",
		"export.failed",
		"live.started",
		"live.ended",
		"youtube.published",
		"youtube.failed",
	} {
		if !strings.Contains(desc, kind) {
			t.Fatalf("description missing %s: %s", kind, desc)
		}
	}
	if strings.Contains(desc, "webhook.test") {
		t.Fatalf("description includes webhook.test: %s", desc)
	}
	if !strings.Contains(desc, "has_more") || !strings.Contains(desc, "At most 100") {
		t.Fatalf("description %s", desc)
	}
}
