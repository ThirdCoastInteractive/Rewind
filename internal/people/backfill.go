package people

import "strings"

const (
	ActionLinkWiki    = "link_wiki"
	ActionCreateStub  = "create_stub"
	ActionAddAlias    = "add_alias"
	ActionAddShowRole = "add_show_role"
	ActionMerge       = "merge"

	// KinoCasinoCreatorID is the Kino Casino show creator.
	// It is a show membership, never andy-warski or ppp's wiki creator id.
	KinoCasinoCreatorID = "77dd420f-36ba-4a80-84d6-3cda5047ffae"
)

// Action is one intended backfill write. WikiCreatorID is never set: show
// membership is ShowCreatorID on an add_show_role action. DeletePage is always
// false; a merge archives the loser page and keeps the row.
type Action struct {
	Kind          string
	PersonName    string
	WikiTree      string
	WikiSlug      string
	Alias         string
	ShowCreatorID string
	Role          string
	FromSlug      string
	IntoSlug      string
	WikiCreatorID string
	DeletePage    bool
}

// BackfillPlan is the list of writes an orchestrator can apply later.
type BackfillPlan struct {
	Actions []Action
}

type showSpec struct {
	CreatorID string
	Role      string
}

type catalogSpec struct {
	Name           string
	Slug           string
	LinkOnlyIfPage bool
	CreateStub     bool
	Aliases        []string
	Shows          []showSpec
	MergeFrom      string
}

func fixedCatalog() []catalogSpec {
	kino := KinoCasinoCreatorID
	return []catalogSpec{
		{Name: "Jace Avery", Slug: "jace-avery"},
		{
			Name:    "Jeremy Hambly",
			Slug:    "quarteringvlogs",
			Aliases: []string{"The Quartering"},
			Shows:   []showSpec{{CreatorID: kino, Role: RoleSubject}},
		},
		{Name: "Ben Avery", LinkOnlyIfPage: true},
		{Name: "Devan Costa", LinkOnlyIfPage: true},
		{
			Name:  "Andy Warski",
			Slug:  "andy-warski",
			Shows: []showSpec{{CreatorID: kino, Role: RoleHost}},
		},
		{
			Name:    "PPP",
			Slug:    "ppp",
			Aliases: []string{"Ashton"},
			Shows:   []showSpec{{CreatorID: kino, Role: RoleHost}},
		},
		{Name: "DSP", Slug: "dsp", CreateStub: true},
		{Name: "Cody", Slug: "cody-slab", MergeFrom: "cody-s-lab"},
	}
}

func (s catalogSpec) slug() string {
	if s.Slug != "" {
		return Slug(s.Slug)
	}
	return Slug(s.Name)
}

// PlanBackfill builds intended actions from the fixed show roster.
// It does not insert people and does not write the database.
// Link-if-page names (Ben Avery, Devan Costa) are skipped when that slug is absent.
// DSP is a stub only when creator/dsp does not already exist.
// cody-s-lab is merged into cody-slab as an alias; the loser page is archived, not deleted.
// andy-warski and ppp are hosts of Kino Casino without taking that show id as a wiki creator.
func PlanBackfill(existingPeople []Person, wikiPages []WikiHit) BackfillPlan {
	actions := make([]Action, 0, 16)
	for _, spec := range fixedCatalog() {
		person := findPerson(existingPeople, spec)
		actions = append(actions, planWiki(spec, person, wikiPages)...)
		actions = append(actions, planAliases(spec, person)...)
		actions = append(actions, planMerge(spec, person, wikiPages)...)
		actions = append(actions, planShows(spec, person)...)
	}
	return BackfillPlan{Actions: actions}
}

func planWiki(spec catalogSpec, person *Person, pages []WikiHit) []Action {
	slug := spec.slug()
	page, ok := findPage(pages, slug)
	live := ok && page.Status != statusArchived
	archived := ok && page.Status == statusArchived
	switch {
	case spec.CreateStub && !ok:
		return []Action{stubAction(spec.Name, slug)}
	case spec.LinkOnlyIfPage && live && !alreadyLinked(person, page, slug):
		return []Action{linkAction(spec.Name, slug)}
	case spec.CreateStub && live && !alreadyLinked(person, page, slug):
		return []Action{linkAction(spec.Name, slug)}
	case !spec.LinkOnlyIfPage && !spec.CreateStub && !archived && !alreadyLinked(person, page, slug):
		return []Action{linkAction(spec.Name, slug)}
	default:
		return nil
	}
}

