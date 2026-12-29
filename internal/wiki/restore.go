package wiki

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const restorePageSQL = `
SELECT title, status, body, revision
FROM wiki_pages
WHERE tenant_id = $1 AND tree = $2 AND slug = $3`

const restorePageLockSQL = `
SELECT title, status, body, revision
FROM wiki_pages
WHERE tenant_id = $1 AND tree = $2 AND slug = $3
FOR UPDATE`

var (
	errNotArchived = errors.New("wiki page is not archived")
	errTombstoned  = errors.New("wiki page is tombstoned")
)

// previousStatusRE reads a non-archived status recorded on a revision summary.
var previousStatusRE = regexp.MustCompile(`(?i)\b(?:previous status|status was)\s*[:=]?\s*(stub|thin|real)\b`)

// RestoreResult is a restored page, or the status a dry run would write.
type RestoreResult struct {
	Tree          string
	Slug          string
	Title         string
	CurrentStatus string
	Status        string
	Revision      int32
}

type restoreQuery interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// RestoreStatus is the status an archived page returns to.
// A non-archived status on the last revision summary wins.
// Otherwise an empty body is a stub and any other body is thin.
func RestoreStatus(body, lastRevisionSummary string) string {
	if status, ok := statusFromSummary(lastRevisionSummary); ok {
		return status
	}
	if strings.TrimSpace(body) == "" {
		return StatusStub
	}
	return StatusThin
}

// archiveRevisionSummary records the status a later restore can read back.
// DeleteSummary itself stays the short log line the tool returns.
func archiveRevisionSummary(reason, previous string) string {
	summary := DeleteSummary(reason)
	switch previous {
	case StatusStub, StatusThin, StatusReal:
		return summary + " previous status: " + previous
	default:
		return summary
	}
}

func statusFromSummary(summary string) (string, bool) {
	m := previousStatusRE.FindStringSubmatch(summary)
	if len(m) != 2 {
		return "", false
	}
	switch strings.ToLower(m[1]) {
	case StatusStub, StatusThin, StatusReal:
		return strings.ToLower(m[1]), true
	default:
		return "", false
	}
}

// Restore puts an archived page back. dryRun reads and writes nothing.
// A topic row listed in topic_tombstones is left archived.
func (s *Store) Restore(ctx context.Context, tree, slug string, dryRun bool, actor Actor) (RestoreResult, error) {
	var out RestoreResult
	if !ValidTree(tree) {
		return out, fmt.Errorf("unknown tree %q", tree)
	}
	slug = Slug(slug)
	if slug == "" {
		return out, fmt.Errorf("slug required")
	}
	if !dryRun && !actor.valid() {
		return out, fmt.Errorf("invalid actor kind %q", actor.Kind)
	}
	if s == nil || s.db == nil || s.db.Pool == nil {
		return out, fmt.Errorf("a database is required")
	}
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return out, err
	}
	if dryRun {
		return readRestore(ctx, s.db, tenant, tree, slug, false)
	}
	return s.restoreWrite(ctx, tenant, tree, slug, actor)
}

func (s *Store) restoreWrite(ctx context.Context, tenant pgtype.UUID, tree, slug string, actor Actor) (RestoreResult, error) {
	var out RestoreResult
	q, tx, err := s.db.NewWithTX(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	out, err = readRestore(ctx, tx, tenant, tree, slug, true)
	if err != nil {
		return out, err
	}
	tag, err := sqlcQueries(tx).RestoreUpdateArgs(ctx, tenant, tree, slug, out.Status)
	if err != nil {
		return out, err
	}
	if tag == 0 {
		return out, errNotArchived
	}
	if err := s.noteTx(ctx, tx, q, tenant, tree, slug, actor, "Restored"); err != nil {
		return out, err
	}
	if err := func() error {
		v, err := sqlcQueries(tx).RestoreRevisionArgs(ctx, tenant, tree, slug)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&out.Revision, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return out, err
	}
	if err := tx.Commit(ctx); err != nil {
		return out, err
	}
	return out, nil
}

func readRestore(ctx context.Context, q restoreQuery, tenant pgtype.UUID, tree, slug string, lock bool) (RestoreResult, error) {
	var out RestoreResult
	sqlText := restorePageSQL
	if lock {
		sqlText = restorePageLockSQL
	}
	var title, status, body string
	var rev int32
	err := q.QueryRow(ctx, sqlText, tenant, tree, slug).Scan(&title, &status, &body, &rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	if status != StatusArchived {
		return out, errNotArchived
	}
	if tree == TreeTopic {
		tomb, err := topicTombstoned(ctx, q, tenant, slug)
		if err != nil {
			return out, err
		}
		if tomb {
			return out, errTombstoned
		}
	}
	summary, err := lastRevisionSummary(ctx, q, tenant, tree, slug)
	if err != nil {
		return out, err
	}
	return RestoreResult{
		Tree: tree, Slug: slug, Title: title,
		CurrentStatus: status,
		Status:        RestoreStatus(body, summary),
		Revision:      rev,
	}, nil
}

func topicTombstoned(ctx context.Context, q restoreQuery, tenant pgtype.UUID, slug string) (bool, error) {
	var one int
	err := func() error {
		v, err := sqlcQueries(q).RestoreTombstoneArgs(ctx, tenant, slug)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&one, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func lastRevisionSummary(ctx context.Context, q restoreQuery, tenant pgtype.UUID, tree, slug string) (string, error) {
	var summary string
	err := func() error {
		v, err := sqlcQueries(q).RestoreLastSummaryArgs(ctx, tenant, tree, slug)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&summary, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return summary, err
}
