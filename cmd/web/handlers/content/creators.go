package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/catalog"
	"thirdcoast.systems/rewind/internal/creatorlink"
	"thirdcoast.systems/rewind/internal/creators"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

// HandleCreatorsPage serves GET /creators, listing standalone channels and grouped identities.
func HandleCreatorsPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		ctx := c.Request().Context()
		options := creators.ListOptions{Query: c.QueryParam("q"), Kind: c.QueryParam("kind"), Sort: c.QueryParam("sort"), Page: 1}
		if options.Kind == "" {
			options.Kind = "all"
		}
		if options.Sort == "" {
			options.Sort = "videos"
		}
		if n, parseErr := strconv.Atoi(c.QueryParam("page")); parseErr == nil && n > 0 {
			options.Page = n
		}
		// The directory loads its rows through scoped SSE patches. Candidate
		// deep links retain eager snapshots for their initial review state.
		if c.QueryParam("candidate") == "" {
			page := creators.Page{Options: options, Page: options.Page}
			return templates.CreatorsManagement(page, username, nil, nil, "", "", "", false, c.QueryParam("tab")).Render(ctx, c.Response())
		}
		page, err := creators.New(dbc).List(ctx, options)
		if err != nil {
			slog.Error("failed to list creator management entries", "error", err)
			return echo.NewHTTPError(500, "could not load creator management")
		}
		suggestions, err := creatorlink.ListFromChannels(ctx, dbc, page.Channels)
		if err != nil {
			slog.Error("failed to list exact creator suggestions", "error", err)
			suggestions = nil
		}
		var candidate *creatorlink.Candidate
		candidateKey := c.QueryParam("candidate")
		var selected []creators.Selection
		targetID, targetUpdatedAt, creatorName := "", "", ""
		if candidateKey != "" {
			for i := range suggestions {
				if suggestions[i].Key == candidateKey {
					candidate = &suggestions[i]
					break
				}
			}
			if candidate != nil {
				creatorName = candidate.Name
				for _, channel := range candidate.Channels {
					selected = append(selected, creators.Selection{ID: channel.ID, CreatorID: channel.CreatorID, UpdatedAt: channel.UpdatedAt})
				}
				for _, group := range page.Groups {
					if group.ID == candidate.CreatorID {
						targetID, targetUpdatedAt = group.ID, group.UpdatedAt
						break
					}
				}
			}
		}
		return templates.CreatorsManagement(page, username, suggestions, selected, targetID, targetUpdatedAt, creatorName, candidate != nil, c.QueryParam("tab")).Render(ctx, c.Response())
	}
}

// HandleCreatorLegacyRedirect sends retired creator wizards and bundle URLs to management.
func HandleCreatorLegacyRedirect() echo.HandlerFunc {
	return func(c echo.Context) error { return c.Redirect(302, "/creators") }
}

// HandleCreatorCatalog starts or refreshes catalogs for every linked channel.
func HandleCreatorCatalog(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		creatorID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if _, err := catalog.IndexCreator(c.Request().Context(), dbc.Queries(c.Request().Context()), creatorID, userID, c.FormValue("refresh") == "true"); err != nil {
			slog.Error("failed to create creator catalog crawls", "error", err, "creator_id", creatorID)
			return echo.NewHTTPError(500, "could not start creator catalog")
		}
		return c.Redirect(302, "/creators/"+creatorID.String())
	}
}

// HandleCreatorCreate is retired; grouping changes use the shared creators service.
func HandleCreatorCreate(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return HandleCreatorLegacyRedirect()
}

