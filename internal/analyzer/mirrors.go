package analyzer

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/osint"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// Cluster is one near-duplicate transcript group that includes the channel.
type Cluster struct {
	ID      pgtype.UUID
	Members []Member
}

// Member is one copy in a cluster. Offset is nil when alignment was not measured.
type Member struct {
	Title       string
	VideoID     pgtype.UUID
	ChannelName string
	Canonical   bool
	Offset      *float64
	Media       string
	Src         string
}

// OffsetLabel is empty when alignment was not measured. Callers must not map a
// timestamp across copies in that case.
func (m Member) OffsetLabel() string {
	return offsetLabel(m.Offset)
}

// Mirrors clusters near-duplicate transcripts. Tick handles one transcript.
type Mirrors struct {
	store mirrorStore
}

type dbConn interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

// New builds a worker from the database pool (*db.DatabaseConnection embeds it).
func New(db dbConn) *Mirrors {
	if db == nil {
		return &Mirrors{}
	}
	return &Mirrors{store: pgStore{q: db}}
}

// Tick processes one transcript. A missing schema is a no-op so maintenance can
// run before the analyzer migrations are applied.
func (m *Mirrors) Tick(ctx context.Context) error {
	if m == nil || m.store == nil {
		return nil
	}
	picked, ok, err := m.store.Pick(ctx)
	if err != nil {
		if undefinedTable(err) {
			return nil
		}
		return err
	}
	if !ok {
		return nil
	}
	related, err := m.store.Related(ctx, picked.VideoID, picked.ChannelID)
	if err != nil {
		return err
	}
	existing, err := m.store.Existing(ctx, picked.VideoID)
	if err != nil {
		return err
	}
	hash := osint.Simhash64(normalizeTranscript(picked.Text))
	write := mirrorWrite{
		VideoID:   picked.VideoID,
		ChannelID: picked.ChannelID,
		Simhash:   hash,
		TextHash:  md5Hex(picked.Text),
	}
	if clusterID, join := chooseCluster(hash, related, existing); join {
		write.ClusterID = clusterID
		write.Canonical = existing.OK && existing.ID == clusterID && existing.Canonical
	} else {
		write.NewCluster = true
		write.Canonical = true
	}
	return m.store.Commit(ctx, write)
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// ClustersForChannel returns duplicate groups that include this channel.
// Solo clusters are omitted: every transcript gets a cluster, and a single
// member is not a duplicate. Lookup starts at transcript_mirrors.channel_id.
func ClustersForChannel(ctx context.Context, q querier, channelID pgtype.UUID) ([]Cluster, error) {
	if q == nil || !channelID.Valid {
		return nil, nil
	}
	rows, err := sqlcQueries(q).ClustersForChannelArgs(ctx, channelID)
	if err != nil {
		return nil, fmt.Errorf("list transcript mirrors: %w", err)
	}

	var order []pgtype.UUID
	grouped := map[pgtype.UUID][]Member{}
	for _, sqlcRow := range rows {
		var (
			clusterID pgtype.UUID
			member    Member
			offset    pgtype.Float8
		)
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&clusterID, sqlcRow.ClusterID); err != nil {
				return err
			}
			if err := sqlcAssign(&member.VideoID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&member.Title, sqlcRow.Title); err != nil {
				return err
			}
			if err := sqlcAssign(&member.ChannelName, sqlcRow.Uploader); err != nil {
				return err
			}
			if err := sqlcAssign(&member.Canonical, sqlcRow.Canonical); err != nil {
				return err
			}
			if err := sqlcAssign(&offset, sqlcRow.OffsetSeconds); err != nil {
				return err
			}
			if err := sqlcAssign(&member.Media, sqlcRow.Media); err != nil {
				return err
			}
			if err := sqlcAssign(&member.Src, sqlcRow.Src); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, fmt.Errorf("scan transcript mirror: %w", err)
		}
		if offset.Valid {
			v := offset.Float64
			member.Offset = &v
		}
		if _, seen := grouped[clusterID]; !seen {
			order = append(order, clusterID)
		}
		grouped[clusterID] = append(grouped[clusterID], member)
	}
	if err != nil {
		return nil, fmt.Errorf("list transcript mirrors: %w", err)
	}

	var out []Cluster
	for _, id := range order {
		members := grouped[id]
		if len(members) < 2 {
			continue
		}
		out = append(out, Cluster{ID: id, Members: members})
	}
	return out, nil
}

