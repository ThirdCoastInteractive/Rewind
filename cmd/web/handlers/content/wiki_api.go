package content

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/wiki"
)

const wikiConfirmToken = "delete"

type wikiBulkBody struct {
	Tree         string   `json:"tree"`
	Prefix       string   `json:"prefix"`
	Q            string   `json:"q"`
	Status       []string `json:"status"`
	Author       string   `json:"author"`
	MinWindows   int      `json:"min_windows"`
	MinChannels  int      `json:"min_channels"`
	Slugs        []string `json:"slugs"`
	Action       string   `json:"action"`
	DryRun       bool     `json:"dry_run"`
	ConfirmToken string   `json:"confirm_token"`
	Weak         bool     `json:"weak"`
}

type wikiMomentBody struct {
	Slug      string   `json:"slug"`
	ToSlug    string   `json:"to_slug"`
	ToLabel   string   `json:"to_label"`
	WindowIDs []string `json:"window_ids"`
}

// HandleWikiList serves GET /api/wiki/pages.
func HandleWikiList(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		f, err := wikiFilterFromRequest(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		res, err := wiki.NewForContext(dbc, c.Request().Context()).List(c.Request().Context(), f)
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
		}
		pages := make([]map[string]any, 0, len(res.Pages))
		for _, p := range res.Pages {
			pages = append(pages, wikiListJSON(p))
		}
		return c.JSON(http.StatusOK, map[string]any{
			"pages":            pages,
			"total":            res.Total,
			"counts_by_status": res.CountsByStatus,
			"next_cursor":      res.NextCursor,
		})
	}
}

// HandleWikiBulk serves POST /api/wiki/pages/bulk.
// A form post renders a dry-run page. The write happens only with confirm_token=delete.
func HandleWikiBulk(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		if err := runtimecfg.RequireAdmin(c.Request().Context(), dbc, userID); err != nil {
			return echo.NewHTTPError(http.StatusForbidden, "administrator access required")
		}
		body, htmlForm, err := readBulkBody(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		in, err := bulkInput(body)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		store := wiki.NewForContext(dbc, c.Request().Context())
		write := body.ConfirmToken == wikiConfirmToken && !body.DryRun
		if !write {
			if body.ConfirmToken != "" && body.ConfirmToken != wikiConfirmToken {
				return echo.NewHTTPError(http.StatusBadRequest, "confirm_token must be delete")
			}
			preview, err := store.PreviewBulk(c.Request().Context(), in)
			if err != nil {
				return echo.NewHTTPError(http.StatusBadRequest, err.Error())
			}
			if !htmlForm {
				return c.JSON(http.StatusOK, map[string]any{"dry_run": true, "action": preview.Action, "count": preview.Count, "slugs": preview.Slugs})
			}
			view := templates.WikiBulkConfirmView{
				Nav: loadWikiNav(c.Request().Context(), store, dbc, body.Tree, ""), Action: preview.Action,
				Count: preview.Count, Sample: preview.Slugs, Tree: in.Filter.Tree, Slugs: body.Slugs,
				Status: body.Status, Q: body.Q, Prefix: body.Prefix, Author: body.Author, Weak: body.Weak,
				MinWindows: body.MinWindows, MinChannels: body.MinChannels,
			}
			return templates.WikiBulkConfirm(username, view).Render(c.Request().Context(), c.Response())
		}
		wrote, err := store.BulkStatus(c.Request().Context(), in, sessionWikiActor(userID))
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		if htmlForm {
			return c.Redirect(http.StatusSeeOther, wiki.TreeURL(in.Filter.Tree))
		}
		return c.JSON(http.StatusOK, map[string]any{"action": wrote.Action, "count": wrote.Count, "slugs": wrote.Slugs})
	}
}

// HandleWikiMove serves POST /api/wiki/moments/move.
func HandleWikiMove(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		body, htmlForm, err := readMomentBody(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		ids, err := parseWindowIDs(body.WindowIDs)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		n, err := wiki.NewForContext(dbc, c.Request().Context()).MoveMoments(c.Request().Context(), body.Slug, ids, body.ToSlug, body.ToLabel, sessionWikiActor(userID))
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		if htmlForm {
			return c.Redirect(http.StatusSeeOther, wiki.PageURL(wiki.TreeTopic, wiki.Slug(body.Slug)))
		}
		return c.JSON(http.StatusOK, map[string]any{"moved": n, "to_slug": wiki.Slug(body.ToSlug)})
	}
}

// HandleWikiKeep serves POST /api/wiki/moments/keep.
func HandleWikiKeep(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		body, htmlForm, err := readMomentBody(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		ids, err := parseWindowIDs(body.WindowIDs)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		n, err := wiki.NewForContext(dbc, c.Request().Context()).KeepMoments(c.Request().Context(), body.Slug, ids, sessionWikiActor(userID))
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		if htmlForm {
			return c.Redirect(http.StatusSeeOther, wiki.PageURL(wiki.TreeTopic, wiki.Slug(body.Slug)))
		}
		return c.JSON(http.StatusOK, map[string]any{"kept": n})
	}
}

