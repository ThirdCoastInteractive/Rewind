package content

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wiki"
)

func networkMembers(channels []*db.ListNetworkChannelsRow, node string) ([]*db.ListNetworkChannelsRow, []pgtype.UUID) {
	members := []*db.ListNetworkChannelsRow{}
	ids := []pgtype.UUID{}
	for _, ch := range channels {
		if ch.ID.String() == node || (ch.CreatorID.Valid && "creator:"+ch.CreatorID.String() == node) {
			members = append(members, ch)
			ids = append(ids, ch.ID)
		}
	}
	return members, ids
}

func HandleNetworkInspect(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		node := c.QueryParam("node")
		if strings.HasPrefix(node, "commenter:") {
			var commenterID pgtype.UUID
			if err := commenterID.Scan(strings.TrimPrefix(node, "commenter:")); err != nil || !commenterID.Valid {
				return echo.NewHTTPError(404, "Unknown commenter")
			}
			detail, err := loadNetworkCommenterInspector(ctx, dbc, commenterID, userID)
			if err != nil {
				if db.IsUndefinedColumnErr(err) {
					return echo.NewHTTPError(404, "Commenters are not available yet")
				}
				if !errors.Is(err, pgx.ErrNoRows) {
					slog.Error("failed to load commenter inspector", "error", err, "commenter_id", commenterID.String())
				}
				return echo.NewHTTPError(404, "Unknown commenter")
			}
			return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.NetworkCommenterInspector(*detail))
		}
		channels, err := q.ListNetworkChannels(ctx)
		if err != nil {
			return err
		}
		members, _ := networkMembers(channels, node)
		creators, err := q.ListCreators(ctx)
		if err != nil {
			return err
		}
		title := ""
		creatorID := ""
		if strings.HasPrefix(node, "creator:") {
			creatorID = strings.TrimPrefix(node, "creator:")
		}
		if len(members) > 0 {
			title = members[0].Uploader
			if members[0].CreatorID.Valid {
				if creatorID == "" {
					creatorID = members[0].CreatorID.String()
				}
				if strings.HasPrefix(node, "creator:") {
					title = members[0].CreatorName
				}
			}
		}
		if title == "" && creatorID != "" {
			for _, cr := range creators {
				if cr != nil && cr.ID.String() == creatorID {
					title = cr.Name
					break
				}
			}
		}
		if len(members) == 0 && creatorID == "" {
			return echo.NewHTTPError(404, "Unknown channel or creator")
		}
		if title == "" {
			title = node
		}
		vaultPages := loadNetworkVault(ctx, dbc, creatorID, members)
		homeTree, homeSlug := networkVaultHome(node, title, creatorID, members)
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.NetworkInspector(node, title, creatorID, members, channels, creators, vaultPages, homeTree, homeSlug))
	}
}

func HandleNetworkContext(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		channels, err := q.ListNetworkChannels(ctx)
		if err != nil {
			return err
		}
		_, ids := networkMembers(channels, c.QueryParam("node"))
		if len(ids) == 0 {
			return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.NetworkContexts(nil))
		}
		query := strings.TrimSpace(c.QueryParam("q"))
		if len(query) > 300 {
			return echo.NewHTTPError(400, "Search is too long")
		}
		rows, err := q.ListNetworkContext(ctx, &db.ListNetworkContextParams{ChannelIds: ids, Query: query})
		if err != nil {
			return err
		}
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.NetworkContexts(rows))
	}
}

var xHandlePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{1,15}$`)

func networkXHandle(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if strings.Contains(value, "://") || strings.HasPrefix(value, "x.com/") || strings.HasPrefix(value, "twitter.com/") {
		if !strings.Contains(value, "://") {
			value = "https://" + value
		}
		u, err := url.Parse(value)
		if err != nil {
			return "", errors.New("invalid X profile URL")
		}
		host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		if (u.Scheme != "https" && u.Scheme != "http") || (host != "x.com" && host != "twitter.com") || u.User != nil || u.Port() != "" {
			return "", errors.New("use an x.com or twitter.com profile URL")
		}
		value = strings.Trim(u.Path, "/")
	}
	value = strings.TrimPrefix(value, "@")
	if !xHandlePattern.MatchString(value) {
		return "", errors.New("use an X handle or profile URL, not a post URL")
	}
	value = strings.ToLower(value)
	switch value {
	case "home", "explore", "search", "i", "intent", "share", "hashtag", "settings", "compose", "messages", "notifications":
		return "", errors.New("this is an X navigation page, not an account")
	}
	return value, nil
}

func HandleNetworkGroup(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(
			templates.NetworkIdentityStatus("Review channel matches in Creators: /creators"),
		)
	}
}

func HandleNetworkUnlink(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(
			templates.NetworkIdentityStatus("Manage channel membership in Creators: /creators"),
		)
	}
}

func loadNetworkVault(ctx context.Context, dbc *db.DatabaseConnection, creatorID string, members []*db.ListNetworkChannelsRow) []wiki.Page {
	store := wikiStore(dbc)
	seen := map[string]bool{}
	var out []wiki.Page
	add := func(pages []wiki.Page) {
		for _, p := range pages {
			key := p.Tree + "/" + p.Slug
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, p)
		}
	}
	if creatorID != "" {
		var id pgtype.UUID
		if err := id.Scan(creatorID); err == nil && id.Valid {
			pages, _ := store.PagesForCreator(ctx, id)
			add(pages)
		}
	}
	for _, ch := range members {
		if ch == nil {
			continue
		}
		pages, _ := store.PagesForChannel(ctx, ch.ID)
		add(pages)
	}
	return out
}

func networkVaultHome(node, title, creatorID string, members []*db.ListNetworkChannelsRow) (tree, slug string) {
	if creatorID != "" {
		name := title
		if !strings.HasPrefix(node, "creator:") && len(members) > 0 && members[0].CreatorName != "" {
			name = members[0].CreatorName
		}
		return wiki.TreeCreator, wiki.SlugFromName(name)
	}
	if len(members) == 1 {
		return wiki.TreeChannel, wiki.SlugFromName(members[0].Uploader)
	}
	return wiki.TreeCreator, wiki.SlugFromName(title)
}

func patchNetworkIdentity(c echo.Context, dbc *db.DatabaseConnection, message string) error {
	ctx := c.Request().Context()
	q := dbc.Queries(ctx)
	channels, err := q.ListNetworkChannels(ctx)
	if err != nil {
		return err
	}
	edges, err := q.ListChannelEdges(ctx)
	if err != nil {
		return err
	}
	// Keep a selected creator bundle scoped after an identity mutation.
	if ref, e := url.Parse(c.Request().Referer()); e == nil && ref.Query().Get("bundle") != "" {
		var bundle pgtype.UUID
		if e = bundle.Scan(ref.Query().Get("bundle")); e == nil && bundle.Valid {
			members, e := q.ListCreatorBundleMembers(ctx, bundle)
			if e != nil {
				return e
			}
			allowed := map[string]bool{}
			for _, m := range members {
				allowed[m.ID.String()] = true
			}
			scopedEdges := edges[:0]
			channelIDs := map[string]bool{}
			for _, edge := range edges {
				if allowed[edge.FromCreatorID.String()] || allowed[edge.ToCreatorID.String()] {
					scopedEdges = append(scopedEdges, edge)
					channelIDs[edge.FromChannelID.String()] = true
					channelIDs[edge.ToChannelID.String()] = true
				}
			}
			edges = scopedEdges
			scopedChannels := channels[:0]
			for _, ch := range channels {
				if allowed[ch.CreatorID.String()] || channelIDs[ch.ID.String()] {
					scopedChannels = append(scopedChannels, ch)
				}
			}
			channels = scopedChannels
		}
	}
	wikiPages, wikiLinks, err := loadNetworkWiki(ctx, q)
	if err != nil {
		return err
	}
	commenters, commenterEdges, err := loadNetworkCommenters(ctx, dbc, pgtype.UUID{})
	if err != nil {
		return err
	}
	sse := datastar.NewSSE(c.Response(), c.Request())
	if err = sse.PatchElementTempl(templates.NetworkData(edges, channels, wikiPages, wikiLinks, commenters, commenterEdges), datastar.WithModeReplace()); err != nil {
		return err
	}
	return sse.PatchElementTempl(templates.NetworkIdentityStatus(message))
}
