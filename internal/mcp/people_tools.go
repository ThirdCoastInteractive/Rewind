package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/people"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

// peoplePaneNote is the cast layout agents need before they tag a reaction show.
const peoplePaneNote = "On a reaction show the subject sits in the top pane and the hosts sit in the bottom pane. Kino Casino hosts are PPP and Andy Warski. A subject is someone the show covers, such as Jeremy Hambly."

type peopleCatalog interface {
	List(context.Context, people.ListFilter) ([]people.Person, error)
	CreatorPages(context.Context) ([]people.WikiHit, error)
	Get(context.Context, string) (people.Person, error)
	ApplyCreate(context.Context, people.CreatePlan, bool) (people.Person, error)
	Update(context.Context, string, *string, []string, bool) (people.Person, error)
	AddAlias(context.Context, string, string, bool, bool) (people.Person, error)
	RemoveAlias(context.Context, string, string, bool) (people.Person, error)
	Merge(context.Context, string, string, bool) (people.MergeResult, error)
	LinkWiki(context.Context, string, string, bool) error
	SetHomeCreator(context.Context, string, string, bool) error
	LinkShow(context.Context, string, string, string, bool) (people.ShowLink, error)
	UnlinkShow(context.Context, string, string, string, bool) error
	Segments(context.Context, string, string) ([]people.Segment, error)
	ShowCast(context.Context, string) (people.ShowCast, error)
}

func registerPeopleTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	registerPeopleToolHandlers(srv, people.NewStore(dbc), dbc)
	registerClipArchiveTools(srv, dbc)
}

func registerPeopleToolHandlers(srv *mcpsdk.Server, store peopleCatalog, dbc *db.DatabaseConnection) {
	read := " Read-only. " + peoplePaneNote
	write := " Requires mcp:write. dry_run writes nothing. " + peoplePaneNote
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_people",
		Description: "List people. Search with q; filter is an alias for q, and the legacy name field is also accepted. If multiple search fields are supplied, they must contain the same value (ignoring case and surrounding whitespace). Optionally filter by show_creator_id and role. Returns id, name, aliases as {name, offensive}, public_aliases without offensive names, home creator_id, wiki_slug, wiki_url, and shows with role. Offensive aliases still match." + read,
	}, listPeople(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_person",
		Description: "Get one person by id or name. name is the display name. aliases are {name, offensive}. public_aliases omits offensive names. Offensive aliases still match. An unknown id is person not found. Two name matches return candidates and do not pick one." + read,
	}, getPerson(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "create_person",
		Description: "Create a person by name, or link the one creator page that already matches. A name that already belongs to a person is a duplicate and writes nothing. Several matches return candidates and write nothing. No match creates the person and exactly one creator/<slug> stub. Optional aliases. Does not guess a show." + write,
	}, createPerson(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "update_person",
		Description: "Change a person's name and/or add aliases. Added aliases are not offensive. An unknown id is person not found. An empty name is an error." + write,
	}, updatePerson(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "add_alias",
		Description: "Add an alias or update its offensive flag. A duplicate alias, ignoring case, updates the flag and does not create a second row. An unknown person is person not found. offensive defaults to false. The display name stays name." + write,
	}, addAlias(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "remove_alias",
		Description: "Remove one stored alias. An unknown person is person not found. An alias that is not stored is alias not found." + write,
	}, removeAlias(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "merge_people",
		Description: "Merge one person into another by from_person_id and into_person_id. This preserves videos/media and moves or reconciles aliases, shows, voice and face evidence, identities, campaigns and wiki history. Use dry_run first to inspect counts and conflicts. The source person remains as a merged redirect; it is not deleted. Legacy from_slug and into_slug are still accepted for wiki-only page archival." + write,
	}, mergePeople(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "link_person",
		Description: "Link a person to a creator wiki slug and/or a home creator_id. Linking a page does not copy a show id onto the home creator. A show id is refused as a home creator. An unknown person or page is not found." + write,
	}, linkPerson(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "link_person_show",
		Description: "Give a person one role on a show: host, co-host, guest, or subject. One person can be on several shows. An unknown role is an error. This does not set the home creator." + write,
	}, linkPersonShow(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "unlink_person_show",
		Description: "Remove one role from a person on a show. Other shows and roles stay. An unknown role is an error." + write,
	}, unlinkPersonShow(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "link_speaker_person",
		Description: "Store a person on one video's speaker label. Pass person_id or name. An exact name or alias match stores that person_id on this video's diarization only, the same save path as tag_person. Two or more matches return candidates and store nothing. An unknown person_id is person not found. The label is not copied onto another video." + write,
	}, linkSpeakerPerson(store, dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "find_segments_by_person",
		Description: "Time ranges where a person speaks. Joins this video's speaker identity rows to speaker_turns. Returns video_id, start, end, and speaker_id. An empty list is fine. An unknown person is person not found. A row missing turn times is partial." + read,
	}, findSegments(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_show_cast",
		Description: "Hosts, co-hosts, guests, and subjects on a show from person_shows, with person id, name, aliases, and wiki_slug. An unknown show is show not found." + read,
	}, getShowCast(store))
}

