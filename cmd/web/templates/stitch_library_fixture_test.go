package templates

import (
	"bytes"
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestStitchLibraryBrowserFixture(t *testing.T) {
	shellPath := os.Getenv("STITCH_LIBRARY_PREVIEW_PATH")
	resultsPath := os.Getenv("STITCH_LIBRARY_RESULTS_PATH")
	if shellPath == "" || resultsPath == "" {
		return
	}
	owner := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	root := stitchFolderRow([16]byte{31}, pgtype.UUID{}, "Production archive with a deliberately long folder name", 24)
	show := stitchFolderRow([16]byte{32}, root.ID, "Kino Casino behind the scenes and unused moments", 8)
	season := stitchFolderRow([16]byte{33}, show.ID, "2026-10-20 release planning and camera originals", 3)
	project := stitchArchiveRow([16]byte{34}, owner, "Kino Casino edited interview for the Autumn member preview")
	project.FolderID = season.ID
	view := StitchLibraryView{
		ViewerID: owner, FilterUser: owner, FilterUserName: "Preview", FolderMode: "folder",
		Folder: &db.StitchFolder{ID: season.ID, ParentID: season.ParentID, Name: season.Name},
		Folders: []*db.ListStitchFoldersForUserRow{root, show, season}, Projects: []*db.ListStitchProjectsRow{project},
		CanManage: true, Page: 1, Limit: 50, Total: 1,
	}
	write := func(path string, component templComponent) {
		t.Helper()
		var output bytes.Buffer
		if err := component(&output); err != nil { t.Fatal(err) }
		if err := os.WriteFile(path, output.Bytes(), 0o600); err != nil { t.Fatal(err) }
	}
	write(shellPath, func(out *bytes.Buffer) error { return StitchLibraryShell("/stitch", "Preview", view).Render(context.Background(), out) })
	write(resultsPath, func(out *bytes.Buffer) error { return StitchLibraryResults(view).Render(context.Background(), out) })
}

func TestClipLibraryBrowserFixture(t *testing.T) {
	path := os.Getenv("CLIP_LIBRARY_PREVIEW_PATH")
	if path == "" {
		return
	}
	view := StudioLibraryView{Title: "Clips", Path: "/clips", Scope: "mine", Page: 1, Items: []StudioLibraryItem{
		{ID: "clip-fixture", Title: "Interview excerpt", URL: "/videos/source-1/cut"},
	}}
	for _, fixture := range []struct {
		path   string
		render templComponent
	}{
		{path, func(out *bytes.Buffer) error { return StudioLibrary(view).Render(context.Background(), out) }},
		{path + ".results", func(out *bytes.Buffer) error {
			searched := view
			searched.Query = "interview"
			return StudioLibraryResults(searched).Render(context.Background(), out)
		}},
		{path + ".archived", func(out *bytes.Buffer) error {
			active := view
			active.Query = "interview"
			active.Items = nil
			return StudioLibraryResults(active).Render(context.Background(), out)
		}},
	} {
		var output bytes.Buffer
		if err := fixture.render(&output); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fixture.path, output.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
