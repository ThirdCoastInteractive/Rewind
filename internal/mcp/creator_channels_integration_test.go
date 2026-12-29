//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wiki"
)

func TestCreatorCreateAndChannelMutationTools(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	previousWiki := wikiStore
	SetWikiStore(newWikiStoreAdapter(wiki.New(dbc)))
	t.Cleanup(func() { SetWikiStore(previousWiki) })
	ctx = withToken(ctx, &db.APIToken{Scopes: []string{"mcp:read", "mcp:write"}})
	decode := func(result any, err error, out any) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		res, ok := result.(*mcpsdk.CallToolResult)
		if !ok || len(res.Content) == 0 {
			t.Fatalf("tool result=%#v", result)
		}
		content, ok := res.Content[0].(*mcpsdk.TextContent)
		if !ok {
			t.Fatalf("tool content=%#v", res.Content[0])
		}
		if err := json.Unmarshal([]byte(content.Text), out); err != nil {
			t.Fatal(err)
		}
	}
	created := map[string]any{}
	res, _, err := createCreator(dbc)(ctx, nil, &creatorNameArgs{Name: "No channel MCP show"})
	decode(res, err, &created)
	emptyID := created["creator_id"].(string)
	creator, _, err := getCreator(dbc)(ctx, nil, &idArgs{ID: emptyID})
	var got map[string]any
	decode(creator, err, &got)
	if got["updated_at"] == "" || len(got["channels"].([]any)) != 0 {
		t.Fatalf("empty get_creator result=%v", got)
	}
	stamp := got["updated_at"].(string)

	newChannel := func() string {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := pool.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,uploader,canonical_url,search) VALUES($1,'youtube',$2,'Fixture channel','https://www.youtube.com/@fixture',to_tsvector('simple','Fixture channel'))`, id, "fixture-"+id.String()); err != nil {
			t.Fatal(err)
		}
		return id.String()
	}
	channels := []string{newChannel(), newChannel(), newChannel()}
	singleSnapshot, err := dbc.Queries(ctx).GetCreatorChannelSnapshot(ctx, mustCreatorUUID(t, channels[0]))
	if err != nil {
		t.Fatal(err)
	}
	singleRes, _, err := createCreator(dbc)(ctx, nil, &creatorNameArgs{Name: "Single channel MCP show", ChannelIDs: []string{channels[0]}, ExpectedChannels: []creatorSnapshotArgs{{ID: channels[0], UpdatedAt: singleSnapshot.UpdatedAt.Time.UTC().Format(time.RFC3339Nano)}}})
	var single map[string]any
	decode(singleRes, err, &single)

	args := &creatorChannelsArgs{CreatorID: emptyID, ChannelIDs: channels[1:], ExpectedUpdatedAt: stamp, DryRun: true}
	previewRes, _, err := changeCreatorChannels(dbc, true)(ctx, nil, args)
	var preview map[string]any
	decode(previewRes, err, &preview)
	if preview["dry_run"] != true || len(preview["moved"].([]any)) != 2 {
		t.Fatalf("add preview=%v", preview)
	}
	var owner pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT creator_id FROM channels WHERE id=$1`, mustCreatorUUID(t, channels[1])).Scan(&owner); err != nil || owner.Valid {
		t.Fatalf("dry run changed channel owner=%v err=%v", owner, err)
	}
	addRes, _, err := changeCreatorChannels(dbc, true)(ctx, nil, &creatorChannelsArgs{CreatorID: emptyID, ChannelIDs: channels[1:], ExpectedUpdatedAt: stamp})
	var added map[string]any
	decode(addRes, err, &added)
	updated := added["updated_at"].(string)
	if _, _, err := changeCreatorChannels(dbc, false)(ctx, nil, &creatorChannelsArgs{CreatorID: emptyID, ChannelIDs: []string{channels[1]}, ExpectedUpdatedAt: "2000-01-01T00:00:00Z"}); err == nil || !strings.Contains(err.Error(), updated) {
		t.Fatalf("stale timestamp error=%v current=%s", err, updated)
	}
	removeRes, _, err := changeCreatorChannels(dbc, false)(ctx, nil, &creatorChannelsArgs{CreatorID: emptyID, ChannelIDs: []string{channels[1]}, ExpectedUpdatedAt: updated})
	var removed map[string]any
	decode(removeRes, err, &removed)
	if len(removed["moved"].([]any)) != 1 {
		t.Fatalf("remove result=%v", removed)
	}
	newTargetRes, _, err := createCreator(dbc)(ctx, nil, &creatorNameArgs{Name: "Link target MCP show"})
	var linkTarget map[string]any
	decode(newTargetRes, err, &linkTarget)
	targetID := linkTarget["creator_id"].(string)
	targetRes, _, err := getCreator(dbc)(ctx, nil, &idArgs{ID: targetID})
	var target map[string]any
	decode(targetRes, err, &target)
	snapshot, err := dbc.Queries(ctx).GetCreatorChannelSnapshot(ctx, mustCreatorUUID(t, channels[1]))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = linkChannelToCreator(dbc)(ctx, nil, &linkCreatorArgs{ChannelID: channels[1], CreatorID: targetID, TargetUpdatedAt: target["updated_at"].(string), ExpectedChannels: []creatorSnapshotArgs{{ID: channels[1], UpdatedAt: snapshot.UpdatedAt.Time.UTC().Format(time.RFC3339Nano)}}})
	if err != nil {
		t.Fatalf("link_channel_to_creator with get_creator timestamp: %v", err)
	}
	_ = single
}

func mustCreatorUUID(t *testing.T, raw string) pgtype.UUID {
	t.Helper()
	u, err := uuid.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return pgtype.UUID{Bytes: [16]byte(u), Valid: true}
}