func wikiFilterFromRequest(c echo.Context) (wiki.ListFilter, error) {
	q := c.Request().URL.Query()
	cursor, _ := strconv.Atoi(q.Get("cursor"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	depth, _ := strconv.Atoi(q.Get("depth"))
	minW, _ := strconv.Atoi(q.Get("min_windows"))
	minC, _ := strconv.Atoi(q.Get("min_channels"))
	var creatorID, channelID pgtype.UUID
	if raw := strings.TrimSpace(q.Get("creator_id")); raw != "" {
		if err := creatorID.Scan(raw); err != nil {
			return wiki.ListFilter{}, err
		}
	}
	if raw := strings.TrimSpace(q.Get("channel_id")); raw != "" {
		if err := channelID.Scan(raw); err != nil {
			return wiki.ListFilter{}, err
		}
	}
	return wiki.ListFilter{
		Tree: strings.TrimSpace(q.Get("tree")), Prefix: strings.Trim(q.Get("prefix"), "/"), Depth: depth,
		Q: strings.TrimSpace(q.Get("q")), Status: q["status"], Author: strings.TrimSpace(q.Get("author")),
		MinWindows: minW, MinChannels: minC, CreatorID: creatorID, ChannelID: channelID,
		Sort: q.Get("sort"), Cursor: cursor, Limit: limit,
		IncludeHidden: q.Get("hidden") == "1" || q.Get("include_hidden") == "1",
		WeakOnly:      q.Get("weak") == "1",
	}, nil
}

func readBulkBody(c echo.Context) (wikiBulkBody, bool, error) {
	if strings.Contains(c.Request().Header.Get("Content-Type"), "application/json") {
		var body wikiBulkBody
		if err := json.NewDecoder(io.LimitReader(c.Request().Body, 1<<20)).Decode(&body); err != nil {
			return body, false, err
		}
		return body, false, nil
	}
	if err := c.Request().ParseForm(); err != nil {
		return wikiBulkBody{}, true, err
	}
	form := c.Request().Form
	minW, _ := strconv.Atoi(form.Get("min_windows"))
	minC, _ := strconv.Atoi(form.Get("min_channels"))
	return wikiBulkBody{
		Tree: form.Get("tree"), Prefix: form.Get("prefix"), Q: form.Get("q"),
		Status: form["status"], Author: form.Get("author"), Slugs: form["slugs"],
		Action: form.Get("action"), ConfirmToken: form.Get("confirm_token"),
		Weak: form.Get("weak") == "1", MinWindows: minW, MinChannels: minC,
	}, true, nil
}

func readMomentBody(c echo.Context) (wikiMomentBody, bool, error) {
	if strings.Contains(c.Request().Header.Get("Content-Type"), "application/json") {
		var body wikiMomentBody
		if err := json.NewDecoder(io.LimitReader(c.Request().Body, 1<<20)).Decode(&body); err != nil {
			return body, false, err
		}
		return body, false, nil
	}
	if err := c.Request().ParseForm(); err != nil {
		return wikiMomentBody{}, true, err
	}
	form := c.Request().Form
	return wikiMomentBody{
		Slug: form.Get("slug"), ToSlug: form.Get("to_slug"), ToLabel: form.Get("to_label"),
		WindowIDs: form["window_ids"],
	}, true, nil
}

func bulkInput(body wikiBulkBody) (wiki.BulkInput, error) {
	action := strings.TrimSpace(body.Action)
	switch action {
	case "hide", "archive", "restore":
	default:
		return wiki.BulkInput{}, echo.NewHTTPError(http.StatusBadRequest, "action must be hide, archive, or restore")
	}
	return wiki.BulkInput{
		Action: action,
		Slugs:  body.Slugs,
		Filter: wiki.ListFilter{
			Tree: strings.TrimSpace(body.Tree), Prefix: strings.Trim(body.Prefix, "/"),
			Q: strings.TrimSpace(body.Q), Status: body.Status, Author: strings.TrimSpace(body.Author),
			MinWindows: body.MinWindows, MinChannels: body.MinChannels, WeakOnly: body.Weak,
		},
	}, nil
}

func parseWindowIDs(raw []string) ([]pgtype.UUID, error) {
	if len(raw) == 0 {
		return nil, echo.NewHTTPError(http.StatusBadRequest, "window_ids are required")
	}
	out := make([]pgtype.UUID, 0, len(raw))
	for _, s := range raw {
		var id pgtype.UUID
		if err := id.Scan(strings.TrimSpace(s)); err != nil || !id.Valid {
			return nil, echo.NewHTTPError(http.StatusBadRequest, "invalid window id")
		}
		out = append(out, id)
	}
	return out, nil
}

func sessionWikiActor(id pgtype.UUID) wiki.Actor {
	return wiki.Actor{Kind: "user", ID: id.String(), SessionID: "ui", ClientName: "web", UserID: id}
}

func wikiListJSON(p wiki.Page) map[string]any {
	item := map[string]any{
		"slug": p.Slug, "title": p.Title, "tree": p.Tree, "status": p.Status,
		"window_count": p.WindowCount, "channel_count": p.ChannelCount, "top_channel": p.TopChannel,
		"updated_at": p.UpdatedAt, "updated_by": p.UpdatedBy, "rev": p.Revision, "sample_titles": p.SampleTitles,
	}
	if !p.LastMomentAt.IsZero() {
		item["last_moment_at"] = p.LastMomentAt
	}
	return item
}
