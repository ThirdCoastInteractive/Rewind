package templates

import (
	"bytes"
	"context"
	"html"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestStitchLibraryArchiveFilterAndButtons(t *testing.T) {
	owner := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	active := stitchArchiveRow([16]byte{3}, owner, "Active cut")
	shared := stitchArchiveRow([16]byte{4}, other, "Shared cut")
	archived := stitchArchiveRow([16]byte{5}, owner, "Old cut")

	hidden := StitchLibraryView{
		ViewerID:       owner,
		FilterUser:     owner,
		FilterUserName: "producer",
		FolderMode:     "all",
		CanManage:      true,
		Page:           1,
		Projects:       []*db.ListStitchProjectsRow{active, shared},
	}
	if hidden.archivedToggleHref() != "/stitch?archived=1" {
		t.Fatalf("show archived href = %s", hidden.archivedToggleHref())
	}
	if strings.Contains(hidden.href("unfiled"), "archived") {
		t.Fatal("default folder links include archived projects")
	}
	body := renderStitchLibrary(t, hidden)
	if !strings.Contains(body, "Show archived") || !strings.Contains(body, "archived=1") || !strings.Contains(body, "data-stitch-archive-toggle") {
		t.Fatal("show archived control missing")
	}
	if !strings.Contains(body, "user=me") {
		t.Fatal("Me is not an explicit library scope")
	}
	if !strings.Contains(body, "/api/stitch/projects/"+active.ID.String()+"/archive") || !strings.Contains(body, ">Archive</button>") {
		t.Fatal("owned row is missing an archive button")
	}
	if strings.Contains(body, "/api/stitch/projects/"+shared.ID.String()+"/archive") || strings.Contains(body, "/api/stitch/projects/"+shared.ID.String()+"/unarchive") {
		t.Fatal("editor row has an archive button")
	}
	if strings.Contains(body, ">Unarchive</button>") {
		t.Fatal("default list rendered an unarchive button")
	}

	shown := hidden
	shown.IncludeArchived = true
	shown.Projects = []*db.ListStitchProjectsRow{archived}
	shown.Archived = map[string]bool{archived.ID.String(): true}
	shown.PageQuery = "archived=1"
	if shown.archivedToggleHref() != "/stitch" {
		t.Fatalf("hide archived href = %s", shown.archivedToggleHref())
	}
	if !strings.Contains(shown.href("unfiled"), "archived=1") || !strings.Contains(shown.pageHref(2), "archived=1") || !strings.Contains(shown.pageHref(2), "page=2") {
		t.Fatal("archived=1 did not stay on the library URL")
	}
	body = renderStitchLibrary(t, shown)
	if !strings.Contains(body, "/api/stitch/projects/"+archived.ID.String()+"/unarchive") || !strings.Contains(body, ">Unarchive</button>") {
		t.Fatal("archived row is missing an unarchive button")
	}
	if strings.Contains(body, "/api/stitch/projects/"+archived.ID.String()+"/archive") {
		t.Fatal("archived row still offers archive")
	}
}

func TestStitchLibraryFolderTree(t *testing.T) {
	owner := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	kino := stitchFolderRow([16]byte{10}, pgtype.UUID{}, "Kino Casino", 1)
	day := stitchFolderRow([16]byte{11}, kino.ID, "2026-10-08", 0)
	shorts := stitchFolderRow([16]byte{12}, day.ID, "Shorts", 3)
	otherShorts := stitchFolderRow([16]byte{13}, kino.ID, "Shorts", 1)
	otherShow := stitchFolderRow([16]byte{14}, pgtype.UUID{}, "Other Show", 0)
	bloopers := stitchFolderRow([16]byte{15}, otherShow.ID, "Bloopers", 1)
	orphan := stitchFolderRow([16]byte{16}, pgtype.UUID{Bytes: [16]byte{99}, Valid: true}, "Loose", 0)
	owned := stitchArchiveRow([16]byte{9}, owner, "Casino cut")
	owned.FolderID = shorts.ID
	shared := stitchArchiveRow([16]byte{8}, other, "Shared cut")

	view := StitchLibraryView{
		ViewerID:       owner,
		FilterUser:     owner,
		FilterUserName: "producer",
		FolderMode:     "folder",
		Folder:         &db.StitchFolder{ID: shorts.ID, ParentID: shorts.ParentID, Name: shorts.Name},
		Folders:        []*db.ListStitchFoldersForUserRow{shorts, otherShorts, orphan, kino, bloopers, day, otherShow},
		CanManage:      true,
		Page:           1,
		Projects:       []*db.ListStitchProjectsRow{owned, shared},
	}
	if view.folderBreadcrumb() != "Kino Casino / 2026-10-08 / Shorts" {
		t.Fatalf("breadcrumb %q", view.folderBreadcrumb())
	}
	for _, folder := range view.stitchFolderOptions() {
		if folder.ID == kino.ID && folder.Count != 5 {
			t.Fatalf("root count = %d, want 5 projects across the tree", folder.Count)
		}
		if folder.ID == day.ID && folder.Count != 3 {
			t.Fatalf("day count = %d, want 3 projects in Shorts", folder.Count)
		}
	}
	body := renderStitchLibrary(t, view)
	if !strings.Contains(body, `data-stitch-breadcrumb`) || !strings.Contains(body, "Kino Casino / 2026-10-08 / Shorts") {
		t.Fatal("folder header is not the full path")
	}
	if !strings.Contains(body, "Kino Casino / Shorts") || !strings.Contains(body, "Loose") {
		t.Fatal("move paths or missing parent were not rendered")
	}
	if !strings.Contains(body, `data-stitch-folder-id="`+kino.ID.String()) || !strings.Contains(body, `data-stitch-folder-id="`+shorts.ID.String()) {
		t.Fatal("folder tree ids missing")
	}
	if !strings.Contains(body, "<details") || !strings.Contains(body, "open") {
		t.Fatal("folder tree does not expand")
	}
	otherAt := strings.Index(body, `data-stitch-folder-id="`+otherShow.ID.String())
	if otherAt < 0 {
		t.Fatal("unrelated folder missing")
	}
	snippet := body[otherAt:]
	if end := strings.Index(snippet, "Bloopers"); end > 0 {
		snippet = snippet[:end]
	}
	if strings.Contains(snippet, "<details open") || strings.Contains(snippet, "<details open=") {
		t.Fatal("unrelated folder is expanded")
	}
	if !strings.Contains(body, `draggable="true"`) || !strings.Contains(body, `data-stitch-project-id="`+owned.ID.String()) {
		t.Fatal("owned project row is not draggable")
	}
	if !strings.Contains(body, `draggable="false"`) {
		t.Fatal("shared project row is draggable")
	}
	if strings.Contains(body, `data-stitch-project-id="`+shared.ID.String()) {
		t.Fatal("shared project row exposes a drag id")
	}

	parent := view
	parent.Folder = &db.StitchFolder{ID: day.ID, ParentID: day.ParentID, Name: day.Name}
	parent.Projects = nil
	body = renderStitchLibrary(t, parent)
	if !strings.Contains(body, `aria-label="Subfolders"`) || !strings.Contains(body, "Shorts (3)") {
		t.Fatal("parent with no direct projects must link to its populated subfolder")
	}

	unfiled := view
	unfiled.Folder = nil
	unfiled.FolderMode = "unfiled"
	unfiled.Projects = nil
	if unfiled.folderBreadcrumb() != "" {
		t.Fatalf("unfiled breadcrumb %q", unfiled.folderBreadcrumb())
	}
	body = renderStitchLibrary(t, unfiled)
	if strings.Contains(body, "producer / Unfiled") || strings.Contains(body, ">Unfiled /") {
		t.Fatal("unfiled header invented a path")
	}
}

func TestStitchLibraryMobileList(t *testing.T) {
	owner := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	project := stitchArchiveRow([16]byte{9}, owner, "Casino cut")
	job := pgtype.UUID{Bytes: [16]byte{21}, Valid: true}
	folder := stitchFolderRow([16]byte{10}, pgtype.UUID{}, "Kino Casino", 1)
	view := StitchLibraryView{
		ViewerID:       owner,
		FilterUser:     owner,
		FilterUserName: "producer",
		FolderMode:     "all",
		CanManage:      true,
		Page:           1,
		Folders:        []*db.ListStitchFoldersForUserRow{folder},
		Projects:       []*db.ListStitchProjectsRow{project},
		Exports: map[string]*db.LatestStitchJobPerProjectRow{
			project.ID.String(): {
				ProjectID: project.ID,
				ID:        job,
				Status:    db.ExportStatusReady,
			},
		},
	}
	body := renderStitchLibrary(t, view)
	if strings.Count(body, `id="stitch-new-project"`) != 1 || strings.Count(body, `id="stitch-new-folder"`) != 1 {
		t.Fatal("library toolbar duplicated a form id")
	}
	if strings.Count(body, `id="stitch-archive-`+project.ID.String()+`"`) != 1 {
		t.Fatal("archive form was duplicated for the card layout")
	}
	if !strings.Contains(body, `<details id="stitch-library-filters" class="stitch-library-filter">`) || strings.Contains(body, "Filters & tools") {
		t.Fatal("secondary toolbar actions are not behind a filter button")
	}
	if !strings.Contains(body, ">Projects</h1>") || strings.Contains(body, "stitch-library-links") {
		t.Fatal("expected Projects heading without duplicate navigation")
	}
	formAt := strings.Index(body, "id=\"stitch-new-folder\"")
	if formAt < strings.Index(body, "class=\"stitch-folder-tree\"") || formAt > strings.Index(body, "</aside>") {
		t.Fatal("new folder must be available in the folder list")
	}
	if !strings.Contains(body, `class="stitch-folder-drawer"`) || strings.Contains(body, `<details class="stitch-folder-drawer" open`) {
		t.Fatal("folders drawer is missing or starts open")
	}
	if !strings.Contains(body, `class="stitch-card-meta"`) || !strings.Contains(body, "stitch-project-title") {
		t.Fatal("project card meta is missing")
	}
	if !strings.Contains(body, `class="stitch-export-pill is-ready"`) || !strings.Contains(body, "/api/stitch/"+job.String()+"/download") {
		t.Fatal("ready export is not a download pill")
	}
	if !strings.Contains(body, `class="stitch-folder-menu"`) || strings.Contains(body, ">×</button>") {
		t.Fatal("folder delete is still an always-visible x")
	}
}

func TestStitchLibraryEveryoneKeepsFolderTree(t *testing.T) {
	owner := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	folder := stitchFolderRow([16]byte{10}, pgtype.UUID{}, "Kino Casino", 4)
	view := StitchLibraryView{
		ViewerID:       owner,
		AllUsers:       true,
		FilterUserName: "Everyone",
		FolderMode:     "all",
		CanManage:      false,
		Folders:        []*db.ListStitchFoldersForUserRow{folder},
	}
	body := renderStitchLibrary(t, view)
	if !strings.Contains(body, "Kino Casino") || !strings.Contains(body, "Unfiled") || !strings.Contains(body, `class="stitch-folder-drawer"`) {
		t.Fatal("everyone filter hid the folder sidebar")
	}
	if !strings.Contains(body, "folder="+folder.ID.String()) || !strings.Contains(body, "user=all") {
		t.Fatal("everyone folder link dropped the folder or the shared filter")
	}
}

func TestStitchLibraryPhoneCards(t *testing.T) {
	owner := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	title := "Kino Casino late night supercut with a very long project title"
	project := stitchArchiveRow([16]byte{9}, owner, title)
	folder := stitchFolderRow([16]byte{10}, pgtype.UUID{}, "Kino Casino", 1)
	view := StitchLibraryView{
		ViewerID:       owner,
		FilterUser:     owner,
		FilterUserName: "producer",
		FolderMode:     "all",
		CanManage:      true,
		Page:           1,
		Folders:        []*db.ListStitchFoldersForUserRow{folder},
		Projects:       []*db.ListStitchProjectsRow{project},
	}
	body := renderStitchLibrary(t, view)
	listAt := strings.Index(body, `stitch-card-list`)
	if listAt < 0 {
		t.Fatal("library markup is missing a card list")
	}
	if strings.Index(body[listAt:], title) < 0 {
		t.Fatal("project title is not in the card list")
	}
	if strings.Contains(body, "overflow-x-auto") {
		t.Fatal("card list still opts into sideways scrolling")
	}
	if !strings.Contains(body, `class="stitch-folder-drawer-toggle stitch-tap-44" style="min-height:44px"`) {
		t.Fatal("folder control is missing a 44px tap target")
	}
}

func stitchFolderRow(id [16]byte, parent pgtype.UUID, name string, count int64) *db.ListStitchFoldersForUserRow {
	return &db.ListStitchFoldersForUserRow{
		ID:           pgtype.UUID{Bytes: id, Valid: true},
		ParentID:     parent,
		Name:         name,
		ProjectCount: count,
	}
}

func stitchArchiveRow(id [16]byte, owner pgtype.UUID, title string) *db.ListStitchProjectsRow {
	return &db.ListStitchProjectsRow{
		ID:        pgtype.UUID{Bytes: id, Valid: true},
		Title:     title,
		Format:    "mp4",
		Quality:   "high",
		CreatedBy: owner,
		UpdatedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
	}
}

func renderStitchLibrary(t *testing.T, view StitchLibraryView) string {
	t.Helper()
	var out bytes.Buffer
	if err := StitchLibrary(view).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	return html.UnescapeString(out.String())
}
