package content

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/creators"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAnalyzeUnassignedChannelTargetsOnlyItself(t *testing.T) {
	var channelID pgtype.UUID
	if err := channelID.Scan("11111111-1111-4111-8111-111111111111"); err != nil {
		t.Fatal(err)
	}
	channel := &db.Channel{ID: channelID, Uploader: "Same Display Name"}
	ids := analyzeOrder(channel.ID, []*db.Channel{channel})
	if len(ids) != 1 || ids[0] != channel.ID {
		t.Fatalf("unassigned Analyze targets = %v, want only %s", ids, channel.ID.String())
	}
	if got := analyzeDestination(channel); got != "/creators/channels/11111111-1111-4111-8111-111111111111" {
		t.Fatalf("unassigned destination = %q", got)
	}
}

func TestAnalyzeAssignedChannelReturnsToCreator(t *testing.T) {
	var channelID, creatorID pgtype.UUID
	if err := channelID.Scan("11111111-1111-4111-8111-111111111111"); err != nil {
		t.Fatal(err)
	}
	if err := creatorID.Scan("22222222-2222-4222-8222-222222222222"); err != nil {
		t.Fatal(err)
	}
	channel := &db.Channel{ID: channelID, CreatorID: creatorID}
	if got, want := analyzeDestination(channel), "/creators/22222222-2222-4222-8222-222222222222"; got != want {
		t.Fatalf("assigned destination = %q, want %q", got, want)
	}
}

func TestAnalyzeLegacyUploaderRequiresOneExistingChannel(t *testing.T) {
	if _, err := uniqueAnalyzeChannelID(nil); err == nil {
		t.Fatal("empty uploader match should fail")
	}
	if _, err := uniqueAnalyzeChannelID([]creators.Channel{{ID: "one"}, {ID: "two"}}); err == nil {
		t.Fatal("ambiguous uploader match should fail")
	}
	if got, err := uniqueAnalyzeChannelID([]creators.Channel{{ID: "one"}}); err != nil || got != "one" {
		t.Fatalf("unique uploader match = %q, %v", got, err)
	}
}
