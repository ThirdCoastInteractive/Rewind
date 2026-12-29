package video_api

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestRedownloadSourcePinsKickBroadcast(t *testing.T) {
	const vod = "https://kick.com/example/videos/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	const legacy = "https://kick.com/livestreams/12345"
	const info = `{"rewind_capture_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","webpage_url":"https://kick.com/example","channel_id":"12345"}`
	for _, tc := range []struct {
		src, info      string
		requireKickVOD bool
		want           string
	}{
		{vod, "", true, vod},
		{legacy, info, true, vod},
		{legacy, "", false, ""},
		{"https://kick.com/example", "", false, ""},
		{"https://kick.com/example/videos/invalid", "", false, ""},
		{"https://example.com/video", "", true, ""},
		{"https://example.com/video", "", false, "https://example.com/video"},
		{"https://kick.com/example/clips/abc", "", false, "https://kick.com/example/clips/abc"},
	} {
		src, ok := redownloadSource(tc.src, []byte(tc.info), tc.requireKickVOD)
		if src != tc.want || ok != (tc.want != "") {
			t.Errorf("%q requireKickVOD=%t: got (%q, %v), want %q", tc.src, tc.requireKickVOD, src, ok, tc.want)
		}
	}
}

type kickRedownloadStore struct {
	db.Querier
	params *db.EnqueueDownloadJobOnceParams
}

func (s *kickRedownloadStore) EnqueueDownloadJobOnce(_ context.Context, params *db.EnqueueDownloadJobOnceParams) (*db.EnqueueDownloadJobOnceRow, error) {
	s.params = params
	return &db.EnqueueDownloadJobOnceRow{ID: db.OSSTenant(), Reused: true}, nil
}

func (s *kickRedownloadStore) GetDownloadJobByID(_ context.Context, id pgtype.UUID) (*db.DownloadJob, error) {
	return &db.DownloadJob{ID: id, Status: db.JobStatusProcessing}, nil
}

func TestKickRedownloadReusesOnlyActiveMedia(t *testing.T) {
	const src = "https://kick.com/example/videos/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	store := &kickRedownloadStore{}
	user := pgtype.UUID{Valid: true, Bytes: [16]byte{1}}
	job, err := enqueueRedownload(context.Background(), store, src, user)
	if err != nil || job.ID != db.OSSTenant() || job.Status != db.JobStatusProcessing {
		t.Fatalf("job = %+v, err = %v", job, err)
	}
	p := store.params
	if p == nil || !p.ActiveOnly || p.Refresh || p.ArchivedBy != user || p.URL != src || len(p.ExtraArgs) != 0 {
		t.Fatalf("bad media recovery request: %+v", p)
	}
}

type retainedKickStore struct {
	db.Querier
	jobs      []*db.DownloadJob
	requested pgtype.UUID
}

func (s *retainedKickStore) ListDownloadJobsByVideoID(context.Context, *db.ListDownloadJobsByVideoIDParams) ([]*db.DownloadJob, error) {
	return s.jobs, nil
}
func (s *retainedKickStore) EnqueueIngestJob(_ context.Context, id pgtype.UUID) (*db.EnqueueIngestJobRow, error) {
	s.requested = id
	return &db.EnqueueIngestJobRow{DownloadJobID: id}, nil
}
func TestRecoverKickFromOriginalCapture(t *testing.T) {
	video := &db.Video{ID: db.OSSTenant(), Src: "https://kick.com/example/videos/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}
	original := &db.DownloadJob{ID: pgtype.UUID{Valid: true, Bytes: [16]byte{7}}, VideoID: video.ID, Kind: "video", Status: db.JobStatusSucceeded}
	s := &retainedKickStore{jobs: []*db.DownloadJob{
		{Kind: "assets", Status: db.JobStatusSucceeded, VideoID: video.ID},
		{Kind: "video", Refresh: true, Status: db.JobStatusSucceeded, VideoID: video.ID},
		{Kind: "video", Status: db.JobStatusSucceeded, URL: video.Src},
		original,
	}}
	for _, exists := range []bool{false, true} {
		row, err := queueRetainedKick(context.Background(), s, video, func(job *db.DownloadJob, v *db.Video) bool {
			if job != original || v != video {
				t.Fatal("unrelated source selected")
			}
			return exists
		})
		if err != nil || (row != nil) != exists || s.requested.Valid != exists || (exists && s.requested != original.ID) {
			t.Fatalf("exists=%v row=%v request=%v err=%v", exists, row, s.requested, err)
		}
	}
}
