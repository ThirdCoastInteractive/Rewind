package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestSplitBySpeakerFlagsOverlap(t *testing.T) {
	const person = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	got := stitch.SplitBySpeaker([]stitch.SpeakerTurn{
		{Start: 0, End: 4, Speaker: "A"},
		{Start: 2, End: 5, Speaker: "B"},
	}, map[string]string{"A": person}, 0, 6)
	if len(got) != 2 {
		t.Fatalf("dropped a speaker: %+v", got)
	}
	by := map[string]stitch.SpokenSpan{}
	for _, span := range got {
		by[span.Speaker] = span
	}
	a, b := by["A"], by["B"]
	if !a.Overlap || !b.Overlap {
		t.Fatalf("overlap not flagged: %+v", got)
	}
	if a.PersonID != person || a.Speaker != "A" || b.PersonID != "" || b.Speaker != "B" {
		t.Fatalf("who %+v", got)
	}
	if a.Start != 0 || a.End != 4 || b.Start != 2 || b.End != 5 {
		t.Fatalf("times %+v", got)
	}

	ctx := context.Background()
	const id = "11111111-1111-1111-1111-111111111111"
	res, _, err := runSplitBySpeaker(nil,
		func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error) {
			return &db.Video{}, nil
		},
		func(context.Context, *db.Queries, pgtype.UUID) (splitLoaded, error) {
			return splitLoaded{
				turns: []stitch.SpeakerTurn{
					{Start: 0, End: 4, Speaker: "A"},
					{Start: 2, End: 5, Speaker: "B"},
				},
				people: map[string]string{"A": person},
			}, nil
		},
	)(ctx, nil, &speakerSplitArgs{VideoID: id, Start: 0, End: 6})
	if err != nil {
		t.Fatal(err)
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatal("no text")
	}
	var body struct {
		VideoID  string              `json:"video_id"`
		Segments []stitch.SpokenSpan `json:"segments"`
	}
	if err = json.Unmarshal([]byte(text.Text), &body); err != nil {
		t.Fatal(err)
	}
	if body.VideoID != id || len(body.Segments) != 2 || !body.Segments[0].Overlap || !body.Segments[1].Overlap {
		t.Fatalf("body %s", text.Text)
	}
}

func TestSplitBySpeakerEmptyRange(t *testing.T) {
	ctx := context.Background()
	res, _, err := runSplitBySpeaker(nil,
		func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error) {
			return &db.Video{}, nil
		},
		func(context.Context, *db.Queries, pgtype.UUID) (splitLoaded, error) {
			return splitLoaded{turns: []stitch.SpeakerTurn{{Start: 0, End: 1, Speaker: "A"}}}, nil
		},
	)(ctx, nil, &speakerSplitArgs{VideoID: "11111111-1111-1111-1111-111111111111", Start: 10, End: 12})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcpsdk.TextContent).Text
	var body struct {
		Segments []stitch.SpokenSpan `json:"segments"`
	}
	if err = json.Unmarshal([]byte(text), &body); err != nil {
		t.Fatal(err)
	}
	if body.Segments == nil || len(body.Segments) != 0 {
		t.Fatalf("segments %s", text)
	}
}

func TestSplitBySpeakerVideoNotFound(t *testing.T) {
	ctx := context.Background()
	_, _, err := runSplitBySpeaker(nil,
		func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error) {
			return nil, pgx.ErrNoRows
		},
		func(context.Context, *db.Queries, pgtype.UUID) (splitLoaded, error) {
			t.Fatal("load should not run")
			return splitLoaded{}, nil
		},
	)(ctx, nil, &speakerSplitArgs{VideoID: "11111111-1111-1111-1111-111111111111", Start: 0, End: 1})
	if err == nil || err.Error() != "video not found" {
		t.Fatal(err)
	}
	if _, _, err = splitBySpeaker(nil)(ctx, nil, &speakerSplitArgs{VideoID: "nope", Start: 0, End: 1}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatal(err)
	}
	if _, _, err = splitBySpeaker(nil)(ctx, nil, &speakerSplitArgs{VideoID: "11111111-1111-1111-1111-111111111111", Start: 1, End: 1}); err == nil || !strings.Contains(err.Error(), "end must be greater than start") {
		t.Fatal(err)
	}
}
