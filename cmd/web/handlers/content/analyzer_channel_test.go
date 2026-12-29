package content

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

type analyzerMembershipFixture struct {
	count    int
	id       pgtype.UUID
	uploader string
	err      error
}

func (f *analyzerMembershipFixture) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if !strings.Contains(sql, "name: AnalyzerChannelMembership") || !strings.Contains(sql, "uploader=$1") {
		panic("unexpected query: " + sql)
	}
	f.uploader = args[0].(string)
	return f
}
func (f *analyzerMembershipFixture) Scan(dest ...any) error {
	if f.err != nil {
		return f.err
	}
	*dest[0].(*int32) = int32(f.count)
	*dest[1].(*interface{}) = f.id
	return nil
}

type analyzerChannelFixture struct {
	canonical, alias *db.Channel
	requested        pgtype.UUID
	aliasCalls       int
}

func (f *analyzerChannelFixture) GetChannel(_ context.Context, id pgtype.UUID) (*db.Channel, error) {
	f.requested = id
	return f.canonical, nil
}
func (f *analyzerChannelFixture) GetChannelByIdentity(context.Context, *db.GetChannelByIdentityParams) (*db.Channel, error) {
	f.aliasCalls++
	return f.alias, nil
}
func TestAnalyzerChannelUsesStoredMembershipBeforeLegacyURL(t *testing.T) {
	var id pgtype.UUID
	if err := id.Scan("ae4dc346-3079-4071-b76e-82b298b0af84"); err != nil {
		t.Fatal(err)
	}
	canonical := &db.Channel{ID: id, Platform: "kick", IdentityKey: "3150403", Uploader: "KinoCasinoGaming"}
	oldAlias := &db.Channel{Platform: "kick", IdentityKey: "kinocasinogaming"}
	memberships := &analyzerMembershipFixture{count: 1, id: id}
	channels := &analyzerChannelFixture{canonical: canonical, alias: oldAlias}
	overview := &db.GetChannelOverviewRow{Uploader: "KinoCasinoGaming", ChannelURL: "https://kick.com/kinocasinogaming"}
	got := resolveAnalyzerChannel(context.Background(), memberships, channels, overview)
	if got != canonical || channels.requested != id || channels.aliasCalls != 0 || memberships.uploader != overview.Uploader {
		t.Fatalf("resolved wrong scope: got=%+v canonical=%v aliasCalls=%d uploader=%q", got, channels.requested, channels.aliasCalls, memberships.uploader)
	}
}
func TestAnalyzerChannelDoesNotGuessAcrossMembershipsOrReadErrors(t *testing.T) {
	overview := &db.GetChannelOverviewRow{Uploader: "SameName", ChannelURL: "https://kick.com/old-name"}
	for _, memberships := range []*analyzerMembershipFixture{{count: 2}, {err: errors.New("unavailable")}} {
		channels := &analyzerChannelFixture{alias: &db.Channel{Uploader: "unrelated"}}
		if got := resolveAnalyzerChannel(context.Background(), memberships, channels, overview); got != nil || channels.aliasCalls != 0 {
			t.Fatalf("ambiguous/error scope fell back to URL alias: %+v calls=%d", got, channels.aliasCalls)
		}
	}
}
func TestAnalyzerChannelKeepsURLFallbackForUnlinkedArchive(t *testing.T) {
	alias := &db.Channel{Platform: "kick", IdentityKey: "legacy"}
	channels := &analyzerChannelFixture{alias: alias}
	got := resolveAnalyzerChannel(context.Background(), &analyzerMembershipFixture{}, channels, &db.GetChannelOverviewRow{Uploader: "legacy", ChannelURL: "https://kick.com/legacy"})
	if got != alias || channels.aliasCalls != 1 {
		t.Fatalf("unlinked archive fallback lost: %+v calls=%d", got, channels.aliasCalls)
	}
}
