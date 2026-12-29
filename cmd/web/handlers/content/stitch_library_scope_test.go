package content

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestEveryoneFolderSidebarIncludesViewerAndOwners(t *testing.T) {
	viewer := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	got := stitchLibraryFolderUsers(true, viewer, pgtype.UUID{}, []*db.ListStitchProjectOwnersRow{
		{ID: other},
		{ID: viewer},
	})
	if len(got) != 2 || got[0] != viewer || got[1] != other {
		t.Fatalf("everyone folders %#v", got)
	}
	mine := stitchLibraryFolderUsers(false, viewer, viewer, nil)
	if len(mine) != 1 || mine[0] != viewer {
		t.Fatalf("mine folders %#v", mine)
	}
}

func TestNewUserWithNoStitchProjectsLandsOnShared(t *testing.T) {
	next, persist := resolveStitchListUser("", "", true)
	if next != "all" || persist != "" {
		t.Fatalf("new empty mine next=%s persist=%s", next, persist)
	}
}

func TestChoosingStitchMinePersistsAcrossReloads(t *testing.T) {
	next, persist := resolveStitchListUser("me", "", true)
	if next != "me" || persist != "mine" {
		t.Fatalf("choose next=%s persist=%s", next, persist)
	}
	next, persist = resolveStitchListUser("", persist, true)
	if next != "me" || persist != "" {
		t.Fatalf("reload next=%s persist=%s", next, persist)
	}
}

func TestStitchScopeLeavesAnotherOwnerAlone(t *testing.T) {
	const owner = "22222222-2222-2222-2222-222222222222"
	next, persist := resolveStitchListUser(owner, "", true)
	if next != owner || persist != "" {
		t.Fatalf("other owner next=%s persist=%s", next, persist)
	}
}

func TestStitchRememberedSharedStaysShared(t *testing.T) {
	next, persist := resolveStitchListUser("", "all", false)
	if next != "all" || persist != "" {
		t.Fatalf("remembered shared next=%s persist=%s", next, persist)
	}
}
