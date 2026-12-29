package wiki

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// BulkInput changes status for an explicit slug list or a wiki_list filter.
type BulkInput struct {
	Filter ListFilter
	Slugs  []string
	Action string
}

// BulkResult is the dry-run or the rows a real run changed.
type BulkResult struct {
	Count  int
	Slugs  []string
	Action string
}

// BulkStatus hides, archives, or restores pages. Dry-run is the caller's job:
// this method always writes. Call List or PreviewBulk first.
func (s *Store) BulkStatus(ctx context.Context, in BulkInput, actor Actor) (BulkResult, error) {
	var out BulkResult
	out.Action = in.Action
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return out, err
	}
	where, args, err := bulkWhere(tenant, in)
	if err != nil {
		return out, err
	}
	var set string
	switch in.Action {
	case "hide":
		set = "hidden = true"
	case "archive":
		set = "status = 'archived', hidden = false"
	case "restore":
		set = `hidden = false, status = CASE
			WHEN btrim(body) <> '' THEN 'real'
			WHEN window_count >= 8 THEN 'thin'
			ELSE 'stub' END`
	default:
		return out, fmt.Errorf("unknown bulk action %q", in.Action)
	}
	rows, err := s.db.Query(ctx, `UPDATE wiki_pages SET `+set+` WHERE `+where+` RETURNING slug`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return out, err
		}
		out.Slugs = append(out.Slugs, slug)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.Count = len(out.Slugs)
	if out.Count == 1 && (in.Action == "archive" || in.Action == "restore") {
		tree := in.Filter.Tree
		if tree == "" {
			tree = TreeTopic
		}
		_ = s.note(ctx, tenant, tree, out.Slugs[0], actor, bulkSummary(in.Action, 1, ""))
	}
	if len(out.Slugs) > 50 {
		out.Slugs = out.Slugs[:50]
	}
	return out, nil
}