type listPeopleArgs struct {
	Name          string `json:"name,omitempty" jsonschema:"Case-insensitive substring of the person name or an alias"`
	Q             string `json:"q,omitempty" jsonschema:"Case-insensitive substring of the person name or an alias; preferred search field"`
	Filter        string `json:"filter,omitempty" jsonschema:"Alias for q; case-insensitive substring of the person name or an alias"`
	ShowCreatorID string `json:"show_creator_id,omitempty" jsonschema:"Only people with a role on this show creator"`
	Role          string `json:"role,omitempty" jsonschema:"host, co-host, guest, or subject"`
}

type getPersonArgs struct {
	ID   string `json:"id,omitempty" jsonschema:"Person UUID"`
	Name string `json:"name,omitempty" jsonschema:"Person name, alias, or wiki slug"`
}

type createPersonArgs struct {
	Name    string   `json:"name" jsonschema:"Display name"`
	Aliases []string `json:"aliases,omitempty" jsonschema:"Extra names to store on a new person"`
	DryRun  bool     `json:"dry_run,omitempty" jsonschema:"Resolve the same way and do not write"`
}

type updatePersonArgs struct {
	ID      string   `json:"id" jsonschema:"Person UUID"`
	Name    *string  `json:"name,omitempty" jsonschema:"New display name. Omit to leave it. Empty is an error."`
	Aliases []string `json:"aliases,omitempty" jsonschema:"Aliases to add as not offensive. Existing aliases stay."`
	DryRun  bool     `json:"dry_run,omitempty" jsonschema:"Show the update and do not write"`
}

type addAliasArgs struct {
	PersonID  string `json:"person_id" jsonschema:"Person UUID"`
	Alias     string `json:"alias" jsonschema:"Alias to add. A case-insensitive duplicate updates the offensive flag."`
	Offensive bool   `json:"offensive,omitempty" jsonschema:"When true, the alias still matches but is not a title or caption. Default false."`
	DryRun    bool   `json:"dry_run,omitempty" jsonschema:"Show the alias and do not write"`
}

type removeAliasArgs struct {
	PersonID string `json:"person_id" jsonschema:"Person UUID"`
	Alias    string `json:"alias" jsonschema:"Stored alias to remove"`
	DryRun   bool   `json:"dry_run,omitempty" jsonschema:"Check the alias and do not write"`
}

type mergePeopleArgs struct {
	FromID   string `json:"from_person_id,omitempty" jsonschema:"Losing person UUID"`
	IntoID   string `json:"into_person_id,omitempty" jsonschema:"Person UUID to keep"`
	FromSlug string `json:"from_slug,omitempty" jsonschema:"Legacy losing creator wiki slug, such as cody-s-lab"`
	IntoSlug string `json:"into_slug,omitempty" jsonschema:"Legacy keeper creator wiki slug, such as cody-slab"`
	DryRun   bool   `json:"dry_run,omitempty" jsonschema:"Preview all changes and do not write"`
}

type personIDMergeCatalog interface {
	MergePeople(context.Context, string, string, bool) (people.PersonMergeResult, error)
}

type linkPersonArgs struct {
	PersonID  string `json:"person_id" jsonschema:"Person UUID"`
	WikiSlug  string `json:"wiki_slug,omitempty" jsonschema:"Creator-tree slug to link. Does not set the home creator."`
	CreatorID string `json:"creator_id,omitempty" jsonschema:"Optional home creator UUID. A show id is refused."`
	DryRun    bool   `json:"dry_run,omitempty" jsonschema:"Check the link and do not write"`
}

type personShowArgs struct {
	PersonID      string `json:"person_id" jsonschema:"Person UUID"`
	ShowCreatorID string `json:"show_creator_id" jsonschema:"Show creator UUID"`
	Role          string `json:"role" jsonschema:"host, co-host, guest, or subject"`
	DryRun        bool   `json:"dry_run,omitempty" jsonschema:"Check the role and do not write"`
}

