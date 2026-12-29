package people

import (
	"context"
	"slices"
	"strings"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/wiki"
)

// CreatePlan is Decide's write for one name. Write is false for a duplicate
// person and for two or more candidates. A single wiki page links that page
// and does not create a second one. No match creates one creator-tree stub.
type CreatePlan struct {
	Status     string
	Write      bool
	Name       string
	Aliases    []string
	Slug       string
	CreateStub bool
	LinkWiki   bool
	Person     *Person
	Wiki       *WikiHit
	Candidates []Candidate
}

// PlanCreate matches a name the same way Decide does. It does not write.
func PlanCreate(ctx context.Context, name string, aliases []string, roster []Person, pages []WikiHit) (CreatePlan, error) {
	name = NormalizeName(name)
	if name == "" {
		return CreatePlan{}, ErrEmptyName
	}
	aliases = cleanAliases(aliases)
	match := Decide(name, roster, pages)
	plan := CreatePlan{Name: name, Aliases: aliases, Candidates: match.Candidates}
	switch {
	case match.ExactPerson != nil:
		plan.Status = "duplicate"
		plan.Person = match.ExactPerson
		plan.Wiki = match.ExactWiki
		if match.ExactWiki != nil {
			plan.Slug = match.ExactWiki.Slug
		} else {
			plan.Slug = match.ExactPerson.WikiSlug
		}
	case len(match.Candidates) > 1 || !match.Write:
		plan.Status = "ambiguous"
	case match.ExactWiki != nil:
		plan.Status = "linked"
		plan.Write = true
		plan.LinkWiki = true
		plan.Wiki = match.ExactWiki
		plan.Slug = match.ExactWiki.Slug
	default:
		plan.Status = "created"
		plan.Write = true
		if runtimecfg.Bool(ctx, runtimecfg.WikiAutomaticPages) {
			plan.CreateStub = true
			plan.Slug = Slug(name)
		}
	}
	return plan, nil
}

// CandidateNames lists the display names Decide returned.
func CandidateNames(candidates []Candidate) []string {
	names := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		switch {
		case candidate.Person != nil && NormalizeName(candidate.Person.Name) != "":
			names = append(names, candidate.Person.Name)
		case candidate.Wiki != nil && NormalizeName(candidate.Wiki.Title) != "":
			names = append(names, candidate.Wiki.Title)
		case candidate.Wiki != nil && candidate.Wiki.Slug != "":
			names = append(names, candidate.Wiki.Slug)
		}
	}
	return names
}

// ApplyCreate performs PlanCreate. dryRun returns the person it would write
// and leaves the database unchanged. A plan with Write false writes nothing.
func (s *Store) ApplyCreate(ctx context.Context, plan CreatePlan, dryRun bool) (Person, error) {
	if plan.Write && NormalizeName(plan.Name) == "" {
		return Person{}, ErrEmptyName
	}
	if !plan.Write {
		if plan.Person != nil {
			return *plan.Person, nil
		}
		return Person{Name: plan.Name, Aliases: aliasRecords(plan.Aliases)}, nil
	}
	slug := plan.Slug
	if plan.Wiki != nil && plan.Wiki.Slug != "" {
		slug = plan.Wiki.Slug
	}
	if dryRun {
		preview := Person{Name: NormalizeName(plan.Name), Aliases: aliasRecords(plan.Aliases)}
		if plan.CreateStub || plan.LinkWiki {
			preview.WikiTree, preview.WikiSlug = WikiTree, slug
		}
		return preview, nil
	}
	if s.pool() == nil {
		return Person{}, ErrDatabaseUnavailable
	}
	person, err := s.Create(ctx, plan.Name, plan.Aliases, false)
	if err != nil {
		return Person{}, err
	}
	switch {
	case plan.CreateStub:
		if err := s.createStubPage(ctx, plan.Name, slug, person.ID); err != nil {
			return Person{}, err
		}
		person.WikiSlug = slug
		person.WikiTree = WikiTree
	case plan.LinkWiki:
		if err := s.LinkWiki(ctx, person.ID, slug, false); err != nil {
			return Person{}, err
		}
		person.WikiSlug = slug
		person.WikiTree = WikiTree
	}
	return person, nil
}