func normalizeTranscript(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

func sameRecording(a, b uint64) bool {
	return osint.HammingDistance(a, b) <= 3
}

func offsetLabel(v *float64) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("%+.3fs", *v)
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func chooseCluster(hash uint64, related []relatedMirror, existing clusterRef) (uuid.UUID, bool) {
	bestDist := 4
	var best uuid.UUID
	found := false
	for _, rel := range related {
		if !sameRecording(hash, rel.Simhash) {
			continue
		}
		d := osint.HammingDistance(hash, rel.Simhash)
		better := !found || d < bestDist
		if found && d == bestDist && existing.OK && rel.ClusterID == existing.ID && best != existing.ID {
			better = true
		}
		if !better {
			continue
		}
		found = true
		bestDist = d
		best = rel.ClusterID
	}
	if !found {
		return uuid.Nil, false
	}
	return best, true
}

func undefinedTable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P01"
}

type pickedTranscript struct {
	VideoID   uuid.UUID
	ChannelID uuid.UUID
	Text      string
}

type relatedMirror struct {
	VideoID   uuid.UUID
	ClusterID uuid.UUID
	Simhash   uint64
}

type clusterRef struct {
	ID        uuid.UUID
	Canonical bool
	OK        bool
}

type mirrorWrite struct {
	VideoID    uuid.UUID
	ChannelID  uuid.UUID
	ClusterID  uuid.UUID
	Canonical  bool
	Simhash    uint64
	TextHash   string
	NewCluster bool
}

type mirrorStore interface {
	Pick(ctx context.Context) (pickedTranscript, bool, error)
	Related(ctx context.Context, videoID, channelID uuid.UUID) ([]relatedMirror, error)
	Existing(ctx context.Context, videoID uuid.UUID) (clusterRef, error)
	Commit(ctx context.Context, w mirrorWrite) error
}

type pgStore struct {
	q dbConn
}

func (s pgStore) Pick(ctx context.Context) (pickedTranscript, bool, error) {
	var p pickedTranscript
	err := func() error {
		v, err := sqlcQueries(s.q).PickTranscript(ctx)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&p.VideoID, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&p.ChannelID, v.ChannelRowID); err != nil {
			return err
		}
		if err = sqlcAssign(&p.Text, v.Text); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return pickedTranscript{}, false, nil
	}
	if err != nil {
		return pickedTranscript{}, false, err
	}
	return p, true, nil
}

func (s pgStore) Related(ctx context.Context, videoID, channelID uuid.UUID) ([]relatedMirror, error) {
	var creator pgtype.UUID
	err := func() error {
		v, err := sqlcQueries(s.q).MirrorsRelatedArgs(ctx, channelID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&creator, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		creator = pgtype.UUID{}
	} else if err != nil {
		return nil, err
	}
	// Include this video's previous hash so a small edit stays in its cluster.
	// Other rows are limited to channels that share the creator, or this
	// channel when the creator is unset.
	rows, err := sqlcQueries(s.q).MirrorsRelated2Args(ctx, videoID, creator, channelID)
	if err != nil {
		return nil, err
	}
	var out []relatedMirror
	for _, sqlcRow := range rows {
		var rel relatedMirror
		var sim int64
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&rel.VideoID, sqlcRow.VideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&rel.ClusterID, sqlcRow.ClusterID); err != nil {
				return err
			}
			if err := sqlcAssign(&sim, sqlcRow.Simhash); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		rel.Simhash = uint64(sim)
		out = append(out, rel)
	}
	return out, err
}

func (s pgStore) Existing(ctx context.Context, videoID uuid.UUID) (clusterRef, error) {
	var ref clusterRef
	err := func() error {
		v, err := sqlcQueries(s.q).MirrorsExistingArgs(ctx, videoID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&ref.ID, v.ClusterID); err != nil {
			return err
		}
		if err = sqlcAssign(&ref.Canonical, v.Canonical); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return clusterRef{}, nil
	}
	if err != nil {
		return clusterRef{}, err
	}
	ref.OK = true
	return ref, nil
}

func (s pgStore) Commit(ctx context.Context, w mirrorWrite) error {
	tx, err := s.q.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var old clusterRef
	err = func() error {
		v, err := sqlcQueries(tx).MirrorsCommitArgs(ctx, w.VideoID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&old.ID, v.ClusterID); err != nil {
			return err
		}
		if err = sqlcAssign(&old.Canonical, v.Canonical); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		old = clusterRef{}
	} else if err != nil {
		return err
	} else {
		old.OK = true
	}

	clusterID := w.ClusterID
	if w.NewCluster {
		if err := func() error {
			v, err := sqlcQueries(tx).MirrorsCommit2(ctx)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&clusterID, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return err
		}
	}
	if err := sqlcQueries(tx).MirrorsCommit3Args(ctx, w.VideoID, clusterID, w.ChannelID, w.Canonical, int64(w.Simhash), w.TextHash); err != nil {
		return err
	}
	if old.OK && old.ID != clusterID {
		if err := sqlcQueries(tx).MirrorsCommit4Args(ctx, old.ID); err != nil {
			return err
		}
		if err := sqlcQueries(tx).MirrorsCommit5Args(ctx, old.ID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
