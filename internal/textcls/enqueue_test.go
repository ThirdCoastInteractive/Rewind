package textcls

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type fakeML struct {
	jobs []plugin.Job
}

func (f *fakeML) Enqueue(_ context.Context, job plugin.Job) (string, error) {
	f.jobs = append(f.jobs, job)
	return "job", nil
}

func TestEnqueueCommentClassifyJob(t *testing.T) {
	f := &fakeML{}
	plugin.Use(plugin.Set{ML: f})
	var id pgtype.UUID
	_ = id.Scan("33333333-3333-3333-3333-333333333333")
	if err := EnqueueCommentClassifyJob(context.Background(), id, "h1", "d1"); err != nil {
		t.Fatal(err)
	}
	if len(f.jobs) != 0 {
		t.Fatalf("comment classify created %d jobs", len(f.jobs))
	}
}

func TestCommentToneStaysBehindFreshArchive(t *testing.T) {
	if Priority < plugin.PriorityBackground {
		t.Fatalf("comment tone priority %d is inside the fresh band %d", Priority, plugin.PriorityBackground)
	}
	if Priority <= plugin.PriorityFresh {
		t.Fatalf("comment tone priority %d must wait behind a new file at %d", Priority, plugin.PriorityFresh)
	}
}