// HandleCreatorViewPage serves GET /creators/:id, showing member channels and autopsy signals.
func HandleCreatorViewPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		creator, err := q.GetCreator(ctx, id)
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		episodePage := creatorEpisodePage(c.QueryParam("episodes_page"))
		tenantID := creatorRequestTenant(c)
		episodes, episodeMore, episodeErr := loadCreatorEpisodes(ctx, q, id, tenantID, episodePage)
		if episodeErr != nil {
			slog.Warn("list creator show episodes", "error", episodeErr, "creator_id", id)
			episodes, episodeMore = nil, false
		}
		channels, err := q.ListChannelsByCreator(ctx, id)
		if err != nil {
			slog.Error("failed to list creator channels", "error", err, "creator_id", id)
			channels = nil
		}
		if c.Request().Header.Get("X-Rewind-Creator-Desk") == "true" {
			if err != nil {
				common.SetSSEHeaders(c)
				sse := datastar.NewSSE(c.Response().Writer, c.Request())
				return sse.ExecuteScript("window.RewindCreatorDesk?.failed(\"Channels could not load. Try the filter again.\")")
			}
			desk, _ := loadCreatorDesk(c, dbc, creator, channels)
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			common.SetSSEHeaders(c)
			if desk.LoadError != "" {
				message, _ := json.Marshal(desk.LoadError)
				return sse.ExecuteScript(fmt.Sprintf("window.RewindCreatorDesk?.failed(%s)", message))
			}
			if err := sse.PatchElementTempl(templates.CreatorDeskTabs(desk), datastar.WithSelectorID("creator-desk-tabs")); err != nil {
				return err
			}
			if c.Request().Header.Get("X-Rewind-Creator-Tab") != desk.Tab || (desk.Tab != "search" && desk.Tab != "decline") {
				if err := sse.PatchElementTempl(templates.CreatorDeskPanel(desk), datastar.WithSelectorID("creator-desk-panel")); err != nil {
					return err
				}
			} else if desk.Tab == "search" {
				if err := sse.PatchElementTempl(templates.CreatorDeskSearchForm(desk), datastar.WithSelectorID("creator-desk-search-form")); err != nil {
					return err
				}
			}
			if c.Request().Header.Get("X-Rewind-Creator-Tab") == desk.Tab && (desk.Tab == "search" || desk.Tab == "decline") {
				if desk.Tab == "decline" {
					if err := sse.PatchElementTempl(templates.CreatorDeskDeclineResults(desk), datastar.WithSelectorID("creator-desk-results")); err != nil {
						return err
					}
				} else {
					if err := sse.PatchElementTempl(templates.CreatorDeskSearchResults(desk), datastar.WithSelectorID("creator-desk-results")); err != nil {
						return err
					}
				}
			}
			if err := sse.PatchElementTempl(templates.CreatorDeskTotals(desk), datastar.WithSelectorID("creator-desk-totals")); err != nil {
				return err
			}
			query := c.Request().URL.Query()
			query.Del("datastar")
			href := c.Request().URL.Path
			if encoded := query.Encode(); encoded != "" {
				href += "?" + encoded
			}
			path, _ := json.Marshal(href)
			return sse.ExecuteScript(fmt.Sprintf("window.RewindCreatorDesk?.applied(%s)", path))
		}
		var edges []*db.ListChannelEdgesForCreatorRow
		if elist, err := q.ListChannelEdgesForCreator(ctx, id); err != nil {
			slog.Error("failed to list creator network edges", "error", err, "creator_id", id)
		} else {
			edges = elist
		}
		desk, report := loadCreatorDesk(c, dbc, creator, channels)
		crawls, err := q.ListCatalogCrawlsForCreator(ctx, id)
		if err != nil {
			slog.Error("failed to list creator catalog crawls", "error", err, "creator_id", id)
			crawls = nil
		}
		bundles, err := q.ListBundlesForCreator(ctx, id)
		if err != nil {
			slog.Error("failed to list creator bundles", "error", err, "creator_id", id)
			bundles = nil
		}
		vaultPages, _ := wikiStore(dbc).PagesForCreator(ctx, id)
		vaultPages = decorateWikiPages(vaultPages, wikiClipLookup(ctx, dbc))
		hosts := loadCreatorHosts(ctx, dbc, id)
		admin := runtimecfg.RequireAdmin(ctx, dbc, userID) == nil
		link := templates.CreatorEpisodeLink{Page: episodePage}
		link.SourceChannels, err = showTitleSourceChannels(c, q, tenantID)
		if err != nil {
			slog.Warn("list title match source channels", "error", err)
			link.Notice, link.Error = "Could not load source channels.", true
		} else if len(channels) == 1 && containsChannel(link.SourceChannels, channels[0].ID) {
			link.ChannelID = channels[0].ID.String()
		}
		return templates.CreatorView(creator, channels, edges, report, crawls, bundles, vaultPages, desk, hosts, episodes, episodePage, episodeMore, username, link, admin).Render(ctx, c.Response())
	}
}

const creatorEpisodePageSize = 20

