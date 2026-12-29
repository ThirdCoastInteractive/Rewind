package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wiki"
)

type workflowScope struct {
	VideoID   string `json:"video_id,omitempty"`
	CreatorID string `json:"creator_id,omitempty"`
	ChannelID string `json:"channel_id,omitempty"`
	Refresh   bool   `json:"refresh,omitempty" jsonschema:"Return full policy bodies even if already delivered in this session"`
}

// Show formats are visible, top-level clipping pages attached to a show or channel.
func isShowFormat(p WikiPage) bool {
	return p.Tree == "clipping" && !p.Hidden && p.Status != "archived" &&
		p.Slug != "guide" && !strings.Contains(p.Slug, "/") && (p.CreatorID.Valid || p.ChannelID.Valid)
}

func showFormats(ctx context.Context, store WikiStore, creators []pgtype.UUID, channel, owner pgtype.UUID) ([]WikiPage, error) {
	var formats []WikiPage
	add := func(creator, source pgtype.UUID) error {
		attached, err := store.PagesFor(ctx, creator, source)
		if err != nil {
			return err
		}
		for _, p := range attached {
			if isShowFormat(p) {
				formats = append(formats, p)
			}
		}
		return nil
	}
	// A show may be distributed on another show's channel.
	for _, id := range creators {
		if err := add(id, pgtype.UUID{}); err != nil {
			return nil, err
		}
	}
	if len(creators) > 0 {
		return formats, nil
	}
	if channel.Valid {
		if err := add(pgtype.UUID{}, channel); err != nil {
			return nil, err
		}
	}
	if len(formats) == 0 && owner.Valid {
		if err := add(owner, pgtype.UUID{}); err != nil {
			return nil, err
		}
	}
	return formats, nil
}

// Cache delivery, not policy: each request checks current page revisions.
func workflowPolicy(dbc *db.DatabaseConnection, workflow string) func(context.Context, *mcpsdk.CallToolRequest, *workflowScope) (*mcpsdk.CallToolResult, any, error) {
	var mu sync.Mutex
	delivered := map[string]map[string]int32{}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *workflowScope) (*mcpsdk.CallToolResult, any, error) {
		if a == nil {
			a = &workflowScope{}
		}
		creator, err := optionalUUID(a.CreatorID)
		if err != nil {
			return nil, nil, err
		}
		channel, err := optionalUUID(a.ChannelID)
		if err != nil {
			return nil, nil, err
		}
		creators := []pgtype.UUID{}
		var owner pgtype.UUID
		if creator.Valid {
			creators = append(creators, creator)
		}
		if a.VideoID != "" {
			id, err := parseUUID(a.VideoID)
			if err != nil {
				return nil, nil, err
			}
			if dbc == nil {
				return nil, nil, fmt.Errorf("source scope requires database")
			}
			if err := requireWorkspaceVideo(ctx, dbc.Queries(ctx), id); err != nil {
				return nil, nil, err
			}
			if err := dbc.QueryRow(ctx, "SELECT channel_row_id FROM videos WHERE id=$1", id).Scan(&channel); err != nil {
				return nil, nil, err
			}
			shows, err := dbc.Queries(ctx).ListEffectiveVideoShows(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			for _, show := range shows {
				if show.Source == "channel" {
					owner = show.ShowCreatorID
				} else {
					creators = append(creators, show.ShowCreatorID)
				}
			}
		} else if dbc != nil && channel.Valid && !creator.Valid {
			ch, err := dbc.Queries(ctx).GetChannel(ctx, channel)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, nil, err
			}
			if ch != nil {
				owner = ch.CreatorID
			}
		}
		out := map[string]any{"workflow": workflow, "policy_status": "unavailable", "agent_status_instruction": strings.TrimSpace(AgentStatusInstructions)}
		workflowEditorial(ctx, dbc, a, out)
		store, err := requireWikiStore()
		_, adapter := store.(wikiStoreAdapter)
		if err != nil || (adapter && dbc == nil) {
			out["policy_error"] = "Wiki unavailable; do not treat this technical workflow as editorial policy."
			return jsonResult(out)
		}
		var pages []WikiPage
		guide, err := store.Get(ctx, "clipping", "guide")
		if err != nil && !errors.Is(err, wiki.ErrNotFound) {
			return nil, nil, err
		}
		if guide != nil && !guide.Hidden && guide.Status != "archived" {
			pages = append(pages, *guide)
		}
		formats, err := showFormats(ctx, store, creators, channel, owner)
		if err != nil {
			return nil, nil, err
		}
		pages = append(pages, formats...)
		session := sessionFrom(ctx).ID
		key := session + "/" + a.VideoID + "/" + a.CreatorID + "/" + a.ChannelID
		mu.Lock()
		defer mu.Unlock()
		if len(delivered) > 2000 {
			delivered = map[string]map[string]int32{}
		}
		prior := delivered[key]
		if prior == nil {
			prior = map[string]int32{}
		}
		result := []map[string]any{}
		seen := map[string]bool{}
		for _, p := range pages {
			id := p.Tree + "/" + p.Slug
			if seen[id] || p.Status == "archived" {
				continue
			}
			seen[id] = true
			unchanged := session != "" && !a.Refresh && prior[id] == p.Revision
			item := map[string]any{"page_id": id, "tree": p.Tree, "slug": p.Slug, "title": p.Title, "revision": p.Revision, "unchanged": unchanged}
			if !unchanged {
				item["body"] = strings.TrimSpace(p.Body)
			}
			result = append(result, item)
			prior[id] = p.Revision
		}
		if session != "" {
			delivered[key] = prior
		}
		if len(pages) > 0 {
			out["policy_status"] = "loaded"
		}
		out["policy_pages"] = result
		out["policy_note"] = "Set refresh to true to read unchanged pages again."
		return jsonResult(out)
	}
}
