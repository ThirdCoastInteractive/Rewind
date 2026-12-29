package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

func TestUnlinkThenGetVideoSpeakersShowsLabelUnassigned(t *testing.T) {
	const videoA = "11111111-1111-1111-1111-111111111111"
	const videoB = "22222222-2222-2222-2222-222222222222"
	book := &speakerLinkBook{
		rows: []speakeridentity.SpeakerLink{
			{VideoID: videoA, Speaker: "speaker_2", PersonID: "sam", PersonName: "Sam", Kind: speakeridentity.LinkMapping},
			{VideoID: videoA, Speaker: "speaker_2", PersonID: "sam", PersonName: "Sam", Kind: speakeridentity.LinkProposal},
			{VideoID: videoA, Speaker: "speaker_2", PersonID: "sam", PersonName: "Sam", Kind: speakeridentity.LinkAuto},
			{VideoID: videoA, Speaker: "speaker_0", PersonID: "ppp", PersonName: "PPP", Kind: speakeridentity.LinkMapping},
			{VideoID: videoB, Speaker: "speaker_2", PersonID: "sam", PersonName: "Sam", Kind: speakeridentity.LinkMapping},
		},
		labels: map[string][]string{
			videoA: {"speaker_0", "speaker_2"},
			videoB: {"speaker_2"},
		},
	}
	ctx := dryRunWriteCtx()
	fn := runUnlinkSpeakerPerson(nil, book.unlink, book.getVideoSpeakers)
	var id pgtype.UUID
	if err := id.Scan(videoA); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fn(context.Background(), nil, &unlinkSpeakerPersonArgs{VideoID: videoA, SpeakerLabel: "speaker_2"}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("write gate: %v", err)
	}
	if book.audits != 0 {
		t.Fatal("refused call wrote an audit")
	}
	res, _, err := fn(ctx, nil, &unlinkSpeakerPersonArgs{VideoID: videoA, SpeakerLabel: "speaker_2", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if book.audits != 0 || toolObject(t, res)["wrote"] != false || toolObject(t, res)["dry_run"] != true {
		t.Fatalf("dry_run wrote %#v audits=%d", toolObject(t, res), book.audits)
	}
	drySpeakers, err := book.getVideoSpeakers(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if speakerAssignment(drySpeakers, "speaker_2") != "assigned" {
		t.Fatalf("dry_run get_video_speakers %+v", drySpeakers)
	}

	res, _, err = fn(ctx, nil, &unlinkSpeakerPersonArgs{VideoID: videoA, SpeakerLabel: "speaker_2"})
	if err != nil {
		t.Fatal(err)
	}
	got := toolObject(t, res)
	if got["wrote"] != true || got["audit_event"] != speakeridentity.EventSpeakerUnlinked || got["assignment"] != "unassigned" {
		t.Fatalf("unlink result %#v", got)
	}
	if book.audits != 1 {
		t.Fatalf("audit events %d", book.audits)
	}
	// get_video_speakers shows speaker_2 unassigned on this video only.
	speakers, err := book.getVideoSpeakers(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if speakerAssignment(speakers, "speaker_2") != "unassigned" {
		t.Fatalf("get_video_speakers %+v", speakers)
	}
	if speakerAssignment(speakers, "speaker_0") != "assigned" {
		t.Fatalf("other label %+v", speakers)
	}
	var other pgtype.UUID
	if err = other.Scan(videoB); err != nil {
		t.Fatal(err)
	}
	others, err := book.getVideoSpeakers(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	if speakerAssignment(others, "speaker_2") != "assigned" {
		t.Fatalf("other video %+v", others)
	}
	for _, row := range book.rows {
		if row.VideoID == videoA && strings.EqualFold(row.Speaker, "speaker_2") {
			t.Fatalf("proposal or mapping remained: %+v", row)
		}
	}
}

func TestUnlinkSpeakerPersonSchema(t *testing.T) {
	ctx := context.Background()
	srv := newServer(nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tool := findTool(t, listed.Tools, "unlink_speaker_person")
	if !strings.Contains(tool.Description, "mcp:write") || !strings.Contains(tool.Description, "dry_run") || !strings.Contains(tool.Description, "audit") {
		t.Fatalf("description %q", tool.Description)
	}
	if _, listed := liveMCPToolAllowlist()["unlink_speaker_person"]; listed {
		t.Fatal("unlink_speaker_person is on the Live allowlist")
	}
	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err = json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	props, _ := schema["properties"].(map[string]any)
	for _, name := range []string{"video_id", "speaker_label", "dry_run"} {
		if _, ok := props[name]; !ok {
			t.Fatalf("schema missing %s: %s", name, raw)
		}
	}
	required, _ := schema["required"].([]any)
	seen := map[string]bool{}
	for _, name := range required {
		text, _ := name.(string)
		seen[text] = true
	}
	if !seen["video_id"] || !seen["speaker_label"] {
		t.Fatalf("required %+v", required)
	}
	if seen["dry_run"] {
		t.Fatalf("dry_run should be optional: %+v", required)
	}
}

type speakerLinkBook struct {
	rows   []speakeridentity.SpeakerLink
	labels map[string][]string
	audits int
}

func (b *speakerLinkBook) unlink(_ context.Context, id pgtype.UUID, speaker string, dry bool, actor pgtype.UUID) (speakeridentity.UnlinkResult, error) {
	if !dry && !actor.Valid {
		return speakeridentity.UnlinkResult{}, speakeridentity.ErrInvalidInput
	}
	kept, result := speakeridentity.ApplyUnlink(b.rows, uuidString(id), speaker, dry)
	if !dry {
		b.rows = kept
	}
	if result.Wrote {
		b.audits++
	}
	return result, nil
}

func (b *speakerLinkBook) getVideoSpeakers(_ context.Context, id pgtype.UUID) ([]speakeridentity.VideoSpeaker, error) {
	key := uuidString(id)
	return speakeridentity.GetVideoSpeakers(b.rows, key, b.labels[key]), nil
}
