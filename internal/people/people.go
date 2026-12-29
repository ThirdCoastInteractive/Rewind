// Package people models one human separately from the shows they appear on.
// Shows stay creators. Wiki pages stay in the creator tree. There is no person
// wiki tree, and a diarization speaker label is not a person name.
package people

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	RoleHost    = "host"
	RoleCoHost  = "co-host"
	RoleGuest   = "guest"
	RoleSubject = "subject"

	// WikiTree is the only tree a person page lives in.
	WikiTree = "creator"

	ViaName  = "name"
	ViaAlias = "alias"
	ViaTitle = "title"
	ViaSlug  = "slug"
)

const statusArchived = "archived"

// ErrUnknownRole is returned for a role outside host, co-host, guest, subject,
// and the legacy creator_hosts value regular.
var ErrUnknownRole = errors.New("unknown role")

// Alias is an extra name for one person. Offensive aliases still match.
// They are not safe as a title or a caption.
type Alias struct {
	Name      string `json:"name"`
	Offensive bool   `json:"offensive"`
}

// Person is one human. CreatorID is an optional home creator, never a show.
// Aliases includes offensive names. person_aliases is the source of truth.
type Person struct {
	ID         string
	Name       string
	Aliases    []Alias
	WikiTree   string
	WikiSlug   string
	CreatorID  string
	MergedInto string
	Hidden     bool
	Shows      []ShowLink
}

// WikiHit is a creator-tree page. CreatorID is the page's creator row.
// It is not the person's identity: a show page shared by several hosts must
// not be copied onto the person.
type WikiHit struct {
	Tree      string
	Slug      string
	Title     string
	CreatorID string
	PersonID  string
	Status    string
}

// Candidate is one person, one wiki page, or a person folded with their page.
type Candidate struct {
	Person *Person
	Wiki   *WikiHit
	Via    string
}

// MatchResult is Decide's answer for a name.
// Zero Candidates and Write means create a person.
// One candidate sets ExactPerson and/or ExactWiki and Write.
// Two or more candidates set Write false and leave the exact pointers nil.
type MatchResult struct {
	ExactPerson *Person
	ExactWiki   *WikiHit
	Candidates  []Candidate
	Write       bool
}

// Single reports a unique person or wiki match.
func (m MatchResult) Single() bool {
	return m.Write && len(m.Candidates) == 1
}

// NeedsCreate reports that the name matched nothing and a person may be created.
func (m MatchResult) NeedsCreate() bool {
	return m.Write && len(m.Candidates) == 0 && m.ExactPerson == nil && m.ExactWiki == nil
}

// ShowLink is one role on one show. Empty dates mean the column stays NULL.
// ShowName is the creator display name. It is empty when the row could not
// be joined, and that gap is partial data.
type ShowLink struct {
	PersonID      string
	ShowCreatorID string
	ShowName      string
	Role          string
	StartsOn      string
	EndsOn        string
}

// WikiURL is the creator-tree page for a slug. An empty slug has no URL.
func WikiURL(slug string) string {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return ""
	}
	return "/wiki/" + WikiTree + "/" + slug
}

var slugKeep = regexp.MustCompile(`[^a-z0-9]+`)

// NormalizeName trims and collapses whitespace. Matching is case-insensitive.
func NormalizeName(name string) string {
	return strings.Join(strings.Fields(name), " ")
}

func sameName(a, b string) bool {
	return strings.EqualFold(NormalizeName(a), NormalizeName(b))
}

// SafeLabel is the string safe to put on a title or a caption.
// A label that equals an offensive alias, using the same folding as sameName,
// returns the display name. An empty label returns the display name.
// Any other label is returned trimmed.
func SafeLabel(displayName string, aliases []Alias, label string) string {
	displayName = NormalizeName(displayName)
	label = strings.TrimSpace(label)
	if label == "" {
		return displayName
	}
	for _, alias := range aliases {
		if alias.Offensive && sameName(alias.Name, label) {
			return displayName
		}
	}
	return label
}

// Slug is the wiki slug for a display name: lowercase, hyphens, slashes flattened.
// Paths are creator/<slug>.
func Slug(name string) string {
	name = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(name, "/", " ")))
	if name == "" {
		return ""
	}
	name = slugKeep.ReplaceAllString(name, "-")
	return strings.Trim(name, "-")
}

// MigrateRole maps a stored role onto host, co-host, guest, or subject.
// creator_hosts role regular becomes guest. Any other value is an error.
func MigrateRole(role string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case RoleHost:
		return RoleHost, nil
	case RoleCoHost:
		return RoleCoHost, nil
	case RoleGuest, "regular":
		return RoleGuest, nil
	case RoleSubject:
		return RoleSubject, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnknownRole, role)
	}
}

// ValidateShowLink checks ids, role, and optional YYYY-MM-DD dates.
func ValidateShowLink(link ShowLink) error {
	if _, err := MigrateRole(link.Role); err != nil {
		return err
	}
	if _, err := uuid.Parse(link.PersonID); err != nil {
		return fmt.Errorf("person id: %w", err)
	}
	if _, err := uuid.Parse(link.ShowCreatorID); err != nil {
		return fmt.Errorf("show creator id: %w", err)
	}
	if err := checkDate("starts_on", link.StartsOn); err != nil {
		return err
	}
	if err := checkDate("ends_on", link.EndsOn); err != nil {
		return err
	}
	if link.StartsOn != "" && link.EndsOn != "" && link.EndsOn < link.StartsOn {
		return errors.New("ends_on before starts_on")
	}
	return nil
}

