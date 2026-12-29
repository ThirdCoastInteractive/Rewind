package topics

import (
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/wiki"
)

const (
	// OriginResolver is a context-window label the catalog invented.
	OriginResolver = "resolver"
	// OriginSystem is a generator write, including a tombstone repair.
	OriginSystem = "system"
	// OriginPerson is a page a person wrote. It may exist under the threshold.
	OriginPerson = "person"
)

// Threshold is when an auto-generated tag may become a wiki page.
// Zero values use the defaults: 8 moments across 2 or more channels.
type Threshold struct {
	Moments  int
	Channels int
}

// DefaultThreshold is 8 moments across 2 or more channels.
func DefaultThreshold() Threshold {
	return Threshold{Moments: 8, Channels: 2}
}

func (t Threshold) normalized() Threshold {
	if t.Moments <= 0 {
		t.Moments = 8
	}
	if t.Channels <= 0 {
		t.Channels = 2
	}
	return t
}

// Tag is one context-window label in the index, not a wiki page.
type Tag struct {
	Slug         string
	Title        string
	MomentCount  int
	ChannelCount int
	LastMomentAt time.Time
}

// PageView is the wiki page the gate is allowed to see.
type PageView struct {
	Slug   string
	Title  string
	Status string
	Origin string
}

// Sighting is one tagged moment.
type Sighting struct {
	Slug     string
	Title    string
	Origin   string
	Channel  string
	MomentAt time.Time
}

// Result is what one sighting or hand-written ensure did.
type Result struct {
	Slug        string
	PageCreated bool
	PageStatus  string
	Tombstoned  bool
	Tag         Tag
}

// writtenOrigin reports an ensure that means a person wrote the page.
// Resolver and system origins never qualify. Wiki seeds do not either;
// those pages already exist.
func writtenOrigin(origin string) bool {
	switch strings.ToLower(strings.TrimSpace(origin)) {
	case OriginPerson, "user", "human", "agent":
		return true
	default:
		return false
	}
}

type pageState struct {
	Exists bool
	Status string
}

type decision struct {
	CreatePage bool
	Tombstone  bool
}

// decide opens a wiki page for a person's ensure, or once for a tag that
// has reached the threshold. An archived or tombstoned slug never comes back.
func decide(origin string, tag Tag, page pageState, tombstoned bool, th Threshold) decision {
	th = th.normalized()
	if tombstoned || (page.Exists && page.Status == wiki.StatusArchived) {
		return decision{Tombstone: true}
	}
	if page.Exists {
		return decision{}
	}
	if writtenOrigin(origin) || (tag.MomentCount >= th.Moments && tag.ChannelCount >= th.Channels) {
		return decision{CreatePage: true}
	}
	return decision{}
}

type tagState struct {
	Tag
	channels map[string]struct{}
	aliases  []string
}

type pageRec struct {
	Slug   string
	Title  string
	Status string
	Origin string
}

// Index is the in-memory tag index and the wiki-page gate tests exercise.
type Index struct {
	Threshold Threshold
	tags      map[string]*tagState
	pages     map[string]*pageRec
	tomb      map[string]string // slug or alias -> canonical slug
}

// NewIndex returns an empty index. A zero threshold uses the defaults.
func NewIndex(th Threshold) *Index {
	idx := &Index{Threshold: th.normalized()}
	idx.init()
	return idx
}

func (idx *Index) init() {
	if idx.Threshold.Moments <= 0 || idx.Threshold.Channels <= 0 {
		idx.Threshold = idx.Threshold.normalized()
	}
	if idx.tags == nil {
		idx.tags = map[string]*tagState{}
	}
	if idx.pages == nil {
		idx.pages = map[string]*pageRec{}
	}
	if idx.tomb == nil {
		idx.tomb = map[string]string{}
	}
}

// See counts one tagged moment and maybe opens a wiki page.
func (idx *Index) See(in Sighting) Result {
	return idx.consider(in.Slug, in.Title, in.Origin, in.Channel, in.MomentAt, true)
}

// EnsureWritten opens a wiki page for a person even under the threshold.
// It does not count a moment and does not revive a tombstoned slug.
func (idx *Index) EnsureWritten(slug, title string) Result {
	return idx.consider(slug, title, OriginPerson, "", time.Time{}, false)
}