func creatorEpisodePage(raw string) int {
	page := 1
	if parsed, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && parsed > 0 {
		page = parsed
	}
	if page > 100000 {
		return 100000
	}
	return page
}

func creatorRequestTenant(c echo.Context) pgtype.UUID {
	var scope db.ListVideosPaginatedParams
	common.WithActorTenant(c, &scope)
	return scope.TenantID
}

func loadCreatorEpisodes(ctx context.Context, q *db.Queries, showID, tenantID pgtype.UUID, page int) ([]templates.CreatorEpisode, bool, error) {
	if q == nil {
		return nil, false, fmt.Errorf("database is required")
	}
	page = creatorEpisodePage(strconv.Itoa(page))
	rows, err := q.ListShowVideos(ctx, &db.ListShowVideosParams{
		ShowCreatorID:  showID,
		IncludeChannel: true,
		TenantID:       tenantID,
		PageOffset:     int32((page - 1) * creatorEpisodePageSize),
		PageLimit:      creatorEpisodePageSize + 1,
	})
	if err != nil {
		return nil, false, err
	}
	more := len(rows) > creatorEpisodePageSize
	if more {
		rows = rows[:creatorEpisodePageSize]
	}
	episodes := make([]templates.CreatorEpisode, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		item := templates.CreatorEpisode{VideoID: row.ID.String(), Title: row.Title, Link: row.Link}
		if row.ChannelName != nil {
			item.Channel = *row.ChannelName
		}
		if row.EpisodeNumber != nil {
			item.EpisodeNumber = strconv.Itoa(int(*row.EpisodeNumber))
		}
		if row.EpisodeDate.Valid {
			item.EpisodeDate = row.EpisodeDate.Time.Format("2006-01-02")
		}
		episodes = append(episodes, item)
	}
	return episodes, more, nil
}

// HandleCreatorHostSave serves POST /creators/:id/hosts.
func HandleCreatorHostSave(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		creatorID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		var personID pgtype.UUID
		if err := personID.Scan(strings.TrimSpace(c.FormValue("person_id"))); err != nil || !personID.Valid {
			return echo.NewHTTPError(400, "select a person")
		}
		role := strings.TrimSpace(c.FormValue("role"))
		if role == "regular" {
			role = "guest"
		}
		if role != "host" && role != "co-host" && role != "guest" && role != "subject" {
			return echo.NewHTTPError(400, "role must be host, co-host, guest, or subject")
		}
		if dbc == nil || dbc.Pool == nil {
			return echo.NewHTTPError(500, "could not save host")
		}
		ctx := c.Request().Context()
		var personCreator bool
		if err := func() error {
			v, err := sqlcQueries(dbc.Pool).CreatorsHandleCreatorHostSaveArgs(ctx, creatorID)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&personCreator, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			slog.Error("failed to check creator person", "error", err, "creator_id", creatorID)
			return echo.NewHTTPError(500, "could not save host")
		}
		if personCreator {
			return echo.NewHTTPError(400, "a person cannot have hosts")
		}
		if err := sqlcQueries(dbc.Pool).CreatorsHandleCreatorHostSave2Args(ctx, creatorID, personID, role); err != nil {
			slog.Error("failed to save creator host", "error", err, "creator_id", creatorID)
			return echo.NewHTTPError(500, "could not save host")
		}
		return c.Redirect(302, "/creators/"+creatorID.String())
	}
}

// HandleCreatorHostRemove serves POST /creators/:id/hosts/remove.
func HandleCreatorHostRemove(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		creatorID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		var personID pgtype.UUID
		if err := personID.Scan(strings.TrimSpace(c.FormValue("person_id"))); err != nil || !personID.Valid {
			return echo.NewHTTPError(400, "select a person")
		}
		if dbc == nil || dbc.Pool == nil {
			return echo.NewHTTPError(500, "could not remove host")
		}
		ctx := c.Request().Context()
		if err := sqlcQueries(dbc.Pool).CreatorsHandleCreatorHostRemoveArgs(ctx, creatorID, personID); err != nil {
			slog.Error("failed to remove creator host", "error", err, "creator_id", creatorID)
			return echo.NewHTTPError(500, "could not remove host")
		}
		return c.Redirect(302, "/creators/"+creatorID.String())
	}
}