func checkDate(label, value string) error {
	if value == "" {
		return nil
	}
	if _, err := time.Parse("2006-01-02", value); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	return nil
}

func creatorTree(tree string) bool {
	return tree == "" || tree == WikiTree
}

// Decide matches a name to people and creator-tree pages.
// It compares person name, person alias, wiki title, and wiki slug.
// It does not consult diarization speaker labels.
func Decide(name string, people []Person, pages []WikiHit) MatchResult {
	if NormalizeName(name) == "" {
		return MatchResult{}
	}
	var personHits []Person
	var personVias []string
	for _, p := range people {
		if p.Hidden || strings.TrimSpace(p.MergedInto) != "" {
			continue
		}
		via := matchPerson(p, name)
		if via == "" {
			continue
		}
		personHits = append(personHits, p)
		personVias = append(personVias, via)
	}
	var wikiHits []WikiHit
	var wikiVias []string
	for _, w := range pages {
		if !creatorTree(w.Tree) || w.Status == statusArchived {
			continue
		}
		via := matchWiki(w, name)
		if via == "" {
			continue
		}
		wikiHits = append(wikiHits, w)
		wikiVias = append(wikiVias, via)
	}

	used := make([]bool, len(wikiHits))
	candidates := make([]Candidate, 0, len(personHits)+len(wikiHits))
	for i, p := range personHits {
		c := Candidate{Person: clonePerson(p), Via: personVias[i]}
		if w, idx, ok := foldWiki(p, personHits, wikiHits); ok {
			c.Wiki = cloneWiki(w)
			used[idx] = true
		}
		candidates = append(candidates, c)
	}
	for i, w := range wikiHits {
		if used[i] {
			continue
		}
		candidates = append(candidates, Candidate{Wiki: cloneWiki(w), Via: wikiVias[i]})
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidateKey(candidates[i]) < candidateKey(candidates[j])
	})

	out := MatchResult{Candidates: candidates, Write: len(candidates) < 2}
	if len(candidates) == 1 {
		out.ExactPerson = candidates[0].Person
		out.ExactWiki = candidates[0].Wiki
	}
	if len(candidates) == 0 {
		out.Candidates = nil
		out.Write = true
	}
	return out
}

func matchPerson(p Person, raw string) string {
	slug := Slug(raw)
	if sameName(p.Name, raw) || (slug != "" && Slug(p.Name) == slug) {
		return ViaName
	}
	for _, alias := range p.Aliases {
		if sameName(alias.Name, raw) || (slug != "" && Slug(alias.Name) == slug) {
			return ViaAlias
		}
	}
	if p.WikiSlug != "" && slug != "" && p.WikiSlug == slug && creatorTree(p.WikiTree) {
		return ViaSlug
	}
	return ""
}

func matchWiki(w WikiHit, raw string) string {
	slug := Slug(raw)
	if sameName(w.Title, raw) || (slug != "" && w.Title != "" && Slug(w.Title) == slug) {
		return ViaTitle
	}
	if slug != "" && w.Slug == slug {
		return ViaSlug
	}
	return ""
}

func foldWiki(p Person, people []Person, pages []WikiHit) (WikiHit, int, bool) {
	idxs := make([]int, 0, 1)
	for i, w := range pages {
		if !corresponds(p, w) {
			continue
		}
		if correspondingPeople(w, people) != 1 {
			continue
		}
		idxs = append(idxs, i)
	}
	if len(idxs) != 1 {
		return WikiHit{}, 0, false
	}
	return pages[idxs[0]], idxs[0], true
}

func correspondingPeople(w WikiHit, people []Person) int {
	n := 0
	for _, p := range people {
		if corresponds(p, w) {
			n++
		}
	}
	return n
}

func corresponds(p Person, w WikiHit) bool {
	if w.PersonID != "" && p.ID != "" && !sameID(w.PersonID, p.ID) {
		return false
	}
	if w.PersonID != "" && p.ID != "" && sameID(w.PersonID, p.ID) {
		return true
	}
	if p.WikiSlug != "" && w.Slug == p.WikiSlug && creatorTree(p.WikiTree) {
		return true
	}
	if w.Slug != "" && w.Slug == Slug(p.Name) {
		return true
	}
	if w.Title != "" && sameName(w.Title, p.Name) {
		return true
	}
	for _, alias := range p.Aliases {
		if sameName(w.Title, alias.Name) || (w.Slug != "" && w.Slug == Slug(alias.Name)) {
			return true
		}
	}
	return false
}

func sameID(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func candidateKey(c Candidate) string {
	name := ""
	id := ""
	if c.Person != nil {
		name = strings.ToLower(NormalizeName(c.Person.Name))
		id = strings.ToLower(c.Person.ID)
	}
	slug := ""
	if c.Wiki != nil {
		slug = c.Wiki.Slug
	}
	kind := "wiki"
	if c.Person != nil {
		kind = "person"
	}
	return kind + "\x00" + name + "\x00" + id + "\x00" + slug + "\x00" + c.Via
}

func clonePerson(p Person) *Person {
	cp := p
	if p.Aliases != nil {
		cp.Aliases = append([]Alias(nil), p.Aliases...)
	}
	if p.Shows != nil {
		cp.Shows = append([]ShowLink(nil), p.Shows...)
	}
	return &cp
}

func cloneWiki(w WikiHit) *WikiHit {
	cp := w
	return &cp
}
