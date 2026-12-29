package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/wiki"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

type policyTestStore struct {
	WikiStore
	revision int32
	pages    []WikiPage
}

func (s *policyTestStore) Get(_ context.Context, tree, slug string) (*WikiPage, error) {
	if tree != "clipping" || slug != "guide" {
		return nil, wiki.ErrNotFound
	}
	return &WikiPage{Tree: tree, Slug: slug, Body: "Current editorial policy", Revision: s.revision}, nil
}

func (s *policyTestStore) PagesFor(_ context.Context, creator, channel pgtype.UUID) ([]WikiPage, error) {
	var matches []WikiPage
	for _, p := range s.pages {
		if creator.Valid && creator == p.CreatorID || channel.Valid && channel == p.ChannelID {
			matches = append(matches, p)
		}
	}
	return matches, nil
}

func TestWorkflowSelectsShowFormat(t *testing.T) {
	show := mustTestUUID("11111111-1111-4111-8111-111111111111")
	channel := mustTestUUID("22222222-2222-4222-8222-222222222222")
	owner := mustTestUUID("33333333-3333-4333-8333-333333333333")
	missing := mustTestUUID("44444444-4444-4444-8444-444444444444")
	store := &policyTestStore{pages: []WikiPage{
		{Tree: "clipping", Slug: "guest-show", CreatorID: show},
		{Tree: "clipping", Slug: "channel-format", ChannelID: channel},
		{Tree: "clipping", Slug: "owner-show", CreatorID: owner},
		{Tree: "creator", Slug: "biography", CreatorID: show},
		{Tree: "clipping", Slug: "guest-show/episode", CreatorID: show},
		{Tree: "clipping", Slug: "old-format", CreatorID: show, Status: "archived"},
		{Tree: "clipping", Slug: "draft", CreatorID: show, Hidden: true},
	}}
	for _, tc := range []struct {
		name    string
		shows   []pgtype.UUID
		channel pgtype.UUID
		want    string
	}{
		{"linked show on another channel", []pgtype.UUID{show}, channel, "guest-show"},
		{"channel with its own format", nil, channel, "channel-format"},
		{"another channel for the same owner", nil, missing, "owner-show"},
		{"linked show without a format", []pgtype.UUID{missing}, channel, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := showFormats(context.Background(), store, tc.shows, tc.channel, owner)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" && len(got) == 0 {
				return
			}
			if len(got) != 1 || got[0].Slug != tc.want {
				t.Fatalf("expected %q, got %+v", tc.want, got)
			}
		})
	}
}

func TestWorkflowDeliversCurrentPolicyWithoutRepeatingBodies(t *testing.T) {
	prior := wikiStore
	defer func() { wikiStore = prior }()
	fake := &policyTestStore{revision: 1}
	wikiStore = fake
	fn := workflowPolicy(nil, clippingWorkflow)
	ctx := withSession(context.Background(), sessionInfo{ID: "policy-test"})
	read := func() []any {
		t.Helper()
		r, _, err := fn(ctx, nil, &workflowScope{})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(r.StructuredContent)
		var obj map[string]any
		_ = json.Unmarshal(raw, &obj)
		if obj["policy_pages"] == nil {
			for _, c := range r.Content {
				raw, _ = json.Marshal(c)
				var text map[string]any
				_ = json.Unmarshal(raw, &text)
				if s, ok := text["text"].(string); ok {
					_ = json.Unmarshal([]byte(s), &obj)
				}
			}
		}
		return obj["policy_pages"].([]any)
	}
	first := read()
	if len(first) != 1 || first[0].(map[string]any)["page_id"] != "clipping/guide" || first[0].(map[string]any)["body"] == nil {
		t.Fatalf("unscoped workflow should deliver only the guide: %v", first)
	}
	second := read()
	if second[0].(map[string]any)["body"] != nil {
		t.Fatal("unchanged policy repeated")
	}
	fake.revision = 2
	third := read()
	if third[0].(map[string]any)["body"] == nil {
		t.Fatal("changed policy omitted")
	}
}

func TestActivityResultStatusIgnoresTypedNilToolResult(t *testing.T) {
	var typed *mcpsdk.CallToolResult
	var result mcpsdk.Result = typed
	resources := map[string]string{}
	if got := activityResultStatus("completed", result, resources); got != "completed" || len(resources) != 0 {
		t.Fatalf("typed nil result: status=%s resources=%v", got, resources)
	}
	failed := &mcpsdk.CallToolResult{IsError: true, StructuredContent: map[string]any{"video_id": "11111111-1111-4111-8111-111111111111"}}
	if got := activityResultStatus("completed", failed, resources); got != "failed" || resources["video_id"] == "" {
		t.Fatalf("error result: status=%s resources=%v", got, resources)
	}
}