type linkSpeakerPersonArgs struct {
	VoiceEligibility string `json:"voice_eligibility,omitempty" jsonschema:"Use public_figure or consented to enable voice learning, skip to prevent enrollment on this save, or omit to reuse existing eligibility."`
	VideoID          string `json:"video_id" jsonschema:"Video UUID. The label is stored on this video only."`
	SpeakerID        string `json:"speaker_id" jsonschema:"Current diarized speaker label, such as speaker_0"`
	PersonID         string `json:"person_id,omitempty" jsonschema:"Person UUID. Optional when name is set."`
	Name             string `json:"name,omitempty" jsonschema:"Exact person name or alias. Optional when person_id is set."`
	DryRun           bool   `json:"dry_run,omitempty" jsonschema:"Return the resolved person and do not write"`
}

type segmentsArgs struct {
	PersonID string `json:"person_id" jsonschema:"Person UUID"`
	VideoID  string `json:"video_id,omitempty" jsonschema:"Optional video UUID"`
}

type showCastArgs struct {
	ShowCreatorID string `json:"show_creator_id" jsonschema:"Show creator UUID"`
}

func listPeople(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *listPeopleArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *listPeopleArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &listPeopleArgs{}
		}
		search, err := peopleListSearch(args)
		if err != nil {
			return nil, nil, err
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		list, err := store.List(ctx, people.ListFilter{
			Name: search, ShowCreatorID: args.ShowCreatorID, Role: args.Role,
		})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"people": personViews(list)})
	}
}

func peopleListSearch(args *listPeopleArgs) (string, error) {
	fields := []struct {
		name  string
		value string
	}{
		{name: "name", value: args.Name},
		{name: "q", value: args.Q},
		{name: "filter", value: args.Filter},
	}
	search := ""
	for _, field := range fields {
		value := strings.TrimSpace(field.value)
		if value == "" {
			continue
		}
		if search == "" {
			search = value
			continue
		}
		if !strings.EqualFold(search, value) {
			return "", fmt.Errorf("name, q, and filter must match when more than one is provided")
		}
	}
	return search, nil
}

func getPerson(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *getPersonArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *getPersonArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &getPersonArgs{}
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		if strings.TrimSpace(args.ID) != "" {
			person, err := store.Get(ctx, args.ID)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(map[string]any{"person": personView(person)})
		}
		name := strings.TrimSpace(args.Name)
		if name == "" {
			return nil, nil, fmt.Errorf("id or name is required")
		}
		roster, err := store.List(ctx, people.ListFilter{})
		if err != nil {
			return nil, nil, err
		}
		pages, err := store.CreatorPages(ctx)
		if err != nil {
			return nil, nil, err
		}
		person, candidates, err := resolvePersonName(name, roster, pages)
		if err != nil {
			return nil, nil, err
		}
		if len(candidates) > 1 {
			return jsonResult(map[string]any{
				"status":     "ambiguous",
				"candidates": candidateViews(candidates),
				"wrote":      false,
			})
		}
		return jsonResult(map[string]any{"person": personView(person)})
	}
}

func createPerson(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *createPersonArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *createPersonArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.Name) == "" {
			return nil, nil, people.ErrEmptyName
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		roster, err := store.List(ctx, people.ListFilter{})
		if err != nil {
			return nil, nil, err
		}
		pages, err := store.CreatorPages(ctx)
		if err != nil {
			return nil, nil, err
		}
		plan, err := people.PlanCreate(ctx, args.Name, args.Aliases, roster, pages)
		if err != nil {
			return nil, nil, err
		}
		body := map[string]any{
			"status":      plan.Status,
			"wrote":       false,
			"slug":        plan.Slug,
			"wiki_url":    people.WikiURL(plan.Slug),
			"create_stub": plan.CreateStub,
			"link_wiki":   plan.LinkWiki,
			"dry_run":     args.DryRun,
		}
		if !plan.Write {
			if plan.Person != nil {
				body["person"] = personView(*plan.Person)
			}
			if len(plan.Candidates) > 0 {
				body["candidates"] = candidateViews(plan.Candidates)
			}
			return jsonResult(body)
		}
		person, err := store.ApplyCreate(ctx, plan, args.DryRun)
		if err != nil {
			return nil, nil, err
		}
		body["person"] = personView(person)
		body["wrote"] = !args.DryRun
		return jsonResult(body)
	}
}