// ApplyBackfill runs a plan from PlanBackfill. dryRun returns the actions and
// writes nothing. DeletePage is never applied: a merge archives the loser page.
// Show membership stays on person_shows. The home creator is not set here.
func (s *Store) ApplyBackfill(ctx context.Context, plan BackfillPlan, dryRun bool) (BackfillPlan, error) {
	out := plan
	out.Actions = append([]Action(nil), plan.Actions...)
	if !runtimecfg.Bool(ctx, runtimecfg.WikiAutomaticPages) {
		out.Actions = slices.DeleteFunc(out.Actions, func(a Action) bool { return a.Kind == ActionCreateStub })
	}
	for i := range out.Actions {
		out.Actions[i].DeletePage = false
	}
	if dryRun {
		return out, nil
	}
	if s.pool() == nil {
		return BackfillPlan{}, ErrDatabaseUnavailable
	}
	cache := map[string]Person{}
	for _, action := range out.Actions {
		if err := s.applyAction(ctx, action, cache); err != nil {
			return BackfillPlan{}, err
		}
	}
	return out, nil
}

func (s *Store) applyAction(ctx context.Context, action Action, cache map[string]Person) error {
	switch action.Kind {
	case ActionLinkWiki:
		person, err := s.ensurePerson(ctx, action.PersonName, cache)
		if err != nil {
			return err
		}
		return s.LinkWiki(ctx, person.ID, action.WikiSlug, false)
	case ActionCreateStub:
		person, err := s.ensurePerson(ctx, action.PersonName, cache)
		if err != nil {
			return err
		}
		slug := action.WikiSlug
		if slug == "" {
			slug = Slug(action.PersonName)
		}
		return s.createStubPage(ctx, action.PersonName, slug, person.ID)
	case ActionAddAlias:
		person, err := s.ensurePerson(ctx, action.PersonName, cache)
		if err != nil {
			return err
		}
		updated, err := s.Update(ctx, person.ID, nil, []string{action.Alias}, false)
		if err != nil {
			return err
		}
		cache[personKey(action.PersonName)] = updated
		return nil
	case ActionAddShowRole:
		person, err := s.ensurePerson(ctx, action.PersonName, cache)
		if err != nil {
			return err
		}
		_, err = s.LinkShow(ctx, person.ID, action.ShowCreatorID, action.Role, false)
		return err
	case ActionMerge:
		_, err := s.Merge(ctx, action.FromSlug, action.IntoSlug, false)
		return err
	default:
		return nil
	}
}

func (s *Store) ensurePerson(ctx context.Context, name string, cache map[string]Person) (Person, error) {
	key := personKey(name)
	if person, ok := cache[key]; ok {
		return person, nil
	}
	roster, err := s.List(ctx, ListFilter{})
	if err != nil {
		return Person{}, err
	}
	for _, person := range roster {
		if sameName(person.Name, name) || personHasAlias(person, name) {
			cache[key] = person
			cache[personKey(person.Name)] = person
			return person, nil
		}
	}
	created, err := s.Create(ctx, name, nil, false)
	if err != nil {
		return Person{}, err
	}
	cache[key] = created
	return created, nil
}

func personKey(name string) string {
	return strings.ToLower(NormalizeName(name))
}

// createStubPage inserts one creator/<slug> stub when the page is missing,
// then links it back. An existing page is linked and not copied.
func (s *Store) createStubPage(ctx context.Context, title, slug, personID string) error {
	slug = Slug(slug)
	if slug == "" {
		slug = Slug(title)
	}
	pool := s.pool()
	if pool == nil {
		return ErrDatabaseUnavailable
	}
	var exists bool
	if err := func() error {
		v, err := sqlcQueries(pool).ApplyCreateStubPageArgs(ctx, WikiTree, slug)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&exists, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return err
	}
	if !exists {
		if _, err := wiki.New(s.db).Put(ctx, wiki.PutInput{
			Tree:             WikiTree,
			Slug:             slug,
			Title:            NormalizeName(title),
			Body:             "",
			ExpectedRevision: 0,
			Summary:          "Stub",
			Actor:            wiki.Actor{Kind: "system"},
		}); err != nil {
			return err
		}
	}
	return s.LinkWiki(ctx, personID, slug, false)
}
