package ingest

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

type captureIdentityLookup struct {
	linked      *db.Video
	err         error
	source      *db.Video
	sourceCalls int
}

func (f *captureIdentityLookup) GetVideoByIDAndTenant(_ context.Context, p *db.GetVideoByIDAndTenantParams) (*db.Video, error) {
	if p.TenantID != db.OSSTenant() {
		panic("unscoped identity lookup")
	}
	return f.linked, f.err
}

func (f *captureIdentityLookup) SelectVideoBySrc(_ context.Context, p *db.SelectVideoBySrcParams) (*db.Video, error) {
	if p.TenantID != db.OSSTenant() {
		panic("unscoped source lookup")
	}
	f.sourceCalls++
	return f.source, nil
}

func TestIngestIdentityKeepsPublishedCapture(t *testing.T) {
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	f := &captureIdentityLookup{linked: &db.Video{ID: id, Src: "https://kick.com/livestreams/old-slug"}, source: &db.Video{Src: "https://kick.com/channel/videos/vod"}}
	got, err := selectIngestVideo(context.Background(), f, id, []string{f.source.Src})
	if err != nil || got != f.linked || f.sourceCalls != 0 {
		t.Fatalf("lost published row: got=%v err=%v lookups=%d", got, err, f.sourceCalls)
	}
	f.err = pgx.ErrNoRows
	got, err = selectIngestVideo(context.Background(), f, id, []string{f.source.Src})
	if err != nil || got != f.source {
		t.Fatalf("missing linked row must resolve source: %v %v", got, err)
	}
	f.err = errors.New("database unavailable")
	f.sourceCalls = 0
	if _, err = selectIngestVideo(context.Background(), f, id, []string{f.source.Src}); err == nil || f.sourceCalls != 0 {
		t.Fatal("database failure must not create a new identity")
	}
}
