// Package videoshows owns explicit video/show links and their legacy cache.
package videoshows

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

var (
	ErrVideoNotFound = errors.New("video not found")
	ErrShowNotFound  = errors.New("show not found")
)

type LinkInput struct {
	VideoID       pgtype.UUID
	ShowCreatorID pgtype.UUID
	TenantID      pgtype.UUID
	Source        string
	Confidence    *float32
	EpisodeNumber *int32
	EpisodeDate   *time.Time
	CreatedBy     string
}

type MutationResult struct {
	DryRun        bool   `json:"dry_run"`
	Action        string `json:"action"`
	VideoID       string `json:"video_id"`
	ShowID        string `json:"show_creator_id"`
	Changed       bool   `json:"changed"`
	ExplicitCount int    `json:"explicit_count"`
	EpisodeNumber *int32 `json:"episode_number,omitempty"`
}

type Service struct{ pool *pgxpool.Pool }

type queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// LinkTitleMatches adds a show only when the video has no explicit assignment.
// The channel fallback does not count as an assignment. Apply rechecks under
// the same video locks used by the single-video editor, even after a preview.
func (s *Service) LinkTitleMatches(ctx context.Context, tenantID pgtype.UUID, links []LinkInput, dryRun bool) ([]MutationResult, error) {
	if !tenantID.Valid {
		return nil, errors.New("tenant_id is required")
	}
	if len(links) == 0 {
		return []MutationResult{}, nil
	}
	show := links[0].ShowCreatorID
	ids := make([]pgtype.UUID, 0, len(links))
	seen := make(map[pgtype.UUID]bool, len(links))
	for i := range links {
		in := &links[i]
		in.TenantID = tenantID
		if in.Source == "" {
			in.Source = "manual"
		}
		if err := validate(*in); err != nil {
			return nil, err
		}
		if seen[in.VideoID] || in.ShowCreatorID != show {
			return nil, errors.New("title matches require distinct videos for one show")
		}
		seen[in.VideoID] = true
		ids = append(ids, in.VideoID)
	}
	sort.Slice(ids, func(i, j int) bool { return bytes.Compare(ids[i].Bytes[:], ids[j].Bytes[:]) < 0 })
	var options pgx.TxOptions
	if dryRun {
		options = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	}
	tx, err := s.pool.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := validateShow(ctx, tx, show); err != nil {
		return nil, err
	}
	lock := lockVideo
	if dryRun {
		lock = lockVideoRead
	}
	for _, id := range ids {
		if err := lock(ctx, tx, id, tenantID); err != nil {
			return nil, err
		}
	}
	q := sqlcQueries(tx)
	existing, err := q.ListEffectiveShowsForVideos(ctx, ids)
	if err != nil {
		return nil, err
	}
	byVideo := make(map[pgtype.UUID][]*db.ListEffectiveShowsForVideosRow)
	for _, row := range existing {
		if row.Source != "channel" {
			byVideo[row.VideoID] = append(byVideo[row.VideoID], row)
		}
	}
	out := make([]MutationResult, 0, len(links))
	for _, in := range links {
		r := planTitleMatch(in, byVideo[in.VideoID], dryRun)
		out = append(out, r)
		if dryRun || !r.Changed {
			continue
		}
		if err := writeLink(ctx, q, in); err != nil {
			return nil, err
		}
		if err := syncLegacyCache(ctx, tx, in.VideoID); err != nil {
			return nil, err
		}
	}
	if !dryRun {
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func planTitleMatch(in LinkInput, existing []*db.ListEffectiveShowsForVideosRow, dryRun bool) MutationResult {
	r := MutationResult{DryRun: dryRun, VideoID: in.VideoID.String(), ShowID: in.ShowCreatorID.String(), ExplicitCount: len(existing)}
	for _, row := range existing {
		if row.ShowCreatorID == in.ShowCreatorID {
			r.Action = "already_linked"
			r.EpisodeNumber = row.EpisodeNumber
			return r
		}
	}
	if len(existing) > 0 {
		r.Action = "other_show"
		return r
	}
	r.Action, r.Changed, r.ExplicitCount, r.EpisodeNumber = "upsert", true, 1, in.EpisodeNumber
	return r
}

func writeLink(ctx context.Context, q *db.Queries, in LinkInput) error {
	var date pgtype.Date
	if in.EpisodeDate != nil {
		date = pgtype.Date{Time: *in.EpisodeDate, Valid: true}
	}
	return q.ServiceLinkBatch2(ctx, &db.ServiceLinkBatch2Params{
		VideoID: in.VideoID, ShowCreatorID: in.ShowCreatorID, Source: in.Source,
		Confidence: in.Confidence, EpisodeNumber: in.EpisodeNumber, EpisodeDate: date, CreatedBy: in.CreatedBy,
	})
}

// Link validates tenant ownership and metadata before optionally writing the
// explicit relation. A dry run performs the same checks without writing.
func (s *Service) Link(ctx context.Context, in LinkInput, dryRun bool) (MutationResult, error) {
	if in.Source == "" {
		in.Source = "manual"
	}
	if err := validate(in); err != nil {
		return MutationResult{}, err
	}
	if dryRun {
		readTx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			return MutationResult{}, err
		}
		defer readTx.Rollback(ctx)
		if err := validateTargets(ctx, readTx, in.VideoID, in.ShowCreatorID, in.TenantID); err != nil {
			return MutationResult{}, err
		}
		return planLink(ctx, readTx, in)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MutationResult{}, err
	}
	defer tx.Rollback(ctx)
	if err = lockVideo(ctx, tx, in.VideoID, in.TenantID); err != nil {
		return MutationResult{}, err
	}
	if err = validateShow(ctx, tx, in.ShowCreatorID); err != nil {
		return MutationResult{}, err
	}
	var source string
	var confidence *float32
	var episodeNumber *int32
	var episodeDate *time.Time
	err = func() error {
		v, err := sqlcQueries(tx).ServiceLinkArgs(ctx, in.VideoID, in.ShowCreatorID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&source, v.Source); err != nil {
			return err
		}
		if err = sqlcAssign(&confidence, v.Confidence); err != nil {
			return err
		}
		if err = sqlcAssign(&episodeNumber, v.EpisodeNumber); err != nil {
			return err
		}
		if err = sqlcAssign(&episodeDate, v.EpisodeDate); err != nil {
			return err
		}
		return nil
	}()
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return MutationResult{}, err
	}
	exists := err == nil
	changed := !exists || source != in.Source || !equalFloat(confidence, in.Confidence) || !equalInt(episodeNumber, in.EpisodeNumber) || !equalDate(episodeDate, in.EpisodeDate)
	result := MutationResult{DryRun: dryRun, Action: "unchanged", VideoID: uuidString(in.VideoID), ShowID: uuidString(in.ShowCreatorID), Changed: changed}
	if changed {
		result.Action = "upsert"
		if exists {
			result.Action = "update"
		}
	}
	if changed {
		err = writeLink(ctx, sqlcQueries(tx), in)
		if err != nil {
			return MutationResult{}, err
		}
		if err = syncLegacyCache(ctx, tx, in.VideoID); err != nil {
			return MutationResult{}, err
		}
	}
	result.ExplicitCount, err = explicitCount(ctx, tx, in.VideoID)
	if err != nil {
		return MutationResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return MutationResult{}, err
	}
	return result, nil
}