func loadCreatorHosts(ctx context.Context, dbc *db.DatabaseConnection, creatorID pgtype.UUID) templates.CreatorHosts {
	var view templates.CreatorHosts
	if dbc == nil || dbc.Pool == nil {
		return view
	}
	var id pgtype.UUID
	var name string
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).CreatorsLoadCreatorHostsArgs(ctx, creatorID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&id, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&name, v.Name); err != nil {
			return err
		}
		return nil
	}()
	if err == nil && id.Valid {
		view.Person = templates.CreatorHostPerson{ID: id.String(), Name: name}
		return view
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Error("failed to load creator person", "error", err, "creator_id", creatorID)
	}
	hosts, subjects := splitCreatorRoles(listCreatorHostRows(ctx, dbc, creatorID))
	view.Hosts = hosts
	view.Subjects = subjects
	view.People = listCreatorHostPeople(ctx, dbc)
	return view
}

func splitCreatorRoles(rows []templates.CreatorHost) (hosts, subjects []templates.CreatorHost) {
	for _, row := range rows {
		if row.Role == "subject" {
			subjects = append(subjects, row)
			continue
		}
		hosts = append(hosts, row)
	}
	return hosts, subjects
}

func listCreatorHostRows(ctx context.Context, dbc *db.DatabaseConnection, creatorID pgtype.UUID) []templates.CreatorHost {
	rows, err := sqlcQueries(dbc.Pool).CreatorsListCreatorHostRowsArgs(ctx, creatorID)
	if err != nil {
		slog.Error("failed to list creator hosts", "error", err, "creator_id", creatorID)
		return nil
	}
	var out []templates.CreatorHost
	for _, sqlcRow := range rows {
		var personID pgtype.UUID
		var row templates.CreatorHost
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&personID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&row.Name, sqlcRow.Name); err != nil {
				return err
			}
			if err := sqlcAssign(&row.Role, sqlcRow.Role); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			slog.Error("failed to scan creator host", "error", err, "creator_id", creatorID)
			continue
		}
		row.PersonID = personID.String()
		out = append(out, row)
	}
	if err != nil {
		slog.Error("failed to list creator hosts", "error", err, "creator_id", creatorID)
	}
	return out
}

func listCreatorHostPeople(ctx context.Context, dbc *db.DatabaseConnection) []templates.CreatorHostPerson {
	rows, err := sqlcQueries(dbc.Pool).CreatorsListCreatorHostPeople(ctx)
	if err != nil {
		slog.Error("failed to list people for creator hosts", "error", err)
		return nil
	}
	var out []templates.CreatorHostPerson
	for _, sqlcRow := range rows {
		var id pgtype.UUID
		var name string
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&id, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&name, sqlcRow.Name); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			slog.Error("failed to scan host person", "error", err)
			continue
		}
		out = append(out, templates.CreatorHostPerson{ID: id.String(), Name: name})
	}
	if err != nil {
		slog.Error("failed to list people for creator hosts", "error", err)
	}
	return out
}

// HandleCreatorBundleWizardPage serves GET /creators/bundles/new.
func HandleCreatorBundleWizardPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		list, err := dbc.Queries(c.Request().Context()).ListCreators(c.Request().Context())
		if err != nil {
			slog.Error("failed to list creators for bundle wizard", "error", err)
			list = nil
		}
		return templates.CreatorBundleWizard(list, username).Render(c.Request().Context(), c.Response())
	}
}

// HandleCreatorBundleCreate serves POST /creators/bundles.
func HandleCreatorBundleCreate(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		name := strings.TrimSpace(c.FormValue("name"))
		if name == "" {
			return c.Redirect(302, "/creators/bundles/new")
		}
		notes := strings.TrimSpace(c.FormValue("notes"))
		var notesArg *string
		if notes != "" {
			notesArg = &notes
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		bundle, err := q.CreateCreatorBundle(ctx, &db.CreateCreatorBundleParams{Name: name, Notes: notesArg})
		if err != nil {
			slog.Error("failed to create creator bundle", "error", err)
			return echo.NewHTTPError(500, "could not create bundle")
		}
		_ = c.Request().ParseForm()
		for _, raw := range c.Request().PostForm["creator_id"] {
			var id pgtype.UUID
			if err := id.Scan(strings.TrimSpace(raw)); err == nil && id.Valid {
				if err := q.AddCreatorBundleMember(ctx, &db.AddCreatorBundleMemberParams{BundleID: bundle.ID, CreatorID: id}); err != nil {
					slog.Error("failed to add bundle member", "error", err)
				}
			}
		}
		return c.Redirect(302, "/creators/bundles/"+bundle.ID.String())
	}
}

