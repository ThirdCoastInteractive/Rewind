package content

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wiki"
)

// HandleWikiSpecial serves GET /wiki/special and GET /wiki/special/:name.
func HandleWikiSpecial(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		ctx := c.Request().Context()
		store := wiki.NewForContext(dbc, ctx)
		name := strings.TrimSpace(c.Param("name"))
		if name == "" {
			q := strings.TrimSpace(c.QueryParam("q"))
			return templates.WikiSpecialIndex(username, q, wiki.SpecialDirectory(q)).Render(ctx, c.Response())
		}
		page, ok := wiki.SpecialByName(name)
		if !ok {
			return echo.NewHTTPError(http.StatusNotFound, "unknown special page")
		}
		switch page.Kind {
		case wiki.KindRandom:
			tree, slug, err := store.RandomPage(ctx)
			if errors.Is(err, wiki.ErrNotFound) {
				return echo.NewHTTPError(http.StatusNotFound, "The vault is empty.")
			}
			if err != nil {
				return err
			}
			return c.Redirect(http.StatusFound, wiki.PageURL(tree, slug))
		case wiki.KindStats:
			stats, err := store.SpecialStats(ctx)
			if err != nil {
				return err
			}
			return templates.WikiSpecialStats(username, page, stats).Render(ctx, c.Response())
		case wiki.KindReport, wiki.KindLookup:
			out, err := store.SpecialReport(ctx, name, wiki.SpecialInput{
				Tree:   c.QueryParam("tree"),
				From:   c.QueryParam("from"),
				Prefix: c.QueryParam("prefix"),
				Actor:  c.QueryParam("actor"),
				Slug:   c.QueryParam("slug"),
			})
			if err != nil {
				return err
			}
			return templates.WikiSpecialReport(username, wikiSpecialView(page, out)).Render(ctx, c.Response())
		default:
			return echo.NewHTTPError(http.StatusNotFound, "unknown special page")
		}
	}
}

func wikiSpecialView(page wiki.SpecialPage, out wiki.SpecialOutput) templates.WikiSpecialReportView {
	view := templates.WikiSpecialReportView{
		Page: page, Rows: out.Rows, Capped: out.Capped, Limit: out.Limit,
		Pending: out.Pending, Tree: out.Tree, Prefix: out.Prefix, Actor: out.Actor, Slug: out.Slug,
	}
	if out.NextFrom != "" {
		q := url.Values{}
		if out.Tree != "" {
			q.Set("tree", out.Tree)
		}
		q.Set("from", out.NextFrom)
		view.NextURL = wiki.SpecialURL(page.Name) + "?" + q.Encode()
	}
	return view
}
