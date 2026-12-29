package stitch

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func testUUID(t *testing.T) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestActingOwnerID(t *testing.T) {
	owner := testUUID(t)
	editor := testUUID(t)
	stranger := testUUID(t)

	t.Run("owner is the acting owner", func(t *testing.T) {
		got, err := ActingOwnerID(owner, owner, false, false)
		if err != nil || !sameID(got, owner) {
			t.Fatalf("owner: got %v err %v", got, err)
		}
	})
	t.Run("editor resolved to owner", func(t *testing.T) {
		got, err := ActingOwnerID(editor, owner, true, false)
		if err != nil || !sameID(got, owner) {
			t.Fatalf("editor: got %v err %v", got, err)
		}
	})
	t.Run("admin acts as creator", func(t *testing.T) {
		got, err := ActingOwnerID(stranger, owner, false, true)
		if err != nil || !sameID(got, owner) {
			t.Fatalf("admin: got %v err %v", got, err)
		}
	})
	t.Run("non-grant denied", func(t *testing.T) {
		if _, err := ActingOwnerID(stranger, owner, false, false); !errors.Is(err, ErrNotFound) {
			t.Fatalf("stranger: %v", err)
		}
		if _, err := ActingOwnerID(pgtype.UUID{}, owner, true, true); !errors.Is(err, ErrNotFound) {
			t.Fatalf("invalid viewer: %v", err)
		}
		if _, err := ActingOwnerID(stranger, pgtype.UUID{}, false, true); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing creator: %v", err)
		}
	})
}

func TestAdminEditorReadOnly(t *testing.T) {
	owner := testUUID(t)
	admin := testUUID(t)
	stranger := testUUID(t)

	if EditorReadOnly(admin, owner, false, true) {
		t.Fatal("admin is read-only")
	}
	if EditorReadOnly(owner, owner, false, false) {
		t.Fatal("owner is read-only")
	}
	if EditorReadOnly(stranger, owner, true, false) {
		t.Fatal("grant is read-only")
	}
	if !EditorReadOnly(stranger, owner, false, false) {
		t.Fatal("stranger can edit")
	}
}

func TestViewOwnerID(t *testing.T) {
	owner := testUUID(t)
	viewer := testUUID(t)

	t.Run("editors and admins resolve to the creator", func(t *testing.T) {
		for _, tc := range []struct {
			name                         string
			editor, admin, enforce, same bool
		}{
			{name: "owner", enforce: true},
			{name: "grant", editor: true, enforce: true},
			{name: "admin", admin: true, enforce: true},
		} {
			got, err := ViewOwnerID(owner, owner, tc.editor, tc.admin, tc.enforce, tc.same)
			if tc.name != "owner" {
				got, err = ViewOwnerID(viewer, owner, tc.editor, tc.admin, tc.enforce, tc.same)
			}
			if err != nil || !sameID(got, owner) {
				t.Fatalf("%s: got %v err %v", tc.name, got, err)
			}
		}
	})
	t.Run("same workspace is view-only and not missing", func(t *testing.T) {
		got, err := ViewOwnerID(viewer, owner, false, false, true, true)
		if err != nil || !sameID(got, owner) {
			t.Fatalf("workspace viewer: got %v err %v", got, err)
		}
		if !EditorReadOnly(viewer, owner, false, false) {
			t.Fatal("workspace viewer can edit")
		}
	})
	t.Run("other workspace is access denial", func(t *testing.T) {
		if _, err := ViewOwnerID(viewer, owner, false, false, true, false); !errors.Is(err, ErrNoAccess) {
			t.Fatalf("foreign workspace: %v", err)
		}
	})
	t.Run("unenforced workspace can look", func(t *testing.T) {
		got, err := ViewOwnerID(viewer, owner, false, false, false, false)
		if err != nil || !sameID(got, owner) {
			t.Fatalf("oss viewer: got %v err %v", got, err)
		}
	})
	t.Run("missing creator stays not found", func(t *testing.T) {
		if _, err := ViewOwnerID(viewer, pgtype.UUID{}, false, false, false, true); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing creator: %v", err)
		}
	})
	t.Run("invalid viewer is not a missing project", func(t *testing.T) {
		if _, err := ViewOwnerID(pgtype.UUID{}, owner, false, false, false, true); !errors.Is(err, ErrNoAccess) {
			t.Fatalf("invalid viewer: %v", err)
		}
	})
}

func TestClassifyOpenAndPreview(t *testing.T) {
	if state, msg := ClassifyOpen(false, nil); state != OpenMissing || !strings.Contains(msg, "missing") || strings.Contains(msg, "stitch project not found") {
		t.Fatalf("missing: %s %q", state, msg)
	}
	state, msg := ClassifyOpen(true, ErrNotFound)
	if state != OpenNoAccess || !strings.Contains(msg, "do not have access") || strings.Contains(msg, "missing") || strings.Contains(msg, "stitch project not found") {
		t.Fatalf("not found sentinel: %s %q", state, msg)
	}
	state, msg = ClassifyOpen(true, ErrNoAccess)
	if state != OpenNoAccess || !strings.Contains(msg, "do not have access") {
		t.Fatalf("no access: %s %q", state, msg)
	}
	state, msg = ClassifyOpen(true, errors.New("video abc is unavailable"))
	if state != OpenError || msg != "video abc is unavailable" {
		t.Fatalf("safe detail: %s %q", state, msg)
	}
	state, msg = ClassifyOpen(true, errors.New("SQLSTATE 23505 secret"))
	if state != OpenError || msg != "The stitch project could not be loaded." || strings.Contains(msg, "secret") || strings.Contains(msg, "SQLSTATE") {
		t.Fatalf("hidden detail: %s %q", state, msg)
	}
	if state, msg = ClassifyOpen(true, nil); state != OpenOK || msg != "" {
		t.Fatalf("open: %s %q", state, msg)
	}

	if message, clear := PreviewClientMessage(ErrNotFound); clear || message != "" || strings.Contains(message, "stitch project not found") {
		t.Fatalf("preview not found: clear %v %q", clear, message)
	}
	if message, clear := PreviewClientMessage(nil); clear || message != "" {
		t.Fatalf("preview ok: clear %v %q", clear, message)
	}
	message, clear := PreviewClientMessage(errors.New("preview source video has no usable probe dimensions"))
	if !clear || message != "preview source video has no usable probe dimensions" {
		t.Fatalf("preview detail: clear %v %q", clear, message)
	}
	message, clear = PreviewClientMessage(&pgconn.PgError{Code: "57014", Message: "canceling statement due to user request"})
	if !clear || message != "The preview could not be loaded." || strings.Contains(message, "canceling") {
		t.Fatalf("preview database: clear %v %q", clear, message)
	}
}

func TestValidateEditorGrantTarget(t *testing.T) {
	owner := testUUID(t)
	editor := testUUID(t)
	other := testUUID(t)

	t.Run("cannot grant yourself", func(t *testing.T) {
		if err := ValidateEditorGrantTarget(owner, owner, owner); err == nil {
			t.Fatal("owner granted themselves")
		}
		if err := ValidateEditorGrantTarget(editor, owner, editor); err == nil {
			t.Fatal("caller granted themselves")
		}
	})
	t.Run("cannot grant the owner", func(t *testing.T) {
		if err := ValidateEditorGrantTarget(editor, owner, owner); err == nil {
			t.Fatal("granted the project owner")
		}
	})
	t.Run("can grant another user", func(t *testing.T) {
		if err := ValidateEditorGrantTarget(owner, owner, other); err != nil {
			t.Fatal(err)
		}
	})
}