func planLink(ctx context.Context, q queryer, in LinkInput) (MutationResult, error) {
	var source string
	var confidence *float32
	var episodeNumber *int32
	var episodeDate *time.Time
	err := func() error {
		v, err := sqlcQueries(q).ServicePlanLinkArgs(ctx, in.VideoID, in.ShowCreatorID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&source, v.Source); err != nil {
			return err
		}
		if err = sqlcAssign(&confidence, v.Confidence); err != nil {
			return err
		}
		if err = sqlcAssign(&episodeNumber, v.EpisodeNumber); err != nil {
			return err
		}
		if err = sqlcAssign(&episodeDate, v.EpisodeDate); err != nil {
			return err
		}
		return nil
	}()
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return MutationResult{}, err
	}
	exists := err == nil
	changed := !exists || source != in.Source || !equalFloat(confidence, in.Confidence) || !equalInt(episodeNumber, in.EpisodeNumber) || !equalDate(episodeDate, in.EpisodeDate)
	result := MutationResult{DryRun: true, Action: "unchanged", VideoID: uuidString(in.VideoID), ShowID: uuidString(in.ShowCreatorID), Changed: changed}
	if changed {
		result.Action = "upsert"
		if exists {
			result.Action = "update"
		}
	}
	result.ExplicitCount, err = explicitCount(ctx, q, in.VideoID)
	if changed && !exists {
		result.ExplicitCount++
	}
	return result, err
}

