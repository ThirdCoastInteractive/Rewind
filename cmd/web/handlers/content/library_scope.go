package content

import (
	"context"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
)

// applyVideosPageScope sets the Videos shell scope before the grid request.
// A query scope is an explicit choice. Otherwise the last saved choice wins,
// and a user who has never chosen and owns nothing lands on the shared catalog.
func applyVideosPageScope(c echo.Context, dbc *db.DatabaseConnection, userID string, filters map[string]string) {
	if filters == nil {
		return
	}
	live, _ := c.Request().Context().Value(ctxkeys.LiveProduct).(bool)
	remembered := common.RememberedLibraryScope(c.Request().Context(), common.PrefVideosScope)
	explicit := ""
	if _, ok := c.QueryParams()["scope"]; ok {
		explicit = filters["scope"]
	}
	mineEmpty := false
	if !live && common.NormalizeLibraryScope(explicit) == "" && remembered == "" {
		mineEmpty = common.MineVideosEmpty(c.Request().Context(), dbc, userID)
	}
	scope, persist := common.ResolveLibraryScope(explicit, remembered, mineEmpty, live)
	filters["scope"] = scope
	if !persist {
		return
	}
	var id pgtype.UUID
	if err := id.Scan(strings.TrimSpace(userID)); err != nil {
		return
	}
	persistLibraryScope(c, dbc, id, common.PrefVideosScope, scope)
}

// stitchScopeChoice reports whether the owner query named a library scope.
// A specific user id is named but is not a Mine/Shared choice.
func stitchScopeChoice(userParam string) (explicit string, named bool) {
	switch strings.TrimSpace(userParam) {
	case "":
		return "", false
	case "me", "mine":
		return common.LibraryScopeMine, true
	case "all", "shared", "everyone":
		return common.LibraryScopeShared, true
	default:
		return "", true
	}
}

// resolveStitchListUser maps the owner query onto me or all.
// persist is mine or all when this request explicitly changes the saved choice.
func resolveStitchListUser(userParam, remembered string, mineEmpty bool) (next string, persist string) {
	explicit, named := stitchScopeChoice(userParam)
	if named && explicit == "" {
		return strings.TrimSpace(userParam), ""
	}
	scope, save := common.ResolveLibraryScope(explicit, remembered, mineEmpty, false)
	next = "me"
	if scope == common.LibraryScopeShared {
		next = "all"
	}
	if !named || !save {
		return next, ""
	}
	return next, scope
}

func stitchProjectsEmpty(ctx context.Context, dbc *db.DatabaseConnection, userID pgtype.UUID) bool {
	if dbc == nil || !userID.Valid {
		return false
	}
	var owned bool
	err := func() error {
		v, err := sqlcQueries(dbc).LibraryScopeStitchProjectsEmptyArgs(ctx, userID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&owned, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return false
	}
	return !owned
}

func persistLibraryScope(c echo.Context, dbc *db.DatabaseConnection, userID pgtype.UUID, key, scope string) {
	if dbc == nil {
		return
	}
	if err := common.SaveLibraryScope(c.Request().Context(), dbc.Queries(c.Request().Context()), userID, key, scope); err != nil {
		slog.Error("library scope was not saved", "key", key, "error", err)
	}
}

// stitchLibraryFolderUsers are the folder owners for the sidebar.
// A single-owner filter uses that owner. Everyone includes the viewer and
// every project owner, so the folder tree stays up while the list is shared.
func stitchLibraryFolderUsers(all bool, viewer, filter pgtype.UUID, owners []*db.ListStitchProjectOwnersRow) []pgtype.UUID {
	if !all {
		if filter.Valid {
			return []pgtype.UUID{filter}
		}
		return nil
	}
	out := make([]pgtype.UUID, 0, 1+len(owners))
	seen := map[[16]byte]struct{}{}
	add := func(id pgtype.UUID) {
		if !id.Valid {
			return
		}
		if _, ok := seen[id.Bytes]; ok {
			return
		}
		seen[id.Bytes] = struct{}{}
		out = append(out, id)
	}
	add(viewer)
	for _, owner := range owners {
		if owner != nil {
			add(owner.ID)
		}
	}
	return out
}