// HandleCreatorBundleViewPage serves GET /creators/bundles/:id.
func HandleCreatorBundleViewPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		bundle, err := q.GetCreatorBundle(ctx, id)
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		members, err := q.ListCreatorBundleMembers(ctx, id)
		if err != nil {
			slog.Error("failed to list bundle members", "error", err)
			members = nil
		}
		all, err := q.ListCreators(ctx)
		if err != nil {
			all = nil
		}
		return templates.CreatorBundleView(bundle, members, all, username).Render(ctx, c.Response())
	}
}

// HandleCreatorBundleAddMember serves POST /creators/bundles/:id/add.
func HandleCreatorBundleAddMember(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		bundleID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		var creatorID pgtype.UUID
		if err := creatorID.Scan(strings.TrimSpace(c.FormValue("creator_id"))); err != nil || !creatorID.Valid {
			return echo.NewHTTPError(400, "select a creator")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		if _, err := q.GetCreatorBundle(ctx, bundleID); err != nil {
			return c.Redirect(302, "/creators")
		}
		if err := q.AddCreatorBundleMember(ctx, &db.AddCreatorBundleMemberParams{BundleID: bundleID, CreatorID: creatorID}); err != nil {
			slog.Error("failed to add bundle member", "error", err)
		}
		return c.Redirect(302, "/creators/bundles/"+bundleID.String())
	}
}

// HandleCreatorBundleRemoveMember serves POST /creators/bundles/:id/remove.
func HandleCreatorBundleRemoveMember(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		bundleID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		var creatorID pgtype.UUID
		if err := creatorID.Scan(strings.TrimSpace(c.FormValue("creator_id"))); err != nil || !creatorID.Valid {
			return echo.NewHTTPError(400, "select a creator")
		}
		ctx := c.Request().Context()
		if err := dbc.Queries(ctx).RemoveCreatorBundleMember(ctx, &db.RemoveCreatorBundleMemberParams{BundleID: bundleID, CreatorID: creatorID}); err != nil {
			slog.Error("failed to remove bundle member", "error", err)
		}
		return c.Redirect(302, "/creators/bundles/"+bundleID.String())
	}
}

// HandleCreatorWizardPage serves GET /creators/new, the name + channel picker flow.
func HandleCreatorWizardPage(sm *auth.SessionManager) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		return templates.CreatorWizard(username).Render(c.Request().Context(), c.Response())
	}
}

// HandleCreatorLinkChannel is retired; use the Creators management screen.
func HandleCreatorLinkChannel(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return HandleCreatorLegacyRedirect()
}

// HandleCreatorUnlinkChannel is retired; use the Creators management screen.
func HandleCreatorUnlinkChannel(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return HandleCreatorLegacyRedirect()
}

// HandleCreatorSuggestionAccept serves POST /creators/suggestions/:id/accept.
func HandleCreatorSuggestionAccept(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		ctx := c.Request().Context()
		creatorID, err := creatorlink.Accept(ctx, dbc.Queries(ctx), id)
		if err != nil {
			slog.Error("failed to accept creator suggestion", "error", err, "suggestion_id", id)
			return c.Redirect(302, "/creators")
		}
		return c.Redirect(302, "/creators/"+uuid.UUID(creatorID.Bytes).String())
	}
}

// HandleCreatorSuggestionDismiss serves POST /creators/suggestions/:id/dismiss.
func HandleCreatorSuggestionDismiss(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/creators")
		}
		ctx := c.Request().Context()
		if err := creatorlink.Dismiss(ctx, dbc.Queries(ctx), id); err != nil {
			slog.Error("failed to dismiss creator suggestion", "error", err, "suggestion_id", id)
		}
		return c.Redirect(302, "/creators")
	}
}

func parseChannelIDList(raw string) []pgtype.UUID {
	var out []pgtype.UUID
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		var id pgtype.UUID
		if err := id.Scan(part); err == nil && id.Valid {
			out = append(out, id)
		}
	}
	return out
}
