package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wiki"
)

type wikiListArgs struct {
	Tree        string   `json:"tree,omitempty" jsonschema:"Tree: topic, clipping, creator, or channel"`
	Prefix      string   `json:"prefix,omitempty" jsonschema:"Slug prefix. With depth 1, only the prefix and its direct children."`
	Depth       int      `json:"depth,omitempty" jsonschema:"1 limits a prefix to direct children"`
	Query       string   `json:"query,omitempty" jsonschema:"Case-insensitive title contains. q is an alias."`
	Q           string   `json:"q,omitempty" jsonschema:"Alias for query."`
	Status      []string `json:"status,omitempty" jsonschema:"stub, thin, or real. Archived pages are omitted."`
	Author      string   `json:"author,omitempty" jsonschema:"system, human, agent, or an exact updated_by value such as user:…"`
	MinWindows  int      `json:"min_windows,omitempty" jsonschema:"Minimum moment count"`
	MinChannels int      `json:"min_channels,omitempty" jsonschema:"Minimum channel count"`
	CreatorID   string   `json:"creator_id,omitempty" jsonschema:"Creator UUID"`
	ChannelID   string   `json:"channel_id,omitempty" jsonschema:"Channel UUID"`
	Sort        string   `json:"sort,omitempty" jsonschema:"windows_desc (default), last_moment_desc, title_az, or updated_desc. title_az puts number-led titles last."`
	Cursor      int      `json:"cursor,omitempty" jsonschema:"Offset from the previous next_cursor. The first page is 0. When has_more is false, next_cursor is null rather than 0."`
	Limit       int      `json:"limit,omitempty" jsonschema:"Page size, max 500, default 200"`
	Hidden      bool     `json:"hidden,omitempty" jsonschema:"Include pages hidden from the default lists"`
	Weak        bool     `json:"weak,omitempty" jsonschema:"Only topics with a weak match"`
}

type wikiBulkArgs struct {
	Tree         string   `json:"tree,omitempty" jsonschema:"Tree. Required for a filter, and for an explicit slug list."`
	Prefix       string   `json:"prefix,omitempty"`
	Q            string   `json:"q,omitempty"`
	Status       []string `json:"status,omitempty" jsonschema:"Filter statuses. Archived pages are omitted. Empty excludes archived."`
	Author       string   `json:"author,omitempty"`
	MinWindows   int      `json:"min_windows,omitempty"`
	MinChannels  int      `json:"min_channels,omitempty"`
	Slugs        []string `json:"slugs,omitempty" jsonschema:"Explicit slugs. When set, the filter is ignored."`
	Action       string   `json:"action" jsonschema:"hide, archive, or restore"`
	DryRun       bool     `json:"dry_run,omitempty" jsonschema:"Return the count and the first 50 slugs without writing"`
	ConfirmToken string   `json:"confirm_token,omitempty" jsonschema:"Required for a real run. Value is delete."`
}

type wikiMomentArgs struct {
	Tree      string   `json:"tree,omitempty" jsonschema:"Page tree. Topic moments use topic."`
	Slug      string   `json:"slug" jsonschema:"Source topic slug"`
	WindowIDs []string `json:"window_ids" jsonschema:"Context window UUIDs to move or keep"`
	ToSlug    string   `json:"to_slug,omitempty" jsonschema:"Target topic slug for a move"`
	ToLabel   string   `json:"to_label,omitempty" jsonschema:"Target topic title. Defaults to the slug."`
	DryRun    bool     `json:"dry_run,omitempty" jsonschema:"Check the same preconditions as a real move or keep and write nothing, including a missing target topic. Returns would_move or would_keep. A window that matches nothing is still an error."`
}

var (
	listWikiPages = func(ctx context.Context, dbc *db.DatabaseConnection, f wiki.ListFilter) (wiki.ListResult, error) {
		if dbc == nil {
			return wiki.ListResult{}, fmt.Errorf("database unavailable")
		}
		return wiki.New(dbc).List(ctx, f)
	}
	moveWikiMoments = func(ctx context.Context, dbc *db.DatabaseConnection, fromSlug string, windowIDs []pgtype.UUID, toSlug, toLabel string, actor wiki.Actor) (int, error) {
		return wiki.New(dbc).MoveMoments(ctx, fromSlug, windowIDs, toSlug, toLabel, actor)
	}
	keepWikiMoments = func(ctx context.Context, dbc *db.DatabaseConnection, slug string, windowIDs []pgtype.UUID, actor wiki.Actor) (int, error) {
		return wiki.New(dbc).KeepMoments(ctx, slug, windowIDs, actor)
	}
	countWikiMoments = func(ctx context.Context, dbc *db.DatabaseConnection, slug string, windowIDs []pgtype.UUID) (int, error) {
		if dbc == nil {
			return 0, fmt.Errorf("database unavailable")
		}
		return wiki.New(dbc).CountBoundMoments(ctx, slug, windowIDs)
	}
)

func wikiListMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *wikiListArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *wikiListArgs) (*mcpsdk.CallToolResult, any, error) {
		if a == nil {
			a = &wikiListArgs{}
		}
		f, err := wikiListFilter(*a)
		if err != nil {
			return nil, nil, err
		}
		if wikiStatusArchivedOnly(a.Status) {
			return jsonResult(wikiListPayload(wiki.ListResult{}))
		}
		res, err := listWikiPages(ctx, dbc, f)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(wikiListPayload(res))
	}
}

// wikiListPayload is the wiki_list object. next_cursor is null when the page
// is finished so a 0 offset is not read as another page. has_more is always set.
func wikiListPayload(res wiki.ListResult) map[string]any {
	pages := make([]map[string]any, 0, len(res.Pages))
	for _, p := range res.Pages {
		if p.Status == wiki.StatusArchived {
			continue
		}
		pages = append(pages, wikiListItem(p))
	}
	var next any
	if res.HasMore {
		next = res.NextCursor
	}
	return map[string]any{
		"pages":            pages,
		"total":            res.Total,
		"counts_by_status": wikiCountsWithoutArchived(res.CountsByStatus),
		"has_more":         res.HasMore,
		"next_cursor":      next,
	}
}

// wikiCountsWithoutArchived copies status counts and drops the archived bucket
// so a list response does not report deleted pages.
func wikiCountsWithoutArchived(counts map[string]int) map[string]int {
	if counts == nil {
		return nil
	}
	if _, ok := counts[wiki.StatusArchived]; !ok {
		return counts
	}
	out := make(map[string]int, len(counts))
	for status, n := range counts {
		if status == wiki.StatusArchived {
			continue
		}
		out[status] = n
	}
	return out
}

func wikiBulkStatusMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *wikiBulkArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *wikiBulkArgs) (*mcpsdk.CallToolResult, any, error) {
		if dbc == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		if a == nil {
			return nil, nil, fmt.Errorf("action is required")
		}
		in, err := wikiBulkInput(*a)
		if err != nil {
			return nil, nil, err
		}
		if len(in.Slugs) == 0 && wikiStatusArchivedOnly(a.Status) {
			if !a.DryRun && a.ConfirmToken == deleteConfirmToken {
				if err := requireWrite(ctx); err != nil {
					return nil, nil, err
				}
			}
			if a.ConfirmToken != "" && a.ConfirmToken != deleteConfirmToken && !a.DryRun {
				return nil, nil, fmt.Errorf("confirm_token must be %q", deleteConfirmToken)
			}
			return jsonResult(map[string]any{
				"dry_run": a.DryRun || a.ConfirmToken != deleteConfirmToken,
				"action":  in.Action,
				"count":   0,
				"slugs":   []string{},
			})
		}
		store := wiki.New(dbc)
		if a.DryRun || a.ConfirmToken != deleteConfirmToken {
			if a.ConfirmToken != "" && a.ConfirmToken != deleteConfirmToken && !a.DryRun {
				return nil, nil, fmt.Errorf("confirm_token must be %q", deleteConfirmToken)
			}
			preview, err := store.PreviewBulk(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(map[string]any{
				"dry_run": true,
				"action":  preview.Action,
				"count":   preview.Count,
				"slugs":   preview.Slugs,
			})
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		wrote, err := store.BulkStatus(ctx, in, wikiActorFrom(ctx).toWiki())
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"action": wrote.Action,
			"count":  wrote.Count,
			"slugs":  wrote.Slugs,
		})
	}
}

func wikiMomentMoveMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *wikiMomentArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *wikiMomentArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("slug and window_ids are required")
		}
		ids, err := wikiWindowIDs(a.WindowIDs)
		if err != nil {
			return nil, nil, err
		}
		from := wiki.Slug(a.Slug)
		to := wiki.Slug(a.ToSlug)
		if from == "" || to == "" || from == to {
			return nil, nil, fmt.Errorf("from and to topics are required")
		}
		if a.DryRun {
			n, err := countWikiMoments(ctx, dbc, from, ids)
			if err != nil {
				return nil, nil, err
			}
			if n == 0 {
				return nil, nil, fmt.Errorf("no moments matched")
			}
			return jsonResult(map[string]any{
				"dry_run": true,
				"status":  "would_move",
				"moved":   n,
				"to_slug": to,
			})
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		n, err := moveWikiMoments(ctx, dbc, from, ids, to, a.ToLabel, wikiActorFrom(ctx).toWiki())
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"moved": n, "to_slug": to})
	}
}

func wikiMomentKeepMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *wikiMomentArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *wikiMomentArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("slug and window_ids are required")
		}
		ids, err := wikiWindowIDs(a.WindowIDs)
		if err != nil {
			return nil, nil, err
		}
		slug := wiki.Slug(a.Slug)
		if slug == "" {
			return nil, nil, fmt.Errorf("topic and window_ids are required")
		}
		if a.DryRun {
			n, err := countWikiMoments(ctx, dbc, slug, ids)
			if err != nil {
				return nil, nil, err
			}
			if n == 0 {
				return nil, nil, fmt.Errorf("no moments matched")
			}
			return jsonResult(map[string]any{
				"dry_run": true,
				"status":  "would_keep",
				"kept":    n,
				"slug":    slug,
			})
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		n, err := keepWikiMoments(ctx, dbc, slug, ids, wikiActorFrom(ctx).toWiki())
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"kept": n, "slug": slug})
	}
}

func wikiListFilter(a wikiListArgs) (wiki.ListFilter, error) {
	q, err := resolveWikiQuery(a.Query, a.Q)
	if err != nil {
		return wiki.ListFilter{}, err
	}
	creatorID, err := optionalUUID(a.CreatorID)
	if err != nil {
		return wiki.ListFilter{}, err
	}
	channelID, err := optionalUUID(a.ChannelID)
	if err != nil {
		return wiki.ListFilter{}, err
	}
	status, _ := botWikiStatuses(a.Status)
	return wiki.ListFilter{
		Tree: strings.TrimSpace(a.Tree), Prefix: strings.Trim(a.Prefix, "/"), Depth: a.Depth,
		Q: q, Status: status, Author: strings.TrimSpace(a.Author),
		MinWindows: a.MinWindows, MinChannels: a.MinChannels,
		CreatorID: creatorID, ChannelID: channelID, Sort: a.Sort,
		Cursor: a.Cursor, Limit: a.Limit, IncludeHidden: a.Hidden, WeakOnly: a.Weak,
	}, nil
}

// botWikiStatuses drops archived. archivedOnly is true when every named
// status was archived, so an empty filter must not fall through to live pages.
func botWikiStatuses(status []string) (kept []string, archivedOnly bool) {
	saw := false
	for _, raw := range status {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		saw = true
		if strings.EqualFold(s, wiki.StatusArchived) {
			continue
		}
		kept = append(kept, s)
	}
	if !saw {
		return nil, false
	}
	return kept, len(kept) == 0
}

func wikiStatusArchivedOnly(status []string) bool {
	_, only := botWikiStatuses(status)
	return only
}

func wikiBulkInput(a wikiBulkArgs) (wiki.BulkInput, error) {
	action := strings.TrimSpace(a.Action)
	switch action {
	case "hide", "archive", "restore":
	default:
		return wiki.BulkInput{}, fmt.Errorf("action must be hide, archive, or restore")
	}
	status, _ := botWikiStatuses(a.Status)
	f := wiki.ListFilter{
		Tree: strings.TrimSpace(a.Tree), Prefix: strings.Trim(a.Prefix, "/"),
		Q: strings.TrimSpace(a.Q), Status: status, Author: strings.TrimSpace(a.Author),
		MinWindows: a.MinWindows, MinChannels: a.MinChannels,
	}
	return wiki.BulkInput{Filter: f, Slugs: a.Slugs, Action: action}, nil
}

func wikiWindowIDs(raw []string) ([]pgtype.UUID, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("window_ids are required")
	}
	out := make([]pgtype.UUID, 0, len(raw))
	for _, s := range raw {
		id, err := parseUUID(strings.TrimSpace(s))
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

func wikiListItem(p wiki.Page) map[string]any {
	item := map[string]any{
		"slug":          p.Slug,
		"title":         p.Title,
		"tree":          p.Tree,
		"status":        p.Status,
		"window_count":  p.WindowCount,
		"channel_count": p.ChannelCount,
		"top_channel":   p.TopChannel,
		"updated_at":    p.UpdatedAt,
		"updated_by":    p.UpdatedBy,
		"rev":           p.Revision,
		"sample_titles": p.SampleTitles,
	}
	if !p.LastMomentAt.IsZero() {
		item["last_moment_at"] = p.LastMomentAt.UTC().Format(time.RFC3339)
	}
	return item
}

func (a wikiActor) toWiki() wiki.Actor {
	return wiki.Actor{
		Kind: a.Kind, ID: a.ID, SessionID: a.SessionID, ClientName: a.ClientName,
		ClientVersion: a.ClientVersion, TokenName: a.TokenName, UserID: a.UserID,
	}
}