func updatePerson(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *updatePersonArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *updatePersonArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.ID) == "" {
			return nil, nil, fmt.Errorf("id is required")
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		person, err := store.Update(ctx, args.ID, args.Name, args.Aliases, args.DryRun)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"person": personView(person), "dry_run": args.DryRun, "wrote": !args.DryRun})
	}
}

func addAlias(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *addAliasArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *addAliasArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.PersonID) == "" || strings.TrimSpace(args.Alias) == "" {
			return nil, nil, fmt.Errorf("person_id and alias are required")
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		person, err := store.AddAlias(ctx, args.PersonID, args.Alias, args.Offensive, args.DryRun)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"person": personView(person), "dry_run": args.DryRun, "wrote": !args.DryRun})
	}
}

func removeAlias(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *removeAliasArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *removeAliasArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.PersonID) == "" || strings.TrimSpace(args.Alias) == "" {
			return nil, nil, fmt.Errorf("person_id and alias are required")
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		person, err := store.RemoveAlias(ctx, args.PersonID, args.Alias, args.DryRun)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"person": personView(person), "dry_run": args.DryRun, "wrote": !args.DryRun})
	}
}

func mergePeople(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *mergePeopleArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *mergePeopleArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("from_person_id and into_person_id, or legacy from_slug and into_slug, are required")
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		if strings.TrimSpace(args.FromID) != "" || strings.TrimSpace(args.IntoID) != "" {
			if strings.TrimSpace(args.FromID) == "" || strings.TrimSpace(args.IntoID) == "" || strings.TrimSpace(args.FromSlug) != "" || strings.TrimSpace(args.IntoSlug) != "" {
				return nil, nil, fmt.Errorf("provide both person IDs or both legacy slugs, not a mixture")
			}
			merger, ok := store.(personIDMergeCatalog)
			if !ok {
				return nil, nil, fmt.Errorf("person-ID merge is unavailable")
			}
			result, err := merger.MergePeople(ctx, args.FromID, args.IntoID, args.DryRun)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(map[string]any{
				"from_person_id": result.FromID, "into_person_id": result.IntoID,
				"archived": result.Archived, "deleted": result.Deleted, "delete_page": false,
				"dry_run": args.DryRun || result.DryRun, "wrote": !args.DryRun && !result.DryRun,
				"aliases": result.AliasCount, "shows": result.ShowCount, "identities": result.IdentityCount,
				"face_assignments": result.FaceAssignmentCount, "voice_references": result.ReferenceCount,
				"archived_wiki_pages": result.ArchivedWikiPages, "profile_conflicts": result.ProfileConflicts,
				"reference_conflicts": result.ReferenceConflicts, "match_conflicts": result.MatchConflicts,
				"proposal_conflicts": result.ProposalConflicts, "campaign_conflicts": result.CampaignConflicts,
			})
		}
		if strings.TrimSpace(args.FromSlug) == "" || strings.TrimSpace(args.IntoSlug) == "" {
			return nil, nil, fmt.Errorf("from_person_id and into_person_id, or both legacy slugs, are required")
		}
		result, err := store.Merge(ctx, args.FromSlug, args.IntoSlug, args.DryRun)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"from_slug":   result.FromSlug,
			"into_slug":   result.IntoSlug,
			"alias":       result.Alias,
			"archived":    result.Archived,
			"deleted":     result.Deleted,
			"delete_page": false,
			"dry_run":     args.DryRun || result.DryRun,
			"wrote":       !args.DryRun && !result.DryRun,
			"person_id":   result.PersonID,
		})
	}
}

func linkPerson(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *linkPersonArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *linkPersonArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.PersonID) == "" {
			return nil, nil, fmt.Errorf("person_id is required")
		}
		if strings.TrimSpace(args.WikiSlug) == "" && strings.TrimSpace(args.CreatorID) == "" {
			return nil, nil, fmt.Errorf("wiki_slug or creator_id is required")
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		if strings.TrimSpace(args.WikiSlug) != "" {
			if err := store.LinkWiki(ctx, args.PersonID, args.WikiSlug, args.DryRun); err != nil {
				return nil, nil, err
			}
		}
		if strings.TrimSpace(args.CreatorID) != "" {
			if err := store.SetHomeCreator(ctx, args.PersonID, args.CreatorID, args.DryRun); err != nil {
				return nil, nil, err
			}
		}
		slug := people.Slug(args.WikiSlug)
		return jsonResult(map[string]any{
			"person_id":  args.PersonID,
			"wiki_slug":  slug,
			"wiki_url":   people.WikiURL(slug),
			"creator_id": strings.TrimSpace(args.CreatorID),
			"dry_run":    args.DryRun,
			"wrote":      !args.DryRun,
		})
	}
}

