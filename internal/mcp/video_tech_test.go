package mcp

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

func TestVideoTechnicalFields(t *testing.T) {
	date := pgtype.Date{Time: time.Date(2024, 3, 5, 15, 0, 0, 0, time.FixedZone("X", 3600)), Valid: true}
	probe := &videoinfo.ProbeInfo{
		Streams: []videoinfo.ProbeStream{
			{CodecType: "audio", Width: 640, Height: 480, AvgFrameRate: "1/1"},
			{CodecType: "video", Width: 1920, Height: 1080, AvgFrameRate: "30/1", RFrameRate: "90000/1"},
		},
	}
	got := videoTechnicalFields(&db.Video{UploadDate: date, ProbeData: probe})
	if got["upload_date"] != "2024-03-05" || got["width"] != 1920 || got["height"] != 1080 || got["fps"] != 30.0 {
		t.Fatalf("fields %+v", got)
	}
	if len(got) != 4 {
		t.Fatalf("len %d %+v", len(got), got)
	}

	noProbe := videoTechnicalFields(&db.Video{UploadDate: date})
	if noProbe["upload_date"] != "2024-03-05" || len(noProbe) != 1 {
		t.Fatalf("date only %+v", noProbe)
	}
	for _, key := range []string{"width", "height", "fps"} {
		if _, ok := noProbe[key]; ok {
			t.Fatalf("nil probe included %s: %+v", key, noProbe)
		}
	}

	if _, ok := videoTechnicalFields(&db.Video{})["upload_date"]; ok {
		t.Fatal("invalid date")
	}
	yearZero := videoTechnicalFields(&db.Video{
		UploadDate: pgtype.Date{Time: time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true},
		ProbeData:  probe,
	})
	if _, ok := yearZero["upload_date"]; ok || yearZero["width"] != 1920 {
		t.Fatalf("year 0 %+v", yearZero)
	}

	rOnly := videoTechnicalFields(&db.Video{ProbeData: &videoinfo.ProbeInfo{
		Streams: []videoinfo.ProbeStream{{CodecType: "video", Width: 1280, Height: 720, AvgFrameRate: "0/0", RFrameRate: "30000/1001"}},
	}})
	fps, ok := rOnly["fps"].(float64)
	if !ok || fps <= 29.96 || fps >= 29.98 || rOnly["width"] != 1280 || rOnly["height"] != 720 {
		t.Fatalf("r_frame_rate fallback %+v", rOnly)
	}
	if _, ok := rOnly["upload_date"]; ok {
		t.Fatal("missing date")
	}

	if videoTechnicalFields(nil) == nil || len(videoTechnicalFields(nil)) != 0 {
		t.Fatal("nil video")
	}
}
