//go:build integration

package integration

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/calendar"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCalendarClearFuture(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	owner := insertCreatorTestUser(t, dbc)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(sql string, args ...any) int {
		t.Helper()
		var n int
		if err := dbc.Pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	channel, other := uuid.NewString(), uuid.NewString()
	exec("INSERT INTO publish_channels(id,name) VALUES($1,'Clear fixture'),($2,'Other fixture')", channel, other)
	future, past := time.Now().Add(24*time.Hour), time.Now().Add(-24*time.Hour)
	series := uuid.NewString()
	exec("INSERT INTO series(id,channel_id,name,status,rrule,format) VALUES($1,$2,'Recurring fixture','active','FREQ=DAILY;BYHOUR=10','long')", series, channel)
	exec("INSERT INTO cadence_rules(channel_id,kind,days_of_week) VALUES($1,'short',ARRAY[1,2,3,4,5,6,7])", channel)
	project := uuid.NewString()
	exec("INSERT INTO stitch_projects(id,created_by,title) VALUES($1,$2,'Keep my project')", project, owner)
	planned, scheduled, old, foreign, uploading := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec("INSERT INTO calendar_items(id,channel_id,project_id,publish_at,human_locked,human_pinned_publish_at) VALUES($1,$2,$3,$4,true,$4)", planned, channel, project, future)
	exec("INSERT INTO calendar_items(id,channel_id,publish_at,status,youtube_video_id) VALUES($1,$2,$3,'scheduled','youtube-id')", scheduled, channel, future)
	exec("INSERT INTO calendar_items(id,channel_id,publish_at) VALUES($1,$2,$3),($4,$5,$6)", old, channel, past, foreign, other, future)
	inflightProject := uuid.NewString()
	exec("INSERT INTO stitch_projects(id,created_by,title) VALUES($1,$2,'Uploading')", inflightProject, owner)
	exec("INSERT INTO calendar_items(id,channel_id,project_id,publish_at) VALUES($1,$2,$3,$4)", uploading, channel, inflightProject, future)
	exec("INSERT INTO youtube_uploads(export_kind,export_id,project_id,status,file_size_bytes,file_modified_at_ns) VALUES('stitch',$1,$2,'uploading',16,1)", uuid.NewString(), inflightProject)
	exec("INSERT INTO series_occurrences(series_id,scheduled_at,original_at,state,project_id,calendar_item_id,human_pinned) VALUES($1,$2,$2,'filled',$3,$4,true)", series, future, project, planned)
	exec("INSERT INTO series_occurrences(series_id,scheduled_at,original_at) VALUES($1,$2,$2),($1,$3,$3)", series, future.Add(time.Hour), past)
	exec("INSERT INTO slot_locks(channel_id,start_at,end_at) VALUES($1,$2,$3),($1,$4,$5)", channel, future, future.Add(time.Hour), past, past.Add(time.Hour))
	svc := calendar.New(dbc)
	preview, err := svc.ClearPreview(ctx, channel, time.Now())
	if err != nil || preview.Assignments != 1 || preview.Protected != 2 || preview.Series != 1 || preview.PostingRules != 1 || preview.Occurrences != 2 || preview.Reservations != 1 {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	result, err := svc.ClearFuture(ctx, calendar.Human("calendar-test"), channel, true)
	if err != nil || result.Assignments != 1 || result.Series != 1 || result.PostingRules != 1 || result.Occurrences != 2 || result.Reservations != 1 {
		t.Fatalf("clear=%+v err=%v", result, err)
	}
	if count("SELECT count(*) FROM calendar_items WHERE id=ANY($1::uuid[])", []string{scheduled, old, foreign, uploading}) != 4 {
		t.Fatal("clearing changed history, another channel, or an existing upload")
	}
	if count("SELECT count(*) FROM stitch_projects WHERE id=$1", project) != 1 || count("SELECT count(*) FROM series_occurrences WHERE series_id=$1 AND scheduled_at=$2", series, past) != 1 {
		t.Fatal("clearing removed the project or past occurrence")
	}
	if count("SELECT count(*) FROM slot_locks WHERE channel_id=$1 AND start_at=$2", channel, past) != 1 {
		t.Fatal("past reservation was removed")
	}
	if count("SELECT count(*) FROM calendar_activity WHERE id=$1 AND before->'assignments'->0->>'id'=$2", result.ActivityID, planned) != 1 {
		t.Fatal("clear audit did not retain the removed assignment")
	}
	if err := svc.Materialize(ctx, channel, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Even a generator with an old cached rule must recheck the series state.
	n, err := dbc.Queries(ctx).CalendarInsertOccurrences(ctx, &db.CalendarInsertOccurrencesParams{
		SeriesID: series, Instants: []pgtype.Timestamptz{{Time: future, Valid: true}},
	})
	if err != nil || n != 0 || count("SELECT count(*) FROM series_occurrences WHERE series_id=$1 AND scheduled_at>now()", series) != 0 {
		t.Fatalf("ended series recreated future slots: inserted=%d err=%v", n, err)
	}
}

func TestCalendarClearAssignmentsKeepsRecurrence(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	channel, series, item := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO publish_channels(id,name) VALUES($1,'Assignments fixture')", []any{channel}},
		{"INSERT INTO series(id,channel_id,name,status,rrule,format) VALUES($1,$2,'Keep recurring','active','FREQ=DAILY','long')", []any{series, channel}},
		{"INSERT INTO calendar_items(id,channel_id,publish_at) VALUES($1,$2,now()+interval '1 day')", []any{item, channel}},
		{"INSERT INTO series_occurrences(series_id,scheduled_at,original_at,state,calendar_item_id) VALUES($1,now()+interval '1 day',now()+interval '1 day','filled',$2)", []any{series, item}},
	} {
		if _, err := dbc.Pool.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
	result, err := calendar.New(dbc).ClearFuture(ctx, calendar.Human("calendar-test"), channel, false)
	if err != nil || result.Assignments != 1 || result.Series != 0 {
		t.Fatalf("clear=%+v err=%v", result, err)
	}
	var state, seriesState string
	var linked pgtype.UUID
	if err := dbc.Pool.QueryRow(ctx, "SELECT o.state,s.status,o.calendar_item_id FROM series_occurrences o JOIN series s ON s.id=o.series_id WHERE s.id=$1", series).Scan(&state, &seriesState, &linked); err != nil || state != "open" || seriesState != "active" || linked.Valid {
		t.Fatalf("recurring slot was not released: %s %s %v %v", state, seriesState, linked, err)
	}
}