func linkPersonShow(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *personShowArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *personShowArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("person_id, show_creator_id, and role are required")
		}
		link, err := store.LinkShow(ctx, args.PersonID, args.ShowCreatorID, args.Role, args.DryRun)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"person_id": link.PersonID, "show_creator_id": link.ShowCreatorID, "role": link.Role,
			"dry_run": args.DryRun, "wrote": !args.DryRun,
		})
	}
}

func unlinkPersonShow(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *personShowArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *personShowArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("person_id, show_creator_id, and role are required")
		}
		if err := store.UnlinkShow(ctx, args.PersonID, args.ShowCreatorID, args.Role, args.DryRun); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"person_id": args.PersonID, "show_creator_id": args.ShowCreatorID, "role": args.Role,
			"dry_run": args.DryRun, "wrote": !args.DryRun,
		})
	}
}

func linkSpeakerPerson(store peopleCatalog, dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *linkSpeakerPersonArgs) (*mcpsdk.CallToolResult, any, error) {
	return runLinkSpeakerPerson(store, dbc, nil, nil)
}

func runLinkSpeakerPerson(store peopleCatalog, dbc *db.DatabaseConnection, load func(context.Context, *db.Queries, pgtype.UUID) (speakeridentity.State, error), save func(context.Context, speakeridentity.SaveInput) (speakeridentity.State, error)) func(context.Context, *mcpsdk.CallToolRequest, *linkSpeakerPersonArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcpsdk.CallToolRequest, args *linkSpeakerPersonArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.VideoID) == "" || strings.TrimSpace(args.SpeakerID) == "" {
			return nil, nil, fmt.Errorf("video_id and speaker_id are required")
		}
		if !speakeridentity.ValidVoiceEligibility(args.VoiceEligibility) {
			return nil, nil, fmt.Errorf("voice_eligibility must be public_figure, consented or skip")
		}
		if _, err := parseUUID(args.VideoID); err != nil {
			return nil, nil, err
		}
		if strings.TrimSpace(args.PersonID) == "" && strings.TrimSpace(args.Name) == "" {
			return nil, nil, fmt.Errorf("person_id or name is required")
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		person, candidates, err := resolveSpeakerPerson(ctx, store, args.PersonID, args.Name)
		if err != nil {
			return nil, nil, err
		}
		if len(candidates) > 1 {
			return jsonResult(map[string]any{
				"status": "ambiguous", "candidates": candidateViews(candidates), "wrote": false, "dry_run": args.DryRun,
			})
		}
		if args.DryRun {
			return jsonResult(map[string]any{
				"dry_run": true, "wrote": false, "video_id": args.VideoID, "speaker_id": strings.TrimSpace(args.SpeakerID),
				"person_id": person.ID, "person": person.Name, "aliases": aliasObjects(person.Aliases), "public_aliases": publicAliasNames(person.Aliases),
			})
		}
		tag := runTagPerson(dbc, load, func(context.Context, pgtype.UUID) (string, error) {
			return person.Name, nil
		}, save, nil)
		return tag(ctx, req, &tagPersonArgs{
			VideoID: args.VideoID, SpeakerID: args.SpeakerID, PersonID: person.ID, Name: person.Name, VoiceEligibility: args.VoiceEligibility,
		})
	}
}

func findSegments(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *segmentsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *segmentsArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil || strings.TrimSpace(args.PersonID) == "" {
			return nil, nil, fmt.Errorf("person_id is required")
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		segments, err := store.Segments(ctx, args.PersonID, args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		rows := make([]map[string]any, 0, len(segments))
		for _, segment := range segments {
			row := map[string]any{
				"video_id":   segment.VideoID,
				"speaker_id": segment.SpeakerID,
				"partial":    segment.Partial,
			}
			if segment.Start != nil {
				row["start"] = *segment.Start
			}
			if segment.End != nil {
				row["end"] = *segment.End
			}
			rows = append(rows, row)
		}
		return jsonResult(map[string]any{"segments": rows})
	}
}

func getShowCast(store peopleCatalog) func(context.Context, *mcpsdk.CallToolRequest, *showCastArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *showCastArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil || strings.TrimSpace(args.ShowCreatorID) == "" {
			return nil, nil, fmt.Errorf("show_creator_id is required")
		}
		if err := requirePeopleStore(store); err != nil {
			return nil, nil, err
		}
		cast, err := store.ShowCast(ctx, args.ShowCreatorID)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"show_creator_id": cast.ShowCreatorID,
			"hosts":           castViews(cast.Hosts),
			"co_hosts":        castViews(cast.CoHosts),
			"guests":          castViews(cast.Guests),
			"subjects":        castViews(cast.Subjects),
		})
	}
}