func (s *Service) Unlink(ctx context.Context, videoID, showID, tenantID pgtype.UUID, dryRun bool) (MutationResult, error) {
	if !videoID.Valid || !showID.Valid || !tenantID.Valid {
		return MutationResult{}, errors.New("video_id, show_creator_id, and tenant_id are required")
	}
	if dryRun {
		readTx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			return MutationResult{}, err
		}
		defer readTx.Rollback(ctx)
		if _, err := videoTenant(ctx, readTx, videoID, tenantID); err != nil {
			return MutationResult{}, err
		}
		return planUnlink(ctx, readTx, videoID, showID)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MutationResult{}, err
	}
	defer tx.Rollback(ctx)
	if err = lockVideo(ctx, tx, videoID, tenantID); err != nil {
		return MutationResult{}, err
	}
	var exists bool
	err = func() error {
		v, err := sqlcQueries(tx).ServiceUnlinkArgs(ctx, videoID, showID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&exists, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return MutationResult{}, err
	}
	result := MutationResult{DryRun: dryRun, Action: "unchanged", VideoID: uuidString(videoID), ShowID: uuidString(showID), Changed: exists}
	if exists {
		result.Action = "unlink"
	}
	if exists {
		if err = sqlcQueries(tx).ServiceUnlink2Args(ctx, videoID, showID); err != nil {
			return MutationResult{}, err
		}
		if err = syncLegacyCache(ctx, tx, videoID); err != nil {
			return MutationResult{}, err
		}
	}
	result.ExplicitCount, err = explicitCount(ctx, tx, videoID)
	if err != nil {
		return MutationResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return MutationResult{}, err
	}
	return result, nil
}

