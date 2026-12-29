package content

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wiki"
)

func loadNetworkWiki(ctx context.Context, q *db.Queries) ([]*db.WikiPage, []*db.WikiLink, error) {
	pages, err := q.ListWikiPages(ctx, &db.ListWikiPagesParams{TenantID: wiki.TenantFromContext(ctx)})
	if err != nil {
		return nil, nil, fmt.Errorf("wiki pages: %w", err)
	}
	rows, err := q.ListWikiLinks(ctx, wiki.TenantFromContext(ctx))
	if err != nil {
		return nil, nil, fmt.Errorf("wiki links: %w", err)
	}
	links := make([]*db.WikiLink, 0, len(rows))
	for _, row := range rows {
		links = append(links, &db.WikiLink{FromTree: row.FromTree, FromSlug: row.FromSlug, ToTree: row.ToTree, ToSlug: row.ToSlug})
	}
	return pages, links, nil
}

// HandleNetworkPage serves GET /network, listing harvested channel-to-channel edges.
func HandleNetworkPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		hanging := c.QueryParam("hanging") == "1"
		bundleID := strings.TrimSpace(c.QueryParam("bundle"))
		bundles, err := q.ListCreatorBundles(ctx)
		if err != nil {
			return err
		}
		var bundle pgtype.UUID
		if bundleID != "" {
			if err := bundle.Scan(bundleID); err != nil || !bundle.Valid {
				bundle = pgtype.UUID{}
				bundleID = ""
			}
		}
		if bundle.Valid {
			bundleID = bundle.String()
		}
		if c.QueryParam("results") != "1" && c.QueryParam("results") != "commenters" {
			return templates.Network(nil, bundles, bundleID, hanging, username, nil, nil, nil, nil, nil).Render(ctx, c.Response())
		}
		if c.QueryParam("results") == "commenters" {
			commenters, commenterEdges, err := loadNetworkCommenters(ctx, dbc, userID)
			if err != nil {
				return err
			}
			sse := datastar.NewSSE(c.Response(), c.Request())
			if err := sse.PatchElementTempl(templates.NetworkCommenterData(commenters, commenterEdges), datastar.WithSelectorID("network-commenter-graph-data")); err != nil {
				return err
			}
			return sse.PatchSignals([]byte(`{"networkCommenterLoading":false,"networkCommenterFailed":false}`))
		}
		edges, err := q.ListChannelEdges(ctx)
		if err != nil {
			return err
		}
		if bundle.Valid {
			members, err := q.ListCreatorBundleMembers(ctx, bundle)
			if err != nil {
				return err
			}
			allow := map[string]struct{}{}
			for _, m := range members {
				if m != nil {
					allow[m.ID.String()] = struct{}{}
				}
			}
			filtered := edges[:0]
			for _, e := range edges {
				if e == nil {
					continue
				}
				_, from := allow[e.FromCreatorID.String()]
				_, to := allow[e.ToCreatorID.String()]
				if from || to {
					filtered = append(filtered, e)
				}
			}
			edges = filtered
		}
		// Do not call ListNetworkChannels here. That query counts videos once
		// per channel, then the page drew every channel, including ones with
		// no connection. Edge rows already carry the channel and creator names.
		wikiPages, wikiLinks, err := loadNetworkWiki(ctx, q)
		if err != nil {
			return err
		}
		var commenters []templates.NetworkCommenter
		var commenterEdges []templates.NetworkCommenterEdge
		var channels []*db.ListNetworkChannelsRow
		if c.QueryParam("results") == "1" {
			sse := datastar.NewSSE(c.Response(), c.Request())
			if err := sse.PatchElementTempl(templates.NetworkData(edges, channels, wikiPages, wikiLinks, commenters, commenterEdges)); err != nil {
				return err
			}
			if err := sse.PatchSignals([]byte(`{"networkLoading":false,"networkFailed":false}`)); err != nil {
				return err
			}
			params := url.Values{}
			if bundleID != "" {
				params.Set("bundle", bundleID)
			}
			if hanging {
				params.Set("hanging", "1")
			}
			href := "/network"
			if len(params) > 0 {
				href += "?" + params.Encode()
			}
			encoded, _ := json.Marshal(href)
			return sse.ExecuteScript("window.RewindNetwork?.applied(" + string(encoded) + ")")
		}
		return templates.Network(edges, bundles, bundleID, hanging, username, channels, wikiPages, wikiLinks, commenters, commenterEdges).Render(ctx, c.Response())
	}
}
