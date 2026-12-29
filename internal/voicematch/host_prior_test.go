package voicematch

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestPreferHostMatchPreservesGlobalAmbiguity(t *testing.T) {
	hostA := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	hostB := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	guest := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	hosts := []candidateScore{{profileID: hostA, score: .90}, {profileID: hostB, score: .79}}
	all := []candidateScore{{profileID: hostA, score: .90}, {profileID: hostB, score: .79}, {profileID: guest, score: .99}}
	match, ok := preferHostMatch(hosts, all)
	if ok {
		t.Fatalf("selected match = %#v, ok=%v", match, ok)
	}
}

func TestPreferHostMatchRejectsWeakHostAndKeepsClearGuest(t *testing.T) {
	host := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	guest := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	match, ok := preferHostMatch(
		[]candidateScore{{profileID: host, score: .80}},
		[]candidateScore{{profileID: host, score: .80}, {profileID: guest, score: .91}, {profileID: other, score: .70}},
	)
	if !ok || match.profileID != guest || match.score != .91 || match.margin < minimumMargin {
		t.Fatalf("selected match = %#v, ok=%v", match, ok)
	}
}

func TestPreferHostMatchEmptyHostListUsesFullSet(t *testing.T) {
	guest := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	all := []candidateScore{{profileID: guest, score: .91}, {profileID: other, score: .70}}
	match, ok := preferHostMatch(nil, all)
	if !ok || match.profileID != guest || match.score != .91 {
		t.Fatalf("selected match = %#v, ok=%v", match, ok)
	}
}

func TestScoresForHostsUsesPersonID(t *testing.T) {
	hostPerson := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	guestPerson := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	hostProfile := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	guestProfile := pgtype.UUID{Bytes: [16]byte{4}, Valid: true}
	scores := []candidateScore{
		{profileID: hostProfile, personID: hostPerson, score: .90},
		{profileID: guestProfile, personID: guestPerson, score: .99},
	}
	got := scoresForHosts(scores, map[string]bool{hostPerson.String(): true})
	if len(got) != 1 || got[0].profileID != hostProfile {
		t.Fatalf("host subset = %#v", got)
	}
	if scoresForHosts(scores, nil) != nil {
		t.Fatal("empty host list built a subset")
	}
}

func TestVoiceShowCreator(t *testing.T) {
	show := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	publishing := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	if got, ok := voiceShowCreator(show, publishing, true); !ok || got != show {
		t.Fatalf("show creator = %v, ok=%v", got, ok)
	}
	if got, ok := voiceShowCreator(pgtype.UUID{}, publishing, true); !ok || got != publishing {
		t.Fatalf("publishing host creator = %v, ok=%v", got, ok)
	}
	if _, ok := voiceShowCreator(pgtype.UUID{}, publishing, false); ok {
		t.Fatal("solo publishing channel selected a host subset")
	}
	if _, ok := voiceShowCreator(pgtype.UUID{}, pgtype.UUID{}, true); ok {
		t.Fatal("missing publishing creator selected a host subset")
	}
}
