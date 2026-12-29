package creative

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

var ErrConflict = errors.New("production changed, reload before editing")
var ErrMissing = errors.New("production or revision not found")
var itemKey = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:-]{0,159}$`)

type Change struct {
	// Only a provider action can advance the reserved generation ledger.
	generationID     string
	ExpectedRevision int64    `json:"expected_revision"`
	OperationKey     string   `json:"operation_key"`
	Name             string   `json:"name,omitempty"`
	Summary          string   `json:"summary,omitempty"`
	Put              []Item   `json:"put,omitempty"`
	Delete           []string `json:"delete,omitempty"`
	Restore          int64    `json:"restore,omitempty"`
	DryRun           bool     `json:"dry_run,omitempty"`
}
type Overview struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Revision int64          `json:"revision"`
	Updated  time.Time      `json:"updated"`
	Counts   map[string]int `json:"counts"`
	Review   int            `json:"review"`
	Ready    []string       `json:"ready"`
	Blocked  []string       `json:"blocked"`
}

func accepted(i Item) bool { return i.Status == "approved" || i.Status == "locked" }
func overview(p Project) Overview {
	o := Overview{ID: p.ID, Name: p.Name, Revision: p.Revision, Counts: map[string]int{}, Ready: []string{}, Blocked: []string{}}
	for _, id := range slices.Sorted(maps.Keys(p.Items)) {
		i := p.Items[id]
		o.Counts[i.Kind]++
		if i.Status == "proposed" {
			o.Review++
		}
		if accepted(i) || i.Status == "rejected" || i.Status == "superseded" {
			continue
		}
		if i.Kind != "task" && i.Kind != "comment" && i.Kind != "generation" && i.Status != "proposed" {
			continue
		}
		blocked := false
		for _, dep := range i.Refs {
			if !accepted(p.Items[dep]) {
				blocked = true
				break
			}
		}
		if blocked && i.Kind == "task" {
			o.Blocked = append(o.Blocked, id)
		} else {
			o.Ready = append(o.Ready, id)
		}
	}
	slices.SortStableFunc(o.Ready, func(a, b string) int {
		x, _ := p.Items[a].Data["priority"].(float64)
		y, _ := p.Items[b].Data["priority"].(float64)
		if x > y {
			return -1
		}
		if y > x {
			return 1
		}
		return 0
	})
	return o
}
func validate(p Project) error {
	if strings.TrimSpace(p.Name) == "" || len(p.Name) > 200 || len(p.Items) > 5000 {
		return errors.New("use a project name of 1–200 bytes and up to 5000 items")
	}
	for id, i := range p.Items {
		if id != i.ID || !itemKey.MatchString(id) || !itemKey.MatchString(i.Kind) || len(i.Name) > 512 || strings.TrimSpace(i.Name) == "" || i.Data == nil {
			return fmt.Errorf("invalid item %q, supply id, kind, name and data", id)
		}
		switch i.Status {
		case "draft", "proposed", "approved", "locked", "rejected", "superseded":
		default:
			return fmt.Errorf("invalid approval status for %s", id)
		}
		for _, ref := range i.Refs {
			if ref == id || p.Items[ref].ID == "" {
				return fmt.Errorf("%s has invalid reference %q", id, ref)
			}
		}
		if i.Kind == "task" && accepted(i) {
			for _, ref := range i.Refs {
				if !accepted(p.Items[ref]) {
					return fmt.Errorf("approve dependency %s before finishing %s", ref, id)
				}
			}
		}
	}
	seen := map[string]int{}
	var visit func(string) error
	visit = func(id string) error {
		if seen[id] == 1 {
			return fmt.Errorf("task dependency loop at %s", id)
		}
		if seen[id] == 2 || p.Items[id].Kind != "task" {
			return nil
		}
		seen[id] = 1
		for _, ref := range p.Items[id].Refs {
			if err := visit(ref); err != nil {
				return err
			}
		}
		seen[id] = 2
		return nil
	}
	for id := range p.Items {
		if err := visit(id); err != nil {
			return err
		}
	}
	for _, check := range validators {
		if err := check(p); err != nil {
			return err
		}
	}
	return nil
}
func revise(p Project, c Change, restore *Project) (Project, error) {
	if p.Revision != c.ExpectedRevision {
		return Project{}, ErrConflict
	}
	prev := p.Items
	if restore != nil {
		if len(c.Put)+len(c.Delete) > 0 || c.Name != "" {
			return Project{}, errors.New("restore is a separate change")
		}
		p.Items = restore.Items
		p.Name = restore.Name
	} else {
		if c.Name != "" {
			p.Name = strings.TrimSpace(c.Name)
		}
		p.Items = maps.Clone(prev)
		if p.Items == nil {
			p.Items = map[string]Item{}
		}
		touched := map[string]bool{}
		for _, id := range c.Delete {
			if _, ok := p.Items[id]; !ok {
				return Project{}, fmt.Errorf("missing item %q", id)
			}
			delete(p.Items, id)
			touched[id] = true
		}
		for _, i := range c.Put {
			if touched[i.ID] {
				return Project{}, fmt.Errorf("repeated change for %q", i.ID)
			}
			if old, ok := prev[i.ID]; ok && old.Kind != i.Kind {
				return Project{}, errors.New("item kind cannot change")
			}
			if i.Status == "" {
				i.Status = "draft"
			}
			if i.Data == nil {
				i.Data = map[string]any{}
			}
			p.Items[i.ID] = i
			touched[i.ID] = true
		}
	}
	for id, old := range prev {
		if old.Status != "locked" {
			continue
		}
		next := p.Items[id]
		if next.Status == "approved" {
			next.Status = "locked"
		}
		if !reflect.DeepEqual(old, next) {
			return Project{}, fmt.Errorf("unlock %s in a separate revision by setting it to approved", id)
		}
	}
	if err := checkVisualRevision(prev, p.Items, c.generationID); err != nil {
		return Project{}, err
	}
	p.Revision++
	return p, validate(p)
}
func projectID(id string) (pgtype.UUID, error) {
	var u pgtype.UUID
	if err := u.Scan(id); err != nil || !u.Valid {
		return u, errors.New("valid project UUID required")
	}
	return u, nil
}
func (s Service) List(ctx context.Context) ([]Overview, error) {
	rows, err := s.DB.Queries(ctx).CreativeProjects(ctx, &db.CreativeProjectsParams{OwnerID: s.UserID, TenantID: s.TenantID})
	if err != nil {
		return nil, err
	}
	out := make([]Overview, len(rows))
	for j, row := range rows {
		if err = json.Unmarshal(row.Overview, &out[j]); err != nil {
			return nil, err
		}
		out[j].Updated = row.CreatedAt.Time
	}
	slices.SortFunc(out, func(a, b Overview) int { return b.Updated.Compare(a.Updated) })
	return out, nil
}
func (s Service) History(ctx context.Context, id string, before int64) ([]*db.CreativeHistoryRow, error) {
	u, err := projectID(id)
	if err != nil {
		return nil, err
	}
	return s.DB.Queries(ctx).CreativeHistory(ctx, &db.CreativeHistoryParams{OwnerID: s.UserID, TenantID: s.TenantID, ProjectID: u, Column4: before})
}
func (s Service) read(ctx context.Context, id string, rev int64, key, hash string) (Project, error) {
	var p Project
	u, err := projectID(id)
	if err != nil {
		return p, err
	}
	row, err := s.DB.Queries(ctx).CreativeRead(ctx, &db.CreativeReadParams{OwnerID: s.UserID, TenantID: s.TenantID, ProjectID: u, Column4: rev, Column5: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrMissing
	}
	if err != nil {
		return p, err
	}
	if key != "" && row.RequestHash != hash {
		return p, fmt.Errorf("%w, operation key reused for different request", ErrConflict)
	}
	err = json.Unmarshal(row.Document, &p)
	return p, err
}
func (s Service) Read(ctx context.Context, id string, rev int64) (Project, error) {
	return s.read(ctx, id, rev, "", "")
}
func (s Service) Apply(ctx context.Context, id string, c Change) (Project, error) {
	var empty Project
	if !s.UserID.Valid || !s.TenantID.Valid || c.ExpectedRevision < 0 || c.Restore < 0 || strings.TrimSpace(c.OperationKey) == "" || len(c.OperationKey) > 200 || len(c.Summary) > 512 {
		return empty, errors.New("user, workspace, expected_revision and 1–200 byte operation_key required, summary up to 512 bytes")
	}
	if id == "" && c.ExpectedRevision == 0 {
		id = uuid.NewSHA1(s.UserID.Bytes, []byte("creative/"+c.OperationKey)).String()
	}
	u, err := projectID(id)
	if err != nil {
		return empty, err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return empty, err
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(raw))
	replay := func() (Project, error) { return s.read(ctx, id, 0, c.OperationKey, hash) }
	if !c.DryRun {
		if p, e := replay(); !errors.Is(e, ErrMissing) {
			return p, e
		}
	}
	p, err := s.Read(ctx, id, 0)
	if errors.Is(err, ErrMissing) && c.ExpectedRevision == 0 {
		p = Project{ID: u.String()}
	} else if err != nil {
		return empty, err
	}
	var restore *Project
	if c.Restore > 0 {
		old, e := s.Read(ctx, id, c.Restore)
		if e != nil {
			return empty, e
		}
		restore = &old
	}
	next, err := revise(p, c, restore)
	if err != nil {
		if errors.Is(err, ErrConflict) && !c.DryRun {
			if saved, e := replay(); !errors.Is(e, ErrMissing) {
				return saved, e
			}
		}
		return empty, err
	}
	doc, err := json.Marshal(next)
	if err != nil || len(doc) > 8<<20 {
		return empty, errors.New("production exceeds 8 MiB, link media by ID")
	}
	if c.DryRun {
		return next, nil
	}
	summary, _ := json.Marshal(overview(next))
	writer := s.writer
	if writer == nil {
		writer = s.DB.Queries(ctx)
	}
	err = writer.CreativeAppend(ctx, &db.CreativeAppendParams{OwnerID: s.UserID, TenantID: s.TenantID, ProjectID: u, Revision: next.Revision, OperationKey: c.OperationKey, RequestHash: hash, Actor: s.Actor.Kind + " " + s.Actor.Name + " " + s.Actor.ID, Summary: c.Summary, Document: doc, Overview: summary})
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		if saved, e := replay(); !errors.Is(e, ErrMissing) {
			return saved, e
		}
		return empty, ErrConflict
	}
	if err != nil {
		return empty, err
	}
	return next, nil
}
func Catalog() map[string]map[string]any {
	out := map[string]map[string]any{}
	for k, v := range actions {
		out[k] = map[string]any{"description": v.Description, "write": v.Write}
	}
	return out
}
func (s Service) Run(ctx context.Context, id, name string, args map[string]any, write bool) (Result, error) {
	spec, ok := actions[name]
	if !ok {
		return Result{}, errors.New("unknown production action")
	}
	if spec.Write && !write {
		return Result{}, errors.New("editing access required")
	}
	p, err := s.Read(ctx, id, 0)
	if err != nil {
		return Result{}, err
	}
	if args == nil {
		args = map[string]any{}
	}
	// These actions derive a Change from the original selection. On a retry
	// rebuild that same Change before Apply checks its operation key and hash.
	switch name {
	case "brand_attach", "claim", "revise_text":
		revision := int64(vnum(args, "expected_revision"))
		if revision > 0 && revision < p.Revision && args["dry_run"] != true {
			p, err = s.Read(ctx, id, revision)
			if err != nil {
				return Result{}, err
			}
		}
	}
	result, err := spec.Run(ctx, s, p, args)
	if err == nil {
		if linkErr := s.linkTimeline(ctx, p, name, result); linkErr != nil {
			return Result{}, fmt.Errorf("timeline created but dashboard link failed, retry the same request: %w", linkErr)
		}
	}
	return result, err
}
