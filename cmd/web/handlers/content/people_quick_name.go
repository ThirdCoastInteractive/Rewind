package content

import (
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/people"
)

// The caller authenticates and authorizes the source before entering this flow.
func handlePersonQuickName(c echo.Context, dbc *db.DatabaseConnection, id pgtype.UUID) error {
	name, err := normalizePersonName(c.FormValue("name"))
	patch := func(notice string, matches []templates.PersonDirectory) error {
		common.SetSSEHeaders(c)
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonQuickName(id.String(), c.FormValue("name"), notice, matches))
	}
	if err != nil {
		return patch(err.Error(), nil)
	}
	ctx := c.Request().Context()
	rows, err := sqlcQueries(dbc.Pool).PeopleQuickNameHandlePersonQuickNameArgs(ctx, name, id)
	if err != nil {
		return patch("Could not check existing names. Try again.", nil)
	}
	var matches []templates.PersonDirectory
	for _, sqlcRow := range rows {
		var person templates.PersonDirectory
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&person.ID, sqlcRow.PID); err != nil {
				return err
			}
			if err := sqlcAssign(&person.Name, sqlcRow.Name); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			break
		}
		matches = append(matches, person)
	}
	if err != nil {
		return patch("Could not check existing names. Try again.", nil)
	}
	// Do not expose or offer a merge into a person outside the writable library.
	for _, match := range matches {
		if err := authorizeBatchMergePeople(c, dbc, common.ActorFrom(c), []string{id.String()}, match.ID); err != nil {
			return patch("This name belongs to a person unavailable in this library.", nil)
		}
	}
	target := strings.TrimSpace(c.FormValue("merge_target"))
	store := people.NewStore(dbc)
	if target != "" {
		for _, match := range matches {
			if match.ID != target {
				continue
			}
			if _, err := store.MergePeople(ctx, id.String(), target, false); err != nil {
				return patch("Could not merge these people. Try again.", matches)
			}
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonQuickNameSaved(id.String(), target, match.Name, true))
		}
		return patch("The matching person changed. Check the name again.", nil)
	}
	if len(matches) > 0 {
		return patch("Already exists. Merge this person and their saved appearances into the existing person? Edit the name above to cancel.", matches)
	}
	if _, err := store.Update(ctx, id.String(), &name, nil, false); err != nil {
		return patch("Could not save this name. Try again.", nil)
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonQuickNameSaved(id.String(), id.String(), name, false))
}
