package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestSoundEventFilter(t *testing.T) {
	rows := []*db.ListMediaEventsForSetRow{
		{Kind: "laughter", StartTs: 1, EndTs: 2, ScorePeak: 0.9, ScoreMean: 0.4},
		{Kind: "applause", StartTs: 5, EndTs: 8, ScorePeak: 0.7, ScoreMean: 0.3},
		{Kind: "music", StartTs: 8, EndTs: 12, ScorePeak: 0.6, ScoreMean: 0.5},
		{Kind: "laughter", StartTs: 20, EndTs: 21, ScorePeak: 0.2, ScoreMean: 0.1},
		nil,
	}
	set := &db.GetLatestAudioEventSetRow{Status: "succeeded"}
	cases := []struct {
		name      string
		start     float64
		end       float64
		kinds     []string
		wantN     int
		wantKinds []string
		wantErr   string
	}{
		{name: "all", wantN: 4, wantKinds: []string{"laughter", "applause", "music", "laughter"}},
		{name: "overlap", start: 7, end: 9, wantN: 2, wantKinds: []string{"applause", "music"}},
		{name: "touching boundary excluded", start: 2, end: 5, wantN: 0, wantKinds: []string{}},
		{name: "end not after start", start: 10, end: 10, wantN: 4, wantKinds: []string{"laughter", "applause", "music", "laughter"}},
		{name: "kinds", kinds: []string{"Music", " laughter "}, wantN: 3, wantKinds: []string{"laughter", "music", "laughter"}},
		{name: "blank kinds", kinds: []string{" ", ""}, wantN: 4, wantKinds: []string{"laughter", "applause", "music", "laughter"}},
		{name: "bad kind", kinds: []string{"joke"}, wantErr: "laughter"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildSoundEventResult(set, rows, tc.start, tc.end, tc.kinds)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err=%v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != "succeeded" || len(got.Events) != tc.wantN {
				t.Fatalf("status=%s events=%+v", got.Status, got.Events)
			}
			for i, kind := range tc.wantKinds {
				if got.Events[i].Kind != kind {
					t.Fatalf("event %d kind=%s want %s", i, got.Events[i].Kind, kind)
				}
			}
		})
	}

	raw, err := json.Marshal(filterSoundEvents(rows[:1], 0, 0, nil)[0])
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"start", "end", "kind", "score_peak", "score_mean"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("missing %s in %s", key, raw)
		}
	}
	if decoded["start"] != float64(1) || decoded["end"] != float64(2) || decoded["kind"] != "laughter" || decoded["score_peak"] != 0.9 || decoded["score_mean"] != 0.4 {
		t.Fatalf("json %s", raw)
	}
}

func TestSoundEventUnsucceededSet(t *testing.T) {
	rows := []*db.ListMediaEventsForSetRow{{Kind: "laughter", StartTs: 1, EndTs: 2, ScorePeak: 1, ScoreMean: 0.5}}
	for _, status := range []string{"failed", "queued", "running", ""} {
		got, err := buildSoundEventResult(&db.GetLatestAudioEventSetRow{Status: status}, rows, 0, 30, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := status
		if strings.TrimSpace(status) == "" {
			want = "missing"
		}
		if got.Status != want || len(got.Events) != 0 {
			t.Fatalf("status %q -> %+v", status, got)
		}
	}
	got, err := buildSoundEventResult(nil, rows, 1, 3, []string{"music"})
	if err != nil || got.Status != "missing" || len(got.Events) != 0 {
		t.Fatalf("missing %+v err=%v", got, err)
	}
	if _, err = buildSoundEventResult(nil, rows, 0, 0, []string{"song"}); err == nil {
		t.Fatal("accepted song")
	}
	queued := analysisEnqueueResult("vid", false)
	present := analysisEnqueueResult("vid", true)
	if queued["queued"] != true || queued["already_present"] != false || present["queued"] != false || present["already_present"] != true {
		t.Fatalf("queued=%v present=%v", queued, present)
	}
}

func TestSoundEventToolsRegisteredAndHiddenOnLive(t *testing.T) {
	names := listedToolDescriptions(t, newServer(nil))
	for _, name := range []string{"get_sound_events", "enqueue_sound_events"} {
		desc, ok := names[name]
		if !ok {
			t.Fatalf("missing %s", name)
		}
		if !strings.Contains(desc, "detector labels, not proof of a joke or a song") {
			t.Fatalf("%s description %q", name, desc)
		}
		if _, listed := liveMCPToolAllowlist()[name]; listed {
			t.Fatalf("%s is on the Live allowlist", name)
		}
	}
	if !strings.Contains(names["get_sound_events"], "Read-only") {
		t.Fatalf("get description %q", names["get_sound_events"])
	}
	if !strings.Contains(names["enqueue_sound_events"], "mcp:write") || !strings.Contains(names["enqueue_sound_events"], "already_present") {
		t.Fatalf("enqueue description %q", names["enqueue_sound_events"])
	}
	srv := newServer(nil)
	srv.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	live := listedToolDescriptions(t, srv)
	for _, name := range []string{"get_sound_events", "enqueue_sound_events"} {
		if _, ok := live[name]; ok {
			t.Fatalf("Live catalog exposed %s", name)
		}
	}
	if _, ok := live["get_transcript"]; !ok {
		t.Fatal("Live catalog hid get_transcript")
	}
}

func TestSoundEventToolsRejectWithoutDB(t *testing.T) {
	ctx := context.Background()
	if _, _, err := getSoundEvents(nil)(ctx, nil, nil); err == nil || !strings.Contains(err.Error(), "video_id") {
		t.Fatal(err)
	}
	if _, _, err := getSoundEvents(nil)(ctx, nil, &soundEventArgs{VideoID: "nope"}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatal(err)
	}
	const id = "11111111-1111-1111-1111-111111111111"
	if _, _, err := getSoundEvents(nil)(ctx, nil, &soundEventArgs{VideoID: id}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatal(err)
	}
	if _, _, err := enqueueSoundEvents(nil)(ctx, nil, &enqueueMediaArgs{VideoID: id}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatal(err)
	}
	readOnly := withToken(ctx, &db.APIToken{Scopes: []string{"mcp:read"}})
	if _, _, err := enqueueSoundEvents(nil)(readOnly, nil, &enqueueMediaArgs{VideoID: id}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatal(err)
	}
	write := withToken(ctx, &db.APIToken{Scopes: []string{"mcp:write"}})
	if _, _, err := enqueueSoundEvents(nil)(write, nil, &enqueueMediaArgs{VideoID: "nope"}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatal(err)
	}
	if _, _, err := enqueueSoundEvents(nil)(write, nil, &enqueueMediaArgs{VideoID: id}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatal(err)
	}
}