// Archive marks a page archived and tombstones its slug and aliases.
// Later sightings still count. The page is not created again or un-archived.
func (idx *Index) Archive(slug, title string, aliases []string) {
	idx.init()
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return
	}
	st := idx.state(slug, title)
	for _, a := range aliases {
		st.aliases = appendAlias(st.aliases, a)
	}
	title = st.Title
	if title == "" {
		title = slug
	}
	idx.pages[slug] = &pageRec{Slug: slug, Title: title, Status: wiki.StatusArchived, Origin: OriginSystem}
	idx.rememberTomb(slug, st.aliases)
}

// LookupTag returns the tag for a slug or a tombstoned alias.
func (idx *Index) LookupTag(slug string) (Tag, bool) {
	if idx == nil {
		return Tag{}, false
	}
	slug = idx.canonical(strings.TrimSpace(slug))
	st, ok := idx.tags[slug]
	if !ok || st == nil {
		return Tag{}, false
	}
	return st.Tag, true
}

// LookupPage returns the wiki page for a slug or a tombstoned alias.
func (idx *Index) LookupPage(slug string) (PageView, bool) {
	if idx == nil {
		return PageView{}, false
	}
	slug = idx.canonical(strings.TrimSpace(slug))
	p, ok := idx.pages[slug]
	if !ok || p == nil {
		return PageView{}, false
	}
	return PageView{Slug: p.Slug, Title: p.Title, Status: p.Status, Origin: p.Origin}, true
}

// PageCount is how many wiki pages this index has opened or archived.
func (idx *Index) PageCount() int {
	if idx == nil {
		return 0
	}
	return len(idx.pages)
}

// Skips reports a slug or alias the generator must not turn into a page.
func (idx *Index) Skips(slug string) bool {
	if idx == nil || idx.tomb == nil {
		return false
	}
	_, ok := idx.tomb[strings.TrimSpace(slug)]
	return ok
}

func (idx *Index) consider(slug, title, origin, channel string, at time.Time, count bool) Result {
	idx.init()
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return Result{}
	}
	slug = idx.canonical(slug)
	st := idx.state(slug, title)
	if count {
		st.MomentCount++
		if ch := strings.TrimSpace(channel); ch != "" {
			if st.channels == nil {
				st.channels = map[string]struct{}{}
			}
			st.channels[ch] = struct{}{}
			st.ChannelCount = len(st.channels)
		}
		if !at.IsZero() && at.After(st.LastMomentAt) {
			st.LastMomentAt = at
		}
	}
	ps := pageState{}
	if p, ok := idx.pages[slug]; ok && p != nil {
		ps = pageState{Exists: true, Status: p.Status}
	}
	_, tomb := idx.tomb[slug]
	d := decide(origin, st.Tag, ps, tomb, idx.Threshold)
	if d.Tombstone {
		idx.rememberTomb(slug, st.aliases)
		tomb = true
	}
	res := Result{Slug: slug, Tombstoned: tomb, Tag: st.Tag}
	if d.CreatePage {
		pageTitle := st.Title
		if pageTitle == "" {
			pageTitle = slug
		}
		idx.pages[slug] = &pageRec{Slug: slug, Title: pageTitle, Status: wiki.StatusStub, Origin: origin}
		res.PageCreated = true
	}
	if p, ok := idx.pages[slug]; ok && p != nil {
		res.PageStatus = p.Status
	}
	return res
}

func (idx *Index) canonical(slug string) string {
	if canon, ok := idx.tomb[slug]; ok && canon != "" {
		return canon
	}
	return slug
}

func (idx *Index) state(slug, title string) *tagState {
	st, ok := idx.tags[slug]
	if !ok || st == nil {
		st = &tagState{Tag: Tag{Slug: slug, Title: strings.TrimSpace(title)}}
		idx.tags[slug] = st
		return st
	}
	if st.Title == "" {
		st.Title = strings.TrimSpace(title)
	}
	return st
}

func (idx *Index) rememberTomb(slug string, aliases []string) {
	idx.tomb[slug] = slug
	for _, a := range aliases {
		a = strings.TrimSpace(a)
		if a != "" {
			idx.tomb[a] = slug
		}
	}
}

func appendAlias(have []string, alias string) []string {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return have
	}
	for _, a := range have {
		if a == alias {
			return have
		}
	}
	return append(have, alias)
}