func TestActivityDropsSecretsAndNonIdentifiers(t *testing.T) {
	got := activityResources(map[string]any{"video_id": "11111111-1111-4111-8111-111111111111", "token": "secret", "password": "secret", "project_id": "https://private/?token=secret", "transcript": "private"})
	if len(got) != 1 || got["video_id"] == "" {
		t.Fatalf("unexpected journal payload: %#v", got)
	}
}

func TestPublishGuards(t *testing.T) {
	for _, p := range []*ffmpeg.ProbeResult{{Width: 1920, Height: 1080, Duration: 30}, {Width: 1080, Height: 1080, Duration: 30}, {Width: 1080, Height: 1920, Duration: 181}} {
		if validatePortraitPreset(p) == nil {
			t.Fatalf("bad Shorts accepted: %+v", p)
		}
	}
	if err := validatePortraitPreset(&ffmpeg.ProbeResult{Width: 1080, Height: 1920, Duration: 30}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{}`, `{"enabled":true,"status":"ok","span_timebase":"unknown"}`, `{"enabled":true,"status":"ok","span_timebase":"export","words_flagged":2,"words_aligned":1}`, `{"enabled":true,"status":"ok","span_timebase":"export","words_flagged":2,"words_aligned":2,"fallback_words":["fuck"]}`, `{"enabled":true,"status":"ok","span_timebase":"export","words_flagged":1,"words_aligned":1,"failed_words":[{"word":"fuck"}]}`} {
		if validateCensorEvidence([]byte(raw)) == nil {
			t.Fatal("incomplete evidence accepted")
		}
	}
	if err := validateCensorEvidence([]byte(`{"enabled":true,"status":"ok","span_timebase":"export","words_flagged":2,"words_aligned":2}`)); err != nil {
		t.Fatal(err)
	}
	source := "https://www.youtube.com/watch?v=source123"
	for _, link := range []string{source, "youtu.be/source123?t=23", "https://youtube.com/shorts/source123"} {
		if !metadataContainsSource("Credit "+link, source) {
			t.Fatal("source link escaped", link)
		}
	}
	if metadataContainsSource("Related: https://youtu.be/our-parent", source) {
		t.Fatal("own parent link rejected")
	}
}

func TestPublishAllowsPackagingOnlyRevision(t *testing.T) {
	doc := stitch.Document{Title: "before", Width: 1080, Height: 1920}
	raw, _ := json.Marshal(doc)
	job := stitch.RenderJob{Revision: 1, Document: raw}
	doc.Title = "after"
	current := stitch.Snapshot{Revision: 2, Document: doc}
	if !publishRevisionCompatible(job, current) {
		t.Fatal("title-only update required render")
	}
	current.Document.Width = 1920
	if publishRevisionCompatible(job, current) {
		t.Fatal("changed render geometry accepted")
	}
}

func TestHostAgreementIncludesSecondHostAndSize(t *testing.T) {
	a := stitch.TeaserLayout{Mode: "screen_hosts", Crops: []stitch.TeaserCrop{{Name: "screen"}, {Name: "host_a", Width: .2}, {Name: "host_b", Width: .2}}}
	b := a
	b.Crops = append([]stitch.TeaserCrop(nil), a.Crops...)
	b.Crops[2].Width = .4
	if !hostCropsDisagree([]stitch.TeaserLayout{a, b}) {
		t.Fatal("host_b size change ignored")
	}
}

func TestFaceCoverageUsesRenderedCoverGeometry(t *testing.T) {
	face := &db.ListVideoFacesRow{Width: 1920, Height: 1080, Box: []byte(`{"x1":50,"y1":100,"x2":200,"y2":300}`)}
	pane := stitch.TimelinePane{Width: 1, Height: 1, Crop: stitch.TeaserCrop{Width: 1, Height: 1}}
	if faceVisibleInPane(face, pane, "cover", 1080, 1920) {
		t.Fatal("face cut off by portrait cover accepted")
	}
	if !faceVisibleInPane(face, pane, "contain", 1080, 1920) {
		t.Fatal("contained full-frame face rejected")
	}
}
