//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestSendBackReleasesPlannedSlot(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)

	planned := insertApprovedProject(t, dbc, user, "Planned cover")
	item, occurrence := insertCalendarHold(t, dbc, planned, "planned", true)
	result, err := stitch.SendBackFromApproved(ctx, dbc, planned, user, "bad cover")
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != stitch.ReviewWorking || !result.Changed {
		t.Fatalf("result=%+v", result)
	}
	assertReviewCleared(t, dbc, planned, "bad cover")
	assertHoldGone(t, dbc, item)
	assertOccurrenceOpen(t, dbc, occurrence)

	held := insertApprovedProject(t, dbc, user, "Scheduled cover")
	kept, keptOcc := insertCalendarHold(t, dbc, held, "scheduled", true)
	_, err = stitch.SendBackFromApproved(ctx, dbc, held, user, "bad cover")
	if !errors.Is(err, stitch.ErrReviewScheduled) {
		t.Fatalf("scheduled err=%v", err)
	}
	assertStillApproved(t, dbc, held)
	assertHoldKept(t, dbc, kept, "scheduled")
	assertOccurrenceFilled(t, dbc, keptOcc, held)

	blank := insertApprovedProject(t, dbc, user, "Blank reason")
	blankItem, _ := insertCalendarHold(t, dbc, blank, "planned", false)
	_, err = stitch.SendBackFromApproved(ctx, dbc, blank, user, "   ")
	if !errors.Is(err, stitch.ErrReviewNote) {
		t.Fatalf("blank err=%v", err)
	}
	assertStillApproved(t, dbc, blank)
	assertHoldKept(t, dbc, blankItem, "planned")

	open := insertApprovedProject(t, dbc, user, "No slot")
	if _, err = stitch.SendBackFromApproved(ctx, dbc, open, user, "bad cover"); err != nil {
		t.Fatal(err)
	}
	assertReviewCleared(t, dbc, open, "bad cover")

	failed := insertApprovedProject(t, dbc, user, "Failed slot")
	failedItem, _ := insertCalendarHold(t, dbc, failed, "failed", false)
	if _, err = stitch.SendBackFromApproved(ctx, dbc, failed, user, "bad cover"); err != nil {
		t.Fatal(err)
	}
	assertReviewCleared(t, dbc, failed, "bad cover")
	assertHoldKept(t, dbc, failedItem, "failed")
}

func TestDropFromApprovedReleasesPlannedSlot(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)

	planned := insertApprovedProject(t, dbc, user, "Drop this")
	item, occurrence := insertCalendarHold(t, dbc, planned, "planned", true)
	result, err := stitch.DropFromApproved(ctx, dbc, planned, user)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != stitch.ReviewDropped || !result.Changed {
		t.Fatalf("result=%+v", result)
	}
	assertDropped(t, dbc, planned)
	assertHoldGone(t, dbc, item)
	assertOccurrenceOpen(t, dbc, occurrence)

	held := insertApprovedProject(t, dbc, user, "Keep scheduled")
	kept, _ := insertCalendarHold(t, dbc, held, "scheduled", false)
	_, err = stitch.DropFromApproved(ctx, dbc, held, user)
	if !errors.Is(err, stitch.ErrReviewScheduled) {
		t.Fatalf("scheduled err=%v", err)
	}
	assertStillApproved(t, dbc, held)
	assertHoldKept(t, dbc, kept, "scheduled")
}

func assertDropped(t *testing.T, dbc *db.DatabaseConnection, project pgtype.UUID) {
	t.Helper()
	var status, note string
	var archived bool
	err := dbc.Pool.QueryRow(context.Background(), `
		SELECT review_status, review_note, archived_at IS NOT NULL
		FROM stitch_projects WHERE id=$1`, project).Scan(&status, &note, &archived)
	if err != nil {
		t.Fatal(err)
	}
	if status != "dropped" || note != stitch.ReviewDropNote || !archived {
		t.Fatalf("status=%s note=%q archived=%v", status, note, archived)
	}
}