func planUnlink(ctx context.Context, q queryer, videoID, showID pgtype.UUID) (MutationResult, error) {
	var exists bool
	err := func() error {
		v, err := sqlcQueries(q).ServicePlanUnlinkArgs(ctx, videoID, showID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&exists, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return MutationResult{}, err
	}
	result := MutationResult{DryRun: true, Action: "unchanged", VideoID: uuidString(videoID), ShowID: uuidString(showID), Changed: exists}
	if exists {
		result.Action = "unlink"
	}
	result.ExplicitCount, err = explicitCount(ctx, q, videoID)
	if exists {
		result.ExplicitCount--
	}
	return result, err
}

// ReplaceLegacy preserves the old radio-picker contract for remaining callers:
// the submitted show replaces the full explicit set, and blank clears it.
func (s *Service) ReplaceLegacy(ctx context.Context, videoID, tenantID pgtype.UUID, showID *pgtype.UUID, actor string) error {
	if !videoID.Valid || !tenantID.Valid {
		return errors.New("video_id and tenant_id are required")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockVideo(ctx, tx, videoID, tenantID); err != nil {
		return err
	}
	if showID != nil {
		if !showID.Valid {
			return ErrShowNotFound
		}
		if err = validateShow(ctx, tx, *showID); err != nil {
			return err
		}
	}
	if err = sqlcQueries(tx).ServiceReplaceLegacyArgs(ctx, videoID); err != nil {
		return err
	}
	var primary pgtype.UUID
	if showID != nil {
		if err = sqlcQueries(tx).ServiceReplaceLegacy2Args(ctx, videoID, *showID, actor); err != nil {
			return err
		}
		primary = *showID
	}
	if err = sqlcQueries(tx).ServiceReplaceLegacy3(ctx, &db.ServiceReplaceLegacy3Params{
		ID: videoID, ShowCreatorID: primary, TenantID: tenantID,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) validateTargets(ctx context.Context, videoID, showID, tenantID pgtype.UUID) error {
	return validateTargets(ctx, s.pool, videoID, showID, tenantID)
}
func validateTargets(ctx context.Context, q queryer, videoID, showID, tenantID pgtype.UUID) error {
	if !videoID.Valid || !showID.Valid || !tenantID.Valid {
		return errors.New("video_id, show_creator_id, and tenant_id are required")
	}
	if _, err := videoTenant(ctx, q, videoID, tenantID); err != nil {
		return err
	}
	return validateShow(ctx, q, showID)
}
func (s *Service) videoTenant(ctx context.Context, videoID, tenantID pgtype.UUID) (pgtype.UUID, error) {
	return videoTenant(ctx, s.pool, videoID, tenantID)
}
func videoTenant(ctx context.Context, q queryer, videoID, tenantID pgtype.UUID) (pgtype.UUID, error) {
	var found pgtype.UUID
	err := func() error {
		v, err := sqlcQueries(q).ServiceVideoTenantArgs(ctx, videoID, tenantID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&found, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, ErrVideoNotFound
	}
	if err != nil {
		return pgtype.UUID{}, err
	}
	return found, nil
}
func (s *Service) validateShow(ctx context.Context, id pgtype.UUID) error {
	return validateShow(ctx, s.pool, id)
}
func validateShow(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id pgtype.UUID) error {
	var found bool
	err := func() error {
		v, err := sqlcQueries(q).ServiceValidateShowArgs(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&found, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return err
	}
	if !found {
		return ErrShowNotFound
	}
	return nil
}
func (s *Service) explicitCount(ctx context.Context, videoID pgtype.UUID) (int, error) {
	return explicitCount(ctx, s.pool, videoID)
}
func explicitCount(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, videoID pgtype.UUID) (int, error) {
	var n int
	err := func() error {
		v, err := sqlcQueries(q).ServiceExplicitCountArgs(ctx, videoID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&n, v); err != nil {
			return err
		}
		return nil
	}()
	return n, err
}
func lockVideo(ctx context.Context, tx pgx.Tx, videoID, tenantID pgtype.UUID) error {
	var found pgtype.UUID
	err := func() error {
		v, err := sqlcQueries(tx).ServiceLockVideoArgs(ctx, videoID, tenantID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&found, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrVideoNotFound
	}
	return err
}
func lockVideoRead(ctx context.Context, tx pgx.Tx, videoID, tenantID pgtype.UUID) error {
	var found pgtype.UUID
	err := func() error {
		v, err := sqlcQueries(tx).ServiceLockVideoReadArgs(ctx, videoID, tenantID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&found, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrVideoNotFound
	}
	return err
}

func syncLegacyCache(ctx context.Context, tx pgx.Tx, videoID pgtype.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE videos SET show_creator_id=(SELECT show_creator_id FROM video_shows WHERE video_id=$1 ORDER BY created_at,show_creator_id LIMIT 1),updated_at=NOW() WHERE id=$1 AND show_creator_id IS DISTINCT FROM (SELECT show_creator_id FROM video_shows WHERE video_id=$1 ORDER BY created_at,show_creator_id LIMIT 1)`, videoID)
	return err
}
func validate(in LinkInput) error {
	if !in.VideoID.Valid || !in.ShowCreatorID.Valid || !in.TenantID.Valid {
		return errors.New("video_id, show_creator_id, and tenant_id are required")
	}
	if in.Source != "manual" && in.Source != "auto" {
		return errors.New("source must be manual or auto")
	}
	if in.Confidence != nil && (math.IsNaN(float64(*in.Confidence)) || math.IsInf(float64(*in.Confidence), 0) || *in.Confidence < 0 || *in.Confidence > 1) {
		return errors.New("confidence must be between 0 and 1")
	}
	if in.EpisodeNumber != nil && *in.EpisodeNumber <= 0 {
		return errors.New("episode_number must be positive")
	}
	if in.EpisodeDate != nil && in.EpisodeDate.IsZero() {
		return errors.New("episode_date is invalid")
	}
	return nil
}
func equalFloat(a, b *float32) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
func equalInt(a, b *int32) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
func equalDate(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Format("2006-01-02") == b.Format("2006-01-02")
}
func uuidString(id pgtype.UUID) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", id.Bytes[0:4], id.Bytes[4:6], id.Bytes[6:8], id.Bytes[8:10], id.Bytes[10:16])
}