func resolvePersonName(name string, roster []people.Person, pages []people.WikiHit) (people.Person, []people.Candidate, error) {
	match := people.Decide(name, roster, pages)
	if match.ExactPerson != nil && len(match.Candidates) < 2 {
		return *match.ExactPerson, nil, nil
	}
	if len(match.Candidates) > 1 {
		return people.Person{}, match.Candidates, nil
	}
	return people.Person{}, nil, people.ErrUnknownPerson
}

func resolveSpeakerPerson(ctx context.Context, store peopleCatalog, personID, name string) (people.Person, []people.Candidate, error) {
	if strings.TrimSpace(personID) != "" {
		person, err := store.Get(ctx, personID)
		return person, nil, err
	}
	roster, err := store.List(ctx, people.ListFilter{})
	if err != nil {
		return people.Person{}, nil, err
	}
	pages, err := store.CreatorPages(ctx)
	if err != nil {
		return people.Person{}, nil, err
	}
	return resolvePersonName(name, roster, pages)
}

func requirePeopleStore(store peopleCatalog) error {
	if store == nil {
		return fmt.Errorf("database unavailable")
	}
	return nil
}

func personViews(list []people.Person) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, person := range list {
		out = append(out, personView(person))
	}
	return out
}

func personView(person people.Person) map[string]any {
	shows := make([]map[string]any, 0, len(person.Shows))
	for _, show := range person.Shows {
		row := map[string]any{
			"person_id":       show.PersonID,
			"show_creator_id": show.ShowCreatorID,
			"name":            show.ShowName,
			"role":            show.Role,
		}
		if strings.TrimSpace(show.ShowName) == "" && show.ShowCreatorID != "" {
			row["partial"] = true
		}
		shows = append(shows, row)
	}
	return map[string]any{
		"id":             person.ID,
		"name":           person.Name,
		"aliases":        aliasObjects(person.Aliases),
		"public_aliases": publicAliasNames(person.Aliases),
		"creator_id":     person.CreatorID,
		"wiki_slug":      person.WikiSlug,
		"wiki_url":       people.WikiURL(person.WikiSlug),
		"shows":          shows,
	}
}

func candidateViews(candidates []people.Candidate) []map[string]any {
	out := make([]map[string]any, 0, len(candidates))
	for _, candidate := range candidates {
		row := map[string]any{"via": candidate.Via}
		if candidate.Person != nil {
			row["person_id"] = candidate.Person.ID
			row["name"] = candidate.Person.Name
			row["aliases"] = aliasObjects(candidate.Person.Aliases)
			row["public_aliases"] = publicAliasNames(candidate.Person.Aliases)
		}
		if candidate.Wiki != nil {
			row["wiki_slug"] = candidate.Wiki.Slug
			row["wiki_title"] = candidate.Wiki.Title
			row["wiki_url"] = people.WikiURL(candidate.Wiki.Slug)
		}
		out = append(out, row)
	}
	return out
}

func castViews(list []people.Person) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, person := range list {
		out = append(out, map[string]any{
			"id":             person.ID,
			"name":           person.Name,
			"aliases":        aliasObjects(person.Aliases),
			"public_aliases": publicAliasNames(person.Aliases),
			"wiki_slug":      person.WikiSlug,
		})
	}
	return out
}

func aliasObjects(aliases []people.Alias) []map[string]any {
	out := make([]map[string]any, 0, len(aliases))
	for _, alias := range aliases {
		out = append(out, map[string]any{"name": alias.Name, "offensive": alias.Offensive})
	}
	return out
}

func publicAliasNames(aliases []people.Alias) []string {
	out := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		if alias.Offensive || strings.TrimSpace(alias.Name) == "" {
			continue
		}
		out = append(out, alias.Name)
	}
	return out
}
