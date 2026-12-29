package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type rediarizeNoEnqueue struct{}

func (rediarizeNoEnqueue) Enqueue(context.Context, plugin.Job) (string, error) {
	return "", errors.New("enqueue was called")
}

func (rediarizeNoEnqueue) Requeue(context.Context, plugin.Job) (string, error) {
	return "", errors.New("enqueue was called")
}

func TestRediarizeNotOnLiveAllowlist(t *testing.T) {
	if _, listed := liveMCPToolAllowlist()["rediarize"]; listed {
		t.Fatal("rediarize is on the live allowlist")
	}
	ctx := context.Background()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerRediarizeTools(srv, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "generic-agent", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var desc string
	for _, tool := range listed.Tools {
		if tool.Name == "rediarize" {
			desc = tool.Description
		}
	}
	if desc == "" || !strings.Contains(desc, "mcp:write") || !strings.Contains(desc, "dry_run") || !strings.Contains(desc, "would_enqueue") || !strings.Contains(desc, "not found") {
		t.Fatalf("description %q", desc)
	}
}

func TestRediarizeDryRunAndClamp(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	plugin.Use(plugin.Set{ML: rediarizeNoEnqueue{}})

	ctx := dryRunMediaCtx(true)
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	id, err := parseUUID(dryRunVideoID)
	if err != nil {
		t.Fatal(err)
	}
	path := "https://example.test/rediarize.mp4"
	video := &db.Video{ID: id, Media: "video", VideoPath: &path}
	var jobs []*db.MlJob
	writes := 0
	load := func(context.Context, *db.DatabaseConnection, string) (rediarizeLoaded, error) {
		return rediarizeLoaded{Video: video, Path: path, Jobs: jobs}, nil
	}
	enqueue := func(context.Context, *db.Queries, string, string, int) error {
		writes++
		return nil
	}
	fn := runRediarize(nil, load, enqueue)

	if _, _, err = fn(context.Background(), nil, &rediarizeArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "mcp:write") || writes != 0 {
		t.Fatalf("anon: %v writes=%d", err, writes)
	}
	if _, _, err = fn(read, nil, &rediarizeArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "mcp:write") || writes != 0 {
		t.Fatalf("read: %v writes=%d", err, writes)
	}
	if _, _, err = rediarize(nil)(ctx, nil, &rediarizeArgs{VideoID: dryRunVideoID, MaxSpeakers: 4, DryRun: true}); err == nil || !strings.Contains(err.Error(), "database unavailable") || writes != 0 {
		t.Fatalf("nil db: %v writes=%d", err, writes)
	}
	if _, _, err = rediarize(nil)(ctx, nil, &rediarizeArgs{VideoID: "not-a-video", DryRun: true}); err == nil || !strings.Contains(err.Error(), "invalid uuid") || writes != 0 {
		t.Fatalf("bad id: %v writes=%d", err, writes)
	}

	for _, tc := range []struct {
		in   int
		want float64
	}{
		{0, 20}, {30, 20}, {20, 20}, {-4, 1}, {1, 1}, {8, 8}, {19, 19},
	} {
		res, _, err := fn(ctx, nil, &rediarizeArgs{VideoID: dryRunVideoID, MaxSpeakers: tc.in, DryRun: true})
		if err != nil || writes != 0 {
			t.Fatalf("max %d dry_run err=%v writes=%d", tc.in, err, writes)
		}
		got := assertWould(t, res, wouldEnqueue)
		if got["kind"] != plugin.KindDiarize || got["video_id"] != dryRunVideoID || floatArg(t, got, "max_speakers") != tc.want {
			t.Fatalf("max %d body=%v", tc.in, got)
		}
	}

	meta := *video
	meta.Media = "metadata"
	if _, _, err = runRediarize(nil, func(context.Context, *db.DatabaseConnection, string) (rediarizeLoaded, error) {
		return rediarizeLoaded{Video: &meta, Path: path}, nil
	}, enqueue)(ctx, nil, &rediarizeArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "not found") || writes != 0 {
		t.Fatalf("metadata: %v writes=%d", err, writes)
	}
	if _, _, err = runRediarize(nil, func(context.Context, *db.DatabaseConnection, string) (rediarizeLoaded, error) {
		return rediarizeLoaded{}, errors.New("video not found")
	}, enqueue)(ctx, nil, &rediarizeArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "not found") || writes != 0 {
		t.Fatalf("missing: %v writes=%d", err, writes)
	}

	jobs = []*db.MlJob{{Kind: plugin.KindDiarize, Status: "queued"}}
	if _, _, err = fn(ctx, nil, &rediarizeArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "work is already queued") || writes != 0 {
		t.Fatalf("queued: %v writes=%d", err, writes)
	}
	jobs = []*db.MlJob{{Kind: plugin.KindDiarize, Status: "processing"}}
	if _, _, err = fn(ctx, nil, &rediarizeArgs{VideoID: dryRunVideoID, MaxSpeakers: 8}); err == nil || !strings.Contains(err.Error(), "work is already queued") || writes != 0 {
		t.Fatalf("processing: %v writes=%d", err, writes)
	}
	jobs = []*db.MlJob{{Kind: plugin.KindDiarize, Status: "succeeded"}, {Kind: plugin.KindTranscribe, Status: "queued"}}
	if _, _, err = fn(ctx, nil, &rediarizeArgs{VideoID: dryRunVideoID, DryRun: true}); err != nil || writes != 0 {
		t.Fatalf("idle dry_run err=%v writes=%d", err, writes)
	}
	if _, _, err = fn(dryRunMediaCtx(false), nil, &rediarizeArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "turned off") || writes != 0 {
		t.Fatalf("disabled: %v writes=%d", err, writes)
	}

	if _, _, err = fn(ctx, nil, &rediarizeArgs{VideoID: dryRunVideoID, MaxSpeakers: 12}); err == nil || !strings.Contains(err.Error(), "database unavailable") || writes != 0 {
		t.Fatalf("queue err=%v writes=%d", err, writes)
	}
}
