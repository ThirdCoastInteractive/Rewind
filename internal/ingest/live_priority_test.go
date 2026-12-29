package ingest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestLivePriority(t *testing.T) {
	cases := []struct {
		name    string
		isLive  bool
		wasLive bool
		status  string
		want    int32
	}{
		{name: "vod", want: 160},
		{name: "is_live flag", isLive: true, want: 5},
		{name: "was_live flag", wasLive: true, want: 5},
		{name: "status is_live", status: "is_live", want: 5},
		{name: "status was_live", status: " WAS_LIVE ", want: 5},
		{name: "both flags", isLive: true, wasLive: true, status: "was_live", want: 5},
		{name: "post_live stays background", status: "post_live", want: 160},
		{name: "upcoming stays background", status: "is_upcoming", want: 160},
		{name: "not live", status: "not_live", want: 160},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := liveTranscribePriority(tc.isLive, tc.wasLive, tc.status)
			if got != tc.want {
				t.Fatalf("liveTranscribePriority(%v, %v, %q)=%d want %d", tc.isLive, tc.wasLive, tc.status, got, tc.want)
			}
		})
	}
	if LiveTranscribePriority != 5 {
		t.Fatalf("LiveTranscribePriority=%d want 5", LiveTranscribePriority)
	}
	if plugin.PriorityFresh <= LiveTranscribePriority {
		t.Fatalf("follow-on priority %d must not jump ahead of live transcribe %d", plugin.PriorityFresh, LiveTranscribePriority)
	}
}

func TestPriorityShowUsesConfiguredCreatorIDs(t *testing.T) {
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{
		"ml.priority_shows": "77dd420f-36ba-4a80-84d6-3cda5047ffae,74a8502f-a33f-4d24-8454-c7e2fa958eae",
	})
	var configured, other, invalid pgtype.UUID
	if err := configured.Scan("74a8502f-a33f-4d24-8454-c7e2fa958eae"); err != nil {
		t.Fatal(err)
	}
	if err := other.Scan("2dbdb2c1-ca02-4f9b-80fe-c0e5b6ec2ea8"); err != nil {
		t.Fatal(err)
	}
	if !isPriorityShow(ctx, configured) || isPriorityShow(ctx, other) || isPriorityShow(ctx, invalid) {
		t.Fatal("priority show lookup did not follow the configured creator ids")
	}
}
