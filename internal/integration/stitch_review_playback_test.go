//go:build integration

package integration

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestStitchReviewPlaybackRequiresCurrentFullExport(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	owner := insertCreatorTestUser(t, dbc)
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,revision,editor_enabled,document,review_status) VALUES($1,$2,'Review playback',7,true,'{"captions":[]}','review')`, project, owner); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, options, status string
		revision, start, end  int64
		want                  bool
	}{
		{"old full export", `{"scope":"all"}`, "ready", 6, 0, 0, false},
		{"current excerpt", `{"scope":"range"}`, "ready", 7, 10_000_000, 20_000_000, false},
		{"legacy excerpt bounds", `{}`, "ready", 7, 10_000_000, 20_000_000, false},
		{"full still rendering", `{"scope":"all"}`, "processing", 7, 0, 0, false},
		{"current full export", `{"scope":"all"}`, "ready", 7, 0, 0, true},
		{"legacy full export", `{}`, "ready", 7, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := pgtype.UUID{Bytes: uuid.New(), Valid: true}
			if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_jobs(id,project_id,created_by,project_revision,render_kind,status,file_path,render_options,range_start_us,range_end_us) VALUES($1,$2,$3,$4,'export',$5,'/exports/review.mp4',$6,$7,$8)`, job, project, owner, tc.revision, tc.status, tc.options, tc.start, tc.end); err != nil {
				t.Fatal(err)
			}
			row, err := dbc.Queries(ctx).GetStitchReviewItem(ctx, project)
			if err != nil {
				t.Fatal(err)
			}
			if row.ExportID.Valid != tc.want || (tc.want && row.ExportID != job) {
				t.Fatalf("review export = %v; want current full export: %v", row.ExportID, tc.want)
			}
			if _, err := dbc.Pool.Exec(ctx, `DELETE FROM stitch_jobs WHERE id=$1`, job); err != nil {
				t.Fatal(err)
			}
		})
	}
}
