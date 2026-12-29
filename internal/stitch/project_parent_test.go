package stitch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func parentTestID(b byte) pgtype.UUID {
	var id pgtype.UUID
	id.Bytes[15] = b
	id.Valid = true
	return id
}

func TestSetParentRejectsSelf(t *testing.T) {
	project := parentTestID(1)
	err := (*Store)(nil).SetParent(context.Background(), project, project, &project)
	if !errors.Is(err, ErrSelfParent) {
		t.Fatalf("self parent: %v", err)
	}
	other := parentTestID(2)
	if err := validateParentLink(project, &other); err != nil {
		t.Fatal(err)
	}
	if err := validateParentLink(project, nil); err != nil {
		t.Fatalf("nil parent: %v", err)
	}
	invalid := pgtype.UUID{}
	if err := validateParentLink(project, &invalid); !errors.Is(err, errParentIDInvalid) {
		t.Fatalf("invalid parent: %v", err)
	}
}

func TestParentMustShareOwner(t *testing.T) {
	owner := parentTestID(1)
	if err := parentOwnedBy(owner, owner, true); err != nil {
		t.Fatal(err)
	}
	if err := parentOwnedBy(owner, parentTestID(2), true); !errors.Is(err, ErrParentNotFound) {
		t.Fatalf("other owner: %v", err)
	}
	if err := parentOwnedBy(owner, owner, false); !errors.Is(err, ErrParentNotFound) {
		t.Fatalf("missing parent: %v", err)
	}
}

func TestYouTubeVideoIDNullClears(t *testing.T) {
	got, err := NormalizeYouTubeVideoID(nil)
	if err != nil || got != nil {
		t.Fatalf("nil: %#v %v", got, err)
	}
	empty := ""
	got, err = NormalizeYouTubeVideoID(&empty)
	if err != nil || got != nil {
		t.Fatalf("empty: %#v %v", got, err)
	}
	project := parentTestID(3)
	err = (*Store)(nil).SetYouTubeID(context.Background(), project, project, nil)
	if !errors.Is(err, errStoreUnavailable) {
		t.Fatalf("nil clear should pass validation then fail closed: %v", err)
	}
	err = (*Store)(nil).SetYouTubeID(context.Background(), project, project, &empty)
	if !errors.Is(err, errStoreUnavailable) {
		t.Fatalf("empty clear should pass validation then fail closed: %v", err)
	}
	spaced := "abc def"
	if _, err := NormalizeYouTubeVideoID(&spaced); !errors.Is(err, errYouTubeWhitespace) {
		t.Fatalf("whitespace: %v", err)
	}
	bad := "abc*"
	if _, err := NormalizeYouTubeVideoID(&bad); !errors.Is(err, errYouTubeVideoIDChar) {
		t.Fatalf("charset: %v", err)
	}
	ok := "dQw4w9WgXcQ"
	got, err = NormalizeYouTubeVideoID(&ok)
	if err != nil || got == nil || *got != ok {
		t.Fatalf("typical id: %#v %v", got, err)
	}
}

func TestParentLinkSQL(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "db", "sql", "queries", "hand_internal_stitch_project_parent.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sqlText := string(raw)
	if !strings.Contains(sqlText, "parent_project_id") || !strings.Contains(sqlText, "created_by") {
		t.Fatal(sqlText)
	}
	if !strings.Contains(sqlText, "youtube_video_id") || !strings.Contains(sqlText, "FOR UPDATE") {
		t.Fatal(sqlText)
	}
}

func TestStitchProjectParentMigration(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	path := filepath.Join(filepath.Dir(file), "..", "db", "sql", "migrations", "00161_stitch_project_parent_youtube.sql")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"-- +goose Up",
		"-- +goose Down",
		"parent_project_id UUID NULL REFERENCES stitch_projects(id) ON DELETE SET NULL",
		"youtube_video_id TEXT NULL",
		"CREATE INDEX idx_stitch_projects_parent_project_id ON stitch_projects (parent_project_id)",
		"DROP INDEX IF EXISTS idx_stitch_projects_parent_project_id",
		"DROP COLUMN IF EXISTS youtube_video_id",
		"DROP COLUMN IF EXISTS parent_project_id",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("migration missing %s", want)
		}
	}
	for _, banned := range []string{"17d382cb", "5d9c57eb", "e11a23c5", "UPDATE stitch_projects", "INSERT INTO stitch_projects"} {
		if strings.Contains(text, banned) {
			t.Fatalf("migration must not backfill or hard-code example ids: %s", banned)
		}
	}
}