func insertApprovedProject(t *testing.T, dbc *db.DatabaseConnection, user pgtype.UUID, title string) pgtype.UUID {
	t.Helper()
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	_, err := dbc.Pool.Exec(context.Background(), `
		INSERT INTO stitch_projects(id, created_by, title, revision, upload_ready_revision, review_status)
		VALUES($1,$2,$3,3,3,'upload')`, id, user, title)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func insertCalendarHold(t *testing.T, dbc *db.DatabaseConnection, project pgtype.UUID, status string, filled bool) (pgtype.UUID, pgtype.UUID) {
	t.Helper()
	ctx := context.Background()
	var channel pgtype.UUID
	name := "sendback-" + uuid.NewString()
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO publish_channels(name, tz) VALUES($1,'America/Chicago') RETURNING id`, name).Scan(&channel); err != nil {
		t.Fatal(err)
	}
	item := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `
		INSERT INTO calendar_items(id, channel_id, project_id, publish_at, status)
		VALUES($1,$2,$3,now(),$4)`, item, channel, project, status); err != nil {
		t.Fatal(err)
	}
	var occurrence pgtype.UUID
	if !filled {
		return item, occurrence
	}
	var series pgtype.UUID
	if err := dbc.Pool.QueryRow(ctx, `
		INSERT INTO series(channel_id, name, rrule, format)
		VALUES($1,'sendback','FREQ=DAILY','long') RETURNING id`, channel).Scan(&series); err != nil {
		t.Fatal(err)
	}
	occurrence = pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `
		INSERT INTO series_occurrences(id, series_id, scheduled_at, original_at, state, calendar_item_id, project_id)
		VALUES($1,$2,now(),now(),'filled',$3,$4)`, occurrence, series, item, project); err != nil {
		t.Fatal(err)
	}
	return item, occurrence
}

func assertReviewCleared(t *testing.T, dbc *db.DatabaseConnection, project pgtype.UUID, note string) {
	t.Helper()
	var status, stored string
	var ready *int64
	err := dbc.Pool.QueryRow(context.Background(), `
		SELECT review_status, review_note, upload_ready_revision
		FROM stitch_projects WHERE id=$1`, project).Scan(&status, &stored, &ready)
	if err != nil {
		t.Fatal(err)
	}
	if status != "" || stored != note || ready != nil {
		t.Fatalf("status=%q note=%q ready=%v", status, stored, ready)
	}
}

func assertStillApproved(t *testing.T, dbc *db.DatabaseConnection, project pgtype.UUID) {
	t.Helper()
	var status string
	var ready *int64
	err := dbc.Pool.QueryRow(context.Background(), `
		SELECT review_status, upload_ready_revision FROM stitch_projects WHERE id=$1`, project).Scan(&status, &ready)
	if err != nil {
		t.Fatal(err)
	}
	if status != "upload" || ready == nil || *ready != 3 {
		t.Fatalf("status=%s ready=%v", status, ready)
	}
}

func assertHoldGone(t *testing.T, dbc *db.DatabaseConnection, item pgtype.UUID) {
	t.Helper()
	var n int
	if err := dbc.Pool.QueryRow(context.Background(), `SELECT count(*) FROM calendar_items WHERE id=$1`, item).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("planned item still present")
	}
}

func assertHoldKept(t *testing.T, dbc *db.DatabaseConnection, item pgtype.UUID, status string) {
	t.Helper()
	var got string
	if err := dbc.Pool.QueryRow(context.Background(), `SELECT status FROM calendar_items WHERE id=$1`, item).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != status {
		t.Fatalf("status=%s", got)
	}
}

func assertOccurrenceOpen(t *testing.T, dbc *db.DatabaseConnection, occurrence pgtype.UUID) {
	t.Helper()
	var state string
	var project, item pgtype.UUID
	err := dbc.Pool.QueryRow(context.Background(), `
		SELECT state, project_id, calendar_item_id FROM series_occurrences WHERE id=$1`, occurrence).Scan(&state, &project, &item)
	if err != nil {
		t.Fatal(err)
	}
	if state != "open" || project.Valid || item.Valid {
		t.Fatalf("state=%s project=%v item=%v", state, project.Valid, item.Valid)
	}
}

func assertOccurrenceFilled(t *testing.T, dbc *db.DatabaseConnection, occurrence, project pgtype.UUID) {
	t.Helper()
	var state string
	var got pgtype.UUID
	err := dbc.Pool.QueryRow(context.Background(), `
		SELECT state, project_id FROM series_occurrences WHERE id=$1`, occurrence).Scan(&state, &got)
	if err != nil {
		t.Fatal(err)
	}
	if state != "filled" || got != project {
		t.Fatalf("state=%s project=%v", state, got)
	}
}
