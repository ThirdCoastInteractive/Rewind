package analyzer

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"thirdcoast.systems/rewind/internal/osint"
)

func TestPickTranscriptSQLSkipsUnchangedHash(t *testing.T) {
	sql := mustNamedQuery(t, "PickTranscript")
	if !strings.Contains(sql, "LIMIT 1") {
		t.Fatal("pick query must return one transcript")
	}
	if !strings.Contains(sql, "text_hash") {
		t.Fatal("unchanged text_hash must not be returned by the pick query")
	}
	if !strings.Contains(sql, "md5(t.text)") {
		t.Fatal("text_hash must be compared to md5 of the current transcript")
	}
}

func TestTickProcessesTwoDifferentIDs(t *testing.T) {
	first := uuid.New()
	second := uuid.New()
	store := &fakeStore{pending: []pickedTranscript{
		{VideoID: first, ChannelID: uuid.New(), Text: "alpha beta gamma"},
		{VideoID: second, ChannelID: uuid.New(), Text: "delta epsilon zeta"},
	}}
	m := &Mirrors{store: store}

	if err := m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.saved) != 1 || store.saved[0].VideoID != first {
		t.Fatalf("first tick should process only %s, got %+v", first, store.saved)
	}
	if err := m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.saved) != 2 || store.saved[1].VideoID != second || store.saved[0].VideoID == store.saved[1].VideoID {
		t.Fatalf("two calls should process two different ids, got %+v", store.saved)
	}
}

func TestTickStoresNormalizedSimhashAndRawMD5(t *testing.T) {
	raw := "Hello   World"
	store := &fakeStore{pending: []pickedTranscript{{
		VideoID:   uuid.New(),
		ChannelID: uuid.New(),
		Text:      raw,
	}}}
	if err := (&Mirrors{store: store}).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := store.saved[0]
	if got.Simhash != osint.Simhash64("hello world") {
		t.Fatalf("simhash = %d, want normalized simhash", got.Simhash)
	}
	sum := md5.Sum([]byte(raw))
	if got.TextHash != hex.EncodeToString(sum[:]) {
		t.Fatalf("text_hash = %s, want md5 of raw text", got.TextHash)
	}
	if !got.NewCluster || !got.Canonical {
		t.Fatalf("first copy should open a canonical cluster, got %+v", got)
	}
}

func TestTickJoinsNearSimhash(t *testing.T) {
	text := "the same recording transcript"
	hash := osint.Simhash64(normalizeTranscript(text))
	cluster := uuid.New()
	store := &fakeStore{
		pending: []pickedTranscript{{VideoID: uuid.New(), ChannelID: uuid.New(), Text: text}},
		related: []relatedMirror{{VideoID: uuid.New(), ClusterID: cluster, Simhash: hash}},
	}
	if err := (&Mirrors{store: store}).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := store.saved[0]
	if got.NewCluster || got.Canonical || got.ClusterID != cluster {
		t.Fatalf("near copy should join %s without becoming canonical, got %+v", cluster, got)
	}
}

func TestTickKeepsCanonicalWhenAlreadyInCluster(t *testing.T) {
	text := "the same recording transcript"
	hash := osint.Simhash64(normalizeTranscript(text))
	video := uuid.New()
	cluster := uuid.New()
	store := &fakeStore{
		pending:  []pickedTranscript{{VideoID: video, ChannelID: uuid.New(), Text: text}},
		related:  []relatedMirror{{VideoID: uuid.New(), ClusterID: cluster, Simhash: hash}},
		existing: clusterRef{ID: cluster, Canonical: true, OK: true},
	}
	if err := (&Mirrors{store: store}).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := store.saved[0]
	if got.NewCluster || !got.Canonical || got.ClusterID != cluster {
		t.Fatalf("canonical copy should stay canonical in its cluster, got %+v", got)
	}
}

func TestTickCreatesClusterWhenFar(t *testing.T) {
	text := "alpha beta gamma delta"
	hash := osint.Simhash64(normalizeTranscript(text))
	far := hash ^ 0xffffffffffffffff
	if sameRecording(hash, far) {
		t.Fatal("precondition: flipped hash must be a different recording")
	}
	store := &fakeStore{
		pending: []pickedTranscript{{VideoID: uuid.New(), ChannelID: uuid.New(), Text: text}},
		related: []relatedMirror{{VideoID: uuid.New(), ClusterID: uuid.New(), Simhash: far}},
	}
	if err := (&Mirrors{store: store}).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !store.saved[0].NewCluster || !store.saved[0].Canonical {
		t.Fatalf("far copy should open a canonical cluster, got %+v", store.saved[0])
	}
}

func TestSameRecording(t *testing.T) {
	const base uint64 = 0
	var near uint64
	for i := 0; i < 3; i++ {
		near |= 1 << uint(i)
	}
	if osint.HammingDistance(base, near) != 3 || !sameRecording(base, near) {
		t.Fatal("Hamming distance 3 must join")
	}
	far := near | (1 << 3)
	if osint.HammingDistance(base, far) != 4 || sameRecording(base, far) {
		t.Fatal("Hamming distance 4 must not join")
	}
}

func TestOffsetLabelNil(t *testing.T) {
	if offsetLabel(nil) != "" {
		t.Fatal("nil offset must not be displayed")
	}
	v := 1.25
	if offsetLabel(&v) == "" {
		t.Fatal("measured offset should be displayed")
	}
	member := Member{}
	if member.OffsetLabel() != "" {
		t.Fatal("nil member offset must not be displayed")
	}
}

func TestClustersForChannelSQLUsesChannelIndex(t *testing.T) {
	query := mustNamedQuery(t, "ClustersForChannel")
	sql := strings.ToLower(query)
	if strings.Contains(sql, "simhash") {
		t.Fatal("channel page must not simhash")
	}
	if !strings.Contains(query, "channel_id = $1") {
		t.Fatal("lookup must filter transcript_mirrors by channel_id")
	}
}

func TestClustersForChannelSkipsInvalid(t *testing.T) {
	got, err := ClustersForChannel(context.Background(), nil, pgtype.UUID{Valid: true})
	if err != nil || got != nil {
		t.Fatalf("nil querier: got %v err %v", got, err)
	}
	got, err = ClustersForChannel(context.Background(), nil, pgtype.UUID{})
	if err != nil || got != nil {
		t.Fatalf("invalid channel: got %v err %v", got, err)
	}
}

type fakeStore struct {
	pending  []pickedTranscript
	related  []relatedMirror
	existing clusterRef
	saved    []mirrorWrite
}

func (f *fakeStore) Pick(context.Context) (pickedTranscript, bool, error) {
	if len(f.pending) == 0 {
		return pickedTranscript{}, false, nil
	}
	p := f.pending[0]
	f.pending = f.pending[1:]
	return p, true, nil
}

func (f *fakeStore) Related(context.Context, uuid.UUID, uuid.UUID) ([]relatedMirror, error) {
	return f.related, nil
}

func (f *fakeStore) Existing(context.Context, uuid.UUID) (clusterRef, error) {
	return f.existing, nil
}

func (f *fakeStore) Commit(_ context.Context, w mirrorWrite) error {
	f.saved = append(f.saved, w)
	return nil
}