// PreviewBulk returns the count and the first 50 slugs without writing.
func (s *Store) PreviewBulk(ctx context.Context, in BulkInput) (BulkResult, error) {
	var out BulkResult
	out.Action = in.Action
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return out, err
	}
	where, args, err := bulkWhere(tenant, in)
	if err != nil {
		return out, err
	}
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM wiki_pages WHERE `+where, args...).Scan(&out.Count); err != nil {
		return out, err
	}
	rows, err := s.db.Query(ctx, `SELECT slug FROM wiki_pages WHERE `+where+` ORDER BY window_count DESC, slug ASC LIMIT 50`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return out, err
		}
		out.Slugs = append(out.Slugs, slug)
	}
	return out, rows.Err()
}

func bulkWhere(tenant pgtype.UUID, in BulkInput) (string, []any, error) {
	if len(in.Slugs) > 0 {
		tree := in.Filter.Tree
		if !ValidTree(tree) {
			return "", nil, fmt.Errorf("tree is required")
		}
		return "tenant_id = $1 AND tree = $2 AND slug = ANY($3::text[])", []any{tenant, tree, in.Slugs}, nil
	}
	if !ValidTree(in.Filter.Tree) {
		return "", nil, fmt.Errorf("tree is required")
	}
	where, args := listWhere(tenant, in.Filter, false)
	return where, args, nil
}

// DeleteResult is a soft delete. The page row, revisions, links, and topic
// moments stay. Status becomes archived, which drops the page from lists and search.
type DeleteResult struct {
	Tree           string
	Slug           string
	Title          string
	PreviousStatus string
	Revision       int32
	AlreadyDeleted bool
}

// DeleteSummary is the revision log line for a soft delete.
func DeleteSummary(reason string) string {
	reason = strings.Join(strings.Fields(reason), " ")
	if len(reason) > 240 {
		reason = reason[:240]
	}
	if reason == "" {
		return "Deleted"
	}
	return "Deleted: " + reason
}

// SoftDelete hides a page the way a wiki deletion does. It does not remove the
// row, the revisions, the link graph, or the topic moments. A deleted page
// stays restorable. Deleting a page that is already deleted does not write
// another revision.
func (s *Store) SoftDelete(ctx context.Context, tree, slug, reason string, actor Actor) (DeleteResult, error) {
	var out DeleteResult
	if !ValidTree(tree) {
		return out, fmt.Errorf("unknown tree %q", tree)
	}
	slug = Slug(slug)
	if slug == "" {
		return out, fmt.Errorf("slug required")
	}
	if !actor.valid() {
		return out, fmt.Errorf("invalid actor kind %q", actor.Kind)
	}
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return out, err
	}
	q, tx, err := s.db.NewWithTX(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)

	var title, status string
	var rev int32
	err = func() error {
		v, err := sqlcQueries(tx).MomentsSoftDeleteArgs(ctx, tenant, tree, slug)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&title, v.Title); err != nil {
			return err
		}
		if err = sqlcAssign(&status, v.Status); err != nil {
			return err
		}
		if err = sqlcAssign(&rev, v.Revision); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrNotFound
		}
		return out, err
	}
	out = DeleteResult{Tree: tree, Slug: slug, Title: title, PreviousStatus: status, Revision: rev}
	if status == StatusArchived {
		out.AlreadyDeleted = true
		return out, nil
	}
	if err := sqlcQueries(tx).MomentsSoftDelete2Args(ctx, tenant, tree, slug); err != nil {
		return out, err
	}
	if err := s.noteTx(ctx, tx, q, tenant, tree, slug, actor, archiveRevisionSummary(reason, status)); err != nil {
		return out, err
	}
	if err := func() error {
		v, err := sqlcQueries(tx).MomentsSoftDelete3Args(ctx, tenant, tree, slug)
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

func bulkSummary(action string, n int, target string) string {
	switch action {
	case "archive":
		return fmt.Sprintf("Archived %d page", n)
	case "restore":
		return fmt.Sprintf("Restored %d page", n)
	case "hide":
		return fmt.Sprintf("Hid %d page", n)
	default:
		if target != "" {
			return target
		}
		return action
	}
}

// boundMomentsWhere matches the keep UPDATE and the dry-run count.
// A move uses the same predicate with the window ids in $5.
const boundMomentsWhere = `tenant_id = $1 AND topic_slug = $2 AND window_id = ANY($3::uuid[])`

// MoveMoments rebinds windows onto another topic and records both histories.
func (s *Store) MoveMoments(ctx context.Context, fromSlug string, windowIDs []pgtype.UUID, toSlug, toLabel string, actor Actor) (int, error) {
	fromSlug = Slug(fromSlug)
	toSlug = Slug(toSlug)
	if fromSlug == "" || toSlug == "" || fromSlug == toSlug {
		return 0, fmt.Errorf("from and to topics are required")
	}
	if len(windowIDs) == 0 {
		return 0, fmt.Errorf("window_ids are required")
	}
	if strings.TrimSpace(toLabel) == "" {
		toLabel = toSlug
	}
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return 0, err
	}
	q, tx, err := s.db.NewWithTX(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)

	if err := sqlcQueries(tx).MomentsMoveMomentsArgs(ctx, tenant, toSlug, toLabel); err != nil {
		return 0, err
	}
	if err := ensureTopicPage(ctx, q, tenant, toSlug, toLabel, actor); err != nil {
		return 0, err
	}
	if err := sqlcQueries(tx).MomentsMoveMoments2Args(ctx, tenant, fromSlug, toSlug, windowIDs); err != nil {
		return 0, err
	}
	tag, err := sqlcQueries(tx).MoveMomentsArgs(ctx, tenant, fromSlug, toSlug, toLabel, windowIDs)
	if err != nil {
		return 0, err
	}
	moved := int(tag)
	if moved == 0 {
		return 0, fmt.Errorf("no moments matched")
	}
	if err := s.noteTx(ctx, tx, q, tenant, TreeTopic, fromSlug, actor, fmt.Sprintf("Moved %d moments to %s", moved, toLabel)); err != nil {
		return 0, err
	}
	if err := s.noteTx(ctx, tx, q, tenant, TreeTopic, toSlug, actor, fmt.Sprintf("Moved %d moments from %s", moved, fromSlug)); err != nil {
		return 0, err
	}
	if err := s.RefreshTopicStats(ctx, tx, tenant, []string{fromSlug, toSlug}); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return moved, nil
}

// KeepMoments stores a confirmed label so the weak-match flag does not return.
func (s *Store) KeepMoments(ctx context.Context, slug string, windowIDs []pgtype.UUID, actor Actor) (int, error) {
	slug = Slug(slug)
	if slug == "" || len(windowIDs) == 0 {
		return 0, fmt.Errorf("topic and window_ids are required")
	}
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return 0, err
	}
	q, tx, err := s.db.NewWithTX(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	tag, err := sqlcQueries(tx).KeepMomentsArgs(ctx, tenant, slug, windowIDs)
	if err != nil {
		return 0, err
	}
	kept := int(tag)
	if kept == 0 {
		return 0, fmt.Errorf("no moments matched")
	}
	if err := s.noteTx(ctx, tx, q, tenant, TreeTopic, slug, actor, fmt.Sprintf("Kept %d moments on this topic", kept)); err != nil {
		return 0, err
	}
	if err := s.RefreshTopicStats(ctx, tx, tenant, []string{slug}); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return kept, nil
}

// CountBoundMoments is the dry-run match count. It uses the keep/move
// predicate (tenant, topic slug, window ids) and does not write.
func (s *Store) CountBoundMoments(ctx context.Context, slug string, windowIDs []pgtype.UUID) (int, error) {
	slug = Slug(slug)
	if slug == "" || len(windowIDs) == 0 {
		return 0, fmt.Errorf("topic and window_ids are required")
	}
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	if err := func() error {
		v, err := sqlcQueries(s.db).CountBoundMomentsArgs(ctx, tenant, slug, windowIDs)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&n, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return 0, err
	}
	return n, nil
}

func ensureTopicPage(ctx context.Context, q *db.Queries, tenant pgtype.UUID, slug, title string, actor Actor) error {
	_, err := q.GetWikiPage(ctx, &db.GetWikiPageParams{TenantID: tenant, Tree: TreeTopic, Slug: slug})
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	page, err := q.InsertWikiPage(ctx, &db.InsertWikiPageParams{
		TenantID:  tenant,
		Tree:      TreeTopic,
		Slug:      slug,
		Title:     title,
		Body:      "",
		UpdatedBy: actor.updatedBy(),
	})
	if err != nil {
		return err
	}
	_, err = q.InsertWikiRevision(ctx, &db.InsertWikiRevisionParams{
		TenantID:   tenant,
		Tree:       page.Tree,
		Slug:       page.Slug,
		Revision:   page.Revision,
		Title:      page.Title,
		Body:       page.Body,
		Summary:    "Opened for moved moments",
		ActorKind:  actorKind(actor),
		ActorID:    actor.ID,
		UserID:     actor.UserID,
		SessionID:  actor.SessionID,
		ClientName: actor.ClientName,
	})
	return err
}

func (s *Store) note(ctx context.Context, tenant pgtype.UUID, tree, slug string, actor Actor, summary string) error {
	q, tx, err := s.db.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := s.noteTx(ctx, tx, q, tenant, tree, slug, actor, summary); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) noteTx(ctx context.Context, tx pgx.Tx, q *db.Queries, tenant pgtype.UUID, tree, slug string, actor Actor, summary string) error {
	var rev int32
	var title, body string
	err := func() error {
		v, err := sqlcQueries(tx).MomentsNoteTxArgs(ctx, actor.updatedBy(), tenant, tree, slug)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&rev, v.Revision); err != nil {
			return err
		}
		if err = sqlcAssign(&title, v.Title); err != nil {
			return err
		}
		if err = sqlcAssign(&body, v.Body); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	_, err = q.InsertWikiRevision(ctx, &db.InsertWikiRevisionParams{
		TenantID:   tenant,
		Tree:       tree,
		Slug:       slug,
		Revision:   rev,
		Title:      title,
		Body:       body,
		Summary:    summary,
		ActorKind:  actorKind(actor),
		ActorID:    actor.ID,
		UserID:     actor.UserID,
		SessionID:  actor.SessionID,
		ClientName: actor.ClientName,
	})
	return err
}

func actorKind(actor Actor) string {
	if actor.Kind == "user" || actor.Kind == "agent" || actor.Kind == "system" {
		return actor.Kind
	}
	return "user"
}