func planAliases(spec catalogSpec, person *Person) []Action {
	var out []Action
	for _, alias := range spec.Aliases {
		alias = NormalizeName(alias)
		if alias == "" || (person != nil && personHasAlias(*person, alias)) {
			continue
		}
		out = append(out, Action{Kind: ActionAddAlias, PersonName: spec.Name, Alias: alias})
	}
	return out
}

func planMerge(spec catalogSpec, person *Person, pages []WikiHit) []Action {
	if spec.MergeFrom == "" {
		return nil
	}
	fromSlug := Slug(spec.MergeFrom)
	intoSlug := spec.slug()
	page, ok := findPage(pages, fromSlug)
	if !ok || page.Status == statusArchived {
		return nil
	}
	alias := NormalizeName(page.Title)
	if alias == "" {
		alias = fromSlug
	}
	var out []Action
	if person == nil || !personHasAlias(*person, alias) {
		out = append(out, Action{
			Kind:       ActionAddAlias,
			PersonName: spec.Name,
			Alias:      alias,
			FromSlug:   fromSlug,
			IntoSlug:   intoSlug,
			WikiTree:   WikiTree,
			WikiSlug:   intoSlug,
		})
	}
	out = append(out, Action{
		Kind:       ActionMerge,
		PersonName: spec.Name,
		Alias:      alias,
		FromSlug:   fromSlug,
		IntoSlug:   intoSlug,
		WikiTree:   WikiTree,
		WikiSlug:   intoSlug,
	})
	return out
}

func planShows(spec catalogSpec, person *Person) []Action {
	var out []Action
	for _, show := range spec.Shows {
		role, err := MigrateRole(show.Role)
		if err != nil || show.CreatorID == "" {
			continue
		}
		if person != nil && personHasShow(*person, show.CreatorID, role) {
			continue
		}
		out = append(out, Action{
			Kind:          ActionAddShowRole,
			PersonName:    spec.Name,
			ShowCreatorID: show.CreatorID,
			Role:          role,
		})
	}
	return out
}

func linkAction(name, slug string) Action {
	return Action{Kind: ActionLinkWiki, PersonName: name, WikiTree: WikiTree, WikiSlug: slug}
}

func stubAction(name, slug string) Action {
	return Action{Kind: ActionCreateStub, PersonName: name, WikiTree: WikiTree, WikiSlug: slug}
}

func findPage(pages []WikiHit, slug string) (WikiHit, bool) {
	if slug == "" {
		return WikiHit{}, false
	}
	var found WikiHit
	ok := false
	for _, p := range pages {
		if !creatorTree(p.Tree) || p.Slug != slug {
			continue
		}
		if !ok || (found.Status == statusArchived && p.Status != statusArchived) {
			found = p
			ok = true
		}
	}
	return found, ok
}

func findPerson(people []Person, spec catalogSpec) *Person {
	slug := spec.slug()
	for i := range people {
		p := &people[i]
		if skipPerson(p) {
			continue
		}
		if slug != "" && p.WikiSlug == slug && creatorTree(p.WikiTree) {
			return p
		}
	}
	for i := range people {
		p := &people[i]
		if skipPerson(p) {
			continue
		}
		if sameName(p.Name, spec.Name) || personHasAlias(*p, spec.Name) {
			return p
		}
	}
	for i := range people {
		p := &people[i]
		if skipPerson(p) {
			continue
		}
		for _, alias := range spec.Aliases {
			if sameName(p.Name, alias) || personHasAlias(*p, alias) {
				return p
			}
		}
	}
	return nil
}

func skipPerson(p *Person) bool {
	return p.Hidden || strings.TrimSpace(p.MergedInto) != ""
}

func alreadyLinked(person *Person, page WikiHit, slug string) bool {
	if person == nil || slug == "" {
		return false
	}
	if person.WikiSlug == slug && creatorTree(person.WikiTree) {
		return true
	}
	return page.Slug == slug && page.PersonID != "" && person.ID != "" && sameID(page.PersonID, person.ID)
}

func personHasAlias(p Person, alias string) bool {
	if sameName(p.Name, alias) {
		return true
	}
	for _, have := range p.Aliases {
		if sameName(have.Name, alias) {
			return true
		}
	}
	return false
}

func personHasShow(p Person, showID, role string) bool {
	for _, show := range p.Shows {
		if sameID(show.ShowCreatorID, showID) && show.Role == role {
			return true
		}
	}
	return false
}
