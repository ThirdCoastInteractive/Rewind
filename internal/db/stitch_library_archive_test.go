package db

import (
	"strings"
	"testing"
)

func TestStitchLibraryListHidesArchived(t *testing.T) {
	if !strings.Contains(listStitchProjects, "p.archived_at IS NULL") || !strings.Contains(listStitchProjects, "$5::bool") {
		t.Fatal("owned stitch list must hide archived projects unless include_archived is set")
	}
	if !strings.Contains(listStitchEditorProjectsForLibraryQuery, "p.archived_at IS NULL") || !strings.Contains(listStitchEditorProjectsForLibraryQuery, "$7::bool") {
		t.Fatal("shared stitch list must hide archived projects unless include_archived is set")
	}
}
