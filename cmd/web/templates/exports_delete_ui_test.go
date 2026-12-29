package templates

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestExportDeleteActionOnlyOnFinishedRows(t *testing.T) {
	raw, err := os.ReadFile("exports_queue.templ")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	if !strings.Contains(src, "Delete this export and its rendered file? This does not touch YouTube or the project.") {
		t.Fatal("confirm text missing")
	}
	if !strings.Contains(src, "@post('/exports/delete')") {
		t.Fatal("delete post missing")
	}
	for _, part := range strings.Split(src, "templ Exports") {
		head, _, _ := strings.Cut(part, "(")
		name := strings.TrimSpace(head)
		switch name {
		case "QueuedRow", "ProcessingCard":
			if strings.Contains(part, "exportDeleteClick") || strings.Contains(part, "/exports/delete") {
				t.Fatalf("%s offers delete", name)
			}
		case "DoneCard", "FailedRow", "Drawer":
			if !strings.Contains(part, "exportDeleteClick") {
				t.Fatalf("%s missing delete", name)
			}
		}
	}
	js, err := os.ReadFile("../../../static/js/lib/exports-queue.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), "path.endsWith('/delete') ? 'delete'") {
		t.Fatal("exports action still maps delete to cancel")
	}
	var projectExports bytes.Buffer
	jobs := []stitch.RenderJob{
		{ID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, Status: "ready"},
		{ID: pgtype.UUID{Bytes: [16]byte{2}, Valid: true}, Status: "error"},
		{ID: pgtype.UUID{Bytes: [16]byte{3}, Valid: true}, Status: "processing"},
	}
	deleted := time.Unix(1, 0)
	uploads := map[string]YouTubeUploadView{
		jobs[0].ID.String(): {Kind: "stitch", ExportID: jobs[0].ID.String(), Status: "uploaded", VideoID: "abc123", FileDeletedAt: &deleted},
	}
	if err := StitchEditorExportJobs("project", jobs, uploads).Render(context.Background(), &projectExports); err != nil {
		t.Fatal(err)
	}
	html := projectExports.String()
	if strings.Count(html, "Delete export") != 2 || !strings.Contains(html, "window.RewindExports?.action") || !strings.Contains(html, "/exports/delete") {
		t.Fatalf("project export list must expose delete for finished exports: %s", html)
	}
	for _, article := range strings.Split(html, "<article") {
		if strings.Contains(article, "stitch-export-00000000-0000-0000-0000-000000000001") {
			if strings.Contains(article, ">Download export</a>") {
				t.Fatalf("uploaded export with deleted file still offers download: %s", article)
			}
			if !strings.Contains(article, "File deleted after confirmed upload") || !strings.Contains(article, "youtube.com/watch?v=abc123") {
				t.Fatalf("uploaded export missing upload/deletion state: %s", article)
			}
		}
		if strings.Contains(article, "00000000-0000-0000-0000-000000000003") && strings.Contains(article, "Delete export") {
			t.Fatalf("processing export offered delete: %s", article)
		}
	}
}
