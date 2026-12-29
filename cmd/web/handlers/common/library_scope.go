package common

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

const (
	// LibraryScopeMine is the signed-in user's own list.
	LibraryScopeMine = "mine"
	// LibraryScopeShared is the shared catalog (Videos "Shared library", Stitch "Everyone").
	LibraryScopeShared = "all"

	// PrefVideosScope is the last Videos list scope in user_interface_preferences.
	PrefVideosScope = "videos_scope"
	// PrefStitchScope is the last Stitch list scope in user_interface_preferences.
	PrefStitchScope = "stitch_scope"
)

// NormalizeLibraryScope returns mine, all, or "" when raw is not a library choice.
func NormalizeLibraryScope(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "mine", "me":
		return LibraryScopeMine
	case "all", "shared", "everyone":
		return LibraryScopeShared
	default:
		return ""
	}
}

// ResolveLibraryScope picks the list to open.
// explicit is this request's choice; blank means the request did not name one.
// remembered is the last saved choice; blank means this user has never chosen.
// mineEmpty is true when the user owns nothing in this list.
// Live always opens the workspace list and does not record a personal choice.
// persist is true only for an explicit choice that differs from the saved one.
func ResolveLibraryScope(explicit, remembered string, mineEmpty, live bool) (scope string, persist bool) {
	if live {
		return LibraryScopeShared, false
	}
	remembered = NormalizeLibraryScope(remembered)
	if chosen := NormalizeLibraryScope(explicit); chosen != "" {
		return chosen, chosen != remembered
	}
	if remembered != "" {
		return remembered, false
	}
	if mineEmpty {
		return LibraryScopeShared, false
	}
	return LibraryScopeMine, false
}

// RememberedLibraryScope reads one saved library scope from the request preferences.
func RememberedLibraryScope(ctx context.Context, key string) string {
	prefs, _ := ctx.Value(ctxkeys.InterfacePreferences).(map[string]any)
	if prefs == nil {
		return ""
	}
	raw, _ := prefs[key].(string)
	return NormalizeLibraryScope(raw)
}

// SaveLibraryScope merges one library scope into the existing preference row.
func SaveLibraryScope(ctx context.Context, q *db.Queries, userID pgtype.UUID, key, scope string) error {
	scope = NormalizeLibraryScope(scope)
	if scope == "" || q == nil || !userID.Valid || strings.TrimSpace(key) == "" {
		return nil
	}
	raw, err := json.Marshal(map[string]string{key: scope})
	if err != nil {
		return err
	}
	if err := q.MergeInterfacePreferences(ctx, &db.MergeInterfacePreferencesParams{UserID: userID, Preferences: raw}); err != nil {
		return err
	}
	if prefs, ok := ctx.Value(ctxkeys.InterfacePreferences).(map[string]any); ok && prefs != nil {
		prefs[key] = scope
	}
	return nil
}

// MineVideosEmpty reports whether the user has no active Mine memberships.
// A lookup failure keeps the historical Mine default.
func MineVideosEmpty(ctx context.Context, dbc *db.DatabaseConnection, userID string) bool {
	if dbc == nil {
		return false
	}
	var id pgtype.UUID
	if err := id.Scan(strings.TrimSpace(userID)); err != nil || !id.Valid {
		return false
	}
	var saved bool
	err := func() error {
		v, err := sqlcQueries(dbc).LibraryScopeMineVideosEmptyArgs(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&saved, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return false
	}
	return !saved
}
