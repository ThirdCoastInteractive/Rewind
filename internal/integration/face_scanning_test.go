//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	visionapi "thirdcoast.systems/rewind/cmd/web/handlers/api/vision_api"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func faceTestVideo(t *testing.T, dbc *db.DatabaseConnection) (pgtype.UUID, string) {
	t.Helper()
	ctx := context.Background()
	user := insertCreatorTestUser(t, dbc)
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	mediaPath := filepath.Join(t.TempDir(), "fixture.mp4")
	if err := os.WriteFile(mediaPath, []byte("fixture media bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := dbc.Pool.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,video_path,duration_seconds,file_size) VALUES($1,$2,$3,'face fixture',$4,10,19)`, id, "https://face-fixture.invalid/"+id.String(), user, mediaPath)
	if err != nil {
		t.Fatal(err)
	}
	return id, mediaPath
}

func TestFaceAutoSelectionHonorsExplicitExclusionAndDoesNotBackfill(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	archived, _ := faceTestVideo(t, dbc)
	archivedVideo, err := dbc.Queries(ctx).GetVideoByID(ctx, archived)
	if err != nil {
		t.Fatal(err)
	}
	var selected bool
	if err := dbc.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM face_index_selections WHERE video_id=$1)`, archived).Scan(&selected); err != nil || selected {
		t.Fatalf("preexisting archive video was auto-selected: selected=%v err=%v", selected, err)
	}
	if err := vision.AutoSelectCompletedMedia(ctx, dbc.Queries(ctx), archivedVideo, false); err != nil {
		t.Fatal(err)
	}
	if err := vision.AutoSelectCompletedMedia(ctx, dbc.Queries(ctx), archivedVideo, true); err != nil {
		t.Fatal(err)
	}
	var enabled bool
	if err := dbc.Pool.QueryRow(ctx, `SELECT enabled FROM face_index_selections WHERE video_id=$1`, archived).Scan(&enabled); err != nil || !enabled {
		t.Fatalf("newly completed video default selection = %v, err=%v", enabled, err)
	}
	if err := dbc.Queries(ctx).SelectFaceVideo(ctx, &db.SelectFaceVideoParams{VideoID: archived, Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Queries(ctx).AutoSelectFaceVideo(ctx, archived); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `SELECT enabled FROM face_index_selections WHERE video_id=$1`, archived).Scan(&enabled); err != nil || enabled {
		t.Fatalf("automatic selection overwrote explicit exclusion: enabled=%v err=%v", enabled, err)
	}
	_, channels := creatorFixture(t, dbc, "face scan channel", 1)
	channelVideo, _ := faceTestVideo(t, dbc)
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET channel_row_id=$2 WHERE id=$1`, channelVideo, channels[0]); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Queries(ctx).SelectFaceChannel(ctx, &db.SelectFaceChannelParams{ChannelID: channels[0], Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Queries(ctx).AutoSelectFaceVideo(ctx, channelVideo); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM face_index_selections WHERE video_id=$1)`, channelVideo).Scan(&selected); err != nil || selected {
		t.Fatalf("automatic selection bypassed explicit channel exclusion: selected=%v err=%v", selected, err)
	}
	disabledVideoID, _ := faceTestVideo(t, dbc)
	disabledVideo, err := dbc.Queries(ctx).GetVideoByID(ctx, disabledVideoID)
	if err != nil {
		t.Fatal(err)
	}
	disabledCtx := runtimecfg.WithSnapshot(ctx, runtimecfg.Snapshot{"vision.face_auto_scan": false})
	if err := vision.AutoSelectCompletedMedia(disabledCtx, dbc.Queries(ctx), disabledVideo, true); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM face_index_selections WHERE video_id=$1)`, disabledVideoID).Scan(&selected); err != nil || selected {
		t.Fatalf("runtime-disabled auto scan enrolled video: selected=%v err=%v", selected, err)
	}
}

func faceModelServer(ready bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/capabilities" {
			http.NotFound(w, r)
			return
		}
		model := vision.Model{Name: vision.FaceModel, Ready: ready, Fingerprint: "face-test-v1", Dimensions: 512, Recipe: "test-recipe", Revision: "test-revision", License: "test-license"}
		_ = json.NewEncoder(w).Encode(vision.Capabilities{Models: []vision.Model{model}})
	}))
}

func TestFaceSelectionEnqueuesDeduplicatesRetriesAndRecognizesCurrentIndex(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	videoID, mediaPath := faceTestVideo(t, dbc)
	modelServer := faceModelServer(true)
	defer modelServer.Close()
	t.Setenv("VISION_URL", modelServer.URL)
	asset := frames.Asset{ID: videoID.String(), File: mediaPath, Duration: 10}
	fingerprint := frames.MediaFingerprint(asset)
	selectVideo := func() vision.FaceSelectionResult { return vision.SelectFaceIndex(ctx, dbc, videoID) }
	if got := selectVideo(); got.Status != "queued" {
		t.Fatalf("first selection = %+v, want queued", got)
	}
	if got := selectVideo(); got.Status != "queued" {
		t.Fatalf("repeat selection = %+v, want existing queued job", got)
	}
	var count int
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM ml_jobs WHERE video_id=$1 AND kind='face_index' AND transcript_hash=$2 AND model_digest='face-test-v1' AND prompt_version='samples-5s-v1'`, videoID, fingerprint).Scan(&count); err != nil || count != 1 {
		t.Fatalf("matching scan job count = %d, err=%v, want one", count, err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE ml_jobs SET status='failed',last_error='fixture failure' WHERE video_id=$1 AND kind='face_index'`, videoID); err != nil {
		t.Fatal(err)
	}
	if got := selectVideo(); got.Status != "queued" {
		t.Fatalf("retry selection = %+v, want queued", got)
	}
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM ml_jobs WHERE video_id=$1 AND kind='face_index' AND transcript_hash=$2`, videoID, fingerprint).Scan(&count); err != nil || count != 1 {
		t.Fatalf("retry duplicated job: count=%d err=%v", count, err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE ml_jobs SET status='succeeded' WHERE video_id=$1 AND kind='face_index'`, videoID); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES('face-test-v1','buffalo_l','test-revision','test-recipe',512,'test-license') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active) VALUES($1,'face-test-v1',$2,5,0,10,'succeeded',true)`, videoID, fingerprint); err != nil {
		t.Fatal(err)
	}
	if got := selectVideo(); got.Status != "current" {
		t.Fatalf("selection with current index = %+v, want current", got)
	}
}

func TestFaceSelectionReportsUnavailableModel(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	videoID, _ := faceTestVideo(t, dbc)
	modelServer := faceModelServer(false)
	defer modelServer.Close()
	t.Setenv("VISION_URL", modelServer.URL)
	if got := vision.SelectFaceIndex(ctx, dbc, videoID); got.Status != "unavailable" || got.Message != "face model is unavailable" {
		t.Fatalf("unavailable model result = %+v", got)
	}
}

func TestFaceCompletionGroupsOnlyItsSavedSetInBatches(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	modelServer := faceModelServer(true)
	t.Cleanup(modelServer.Close)
	t.Setenv("VISION_URL", modelServer.URL)
	t.Setenv("FACE_AUTO_GROUP_ENABLED", "true")
	q := dbc.Queries(ctx)
	prepare := func() (*db.MlJob, pgtype.UUID) {
		t.Helper()
		videoID, mediaPath := faceTestVideo(t, dbc)
		if result := vision.SelectFaceIndex(ctx, dbc, videoID); result.Status != "queued" {
			t.Fatalf("select scan: %+v", result)
		}
		var jobID, setID pgtype.UUID
		fingerprint := frames.MediaFingerprint(frames.Asset{ID: videoID.String(), File: mediaPath, Duration: 10})
		if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active,next_sample)
			VALUES($1,'face-test-v1',$2,5,0,10,'succeeded',true,2) RETURNING id`, videoID, fingerprint).Scan(&setID); err != nil {
			t.Fatal(err)
		}
		if err := dbc.Pool.QueryRow(ctx, `SELECT id FROM ml_jobs WHERE video_id=$1 AND kind='face_index'`, videoID).Scan(&jobID); err != nil {
			t.Fatal(err)
		}
		job, err := q.ClaimMLJobByID(ctx, &db.ClaimMLJobByIDParams{ID: jobID, WorkerID: "face-grouping-test", MaxAttempts: 50})
		if err != nil {
			t.Fatal(err)
		}
		return job, setID
	}
	addFace := func(setID pgtype.UUID, sample, index int, person pgtype.UUID) pgtype.UUID {
		t.Helper()
		var faceID pgtype.UUID
		if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment)
			VALUES($1,$2,$3,$2*5,'fixture',100,100,'{"x1":10,"y1":10,"x2":90,"y2":90}',0.9,true,$4::vector,$5,
			CASE WHEN $5::uuid IS NULL THEN 'unassigned' ELSE 'manual' END) RETURNING id`, setID, sample, index, "[1,"+repeatZeros(511)+"]", person).Scan(&faceID); err != nil {
			t.Fatal(err)
		}
		return faceID
	}
	_, otherSet := prepare()
	var person pgtype.UUID
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO people(name) VALUES('Fixture person') RETURNING id`).Scan(&person); err != nil {
		t.Fatal(err)
	}
	validRepresentative := addFace(otherSet, 0, 0, person)
	addFace(otherSet, 1, 0, pgtype.UUID{})

	emptyJob, _ := prepare()
	var retiredSet pgtype.UUID
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status)
		VALUES($1,'face-test-v1','retired',5,0,10,'succeeded') RETURNING id`, emptyJob.VideoID).Scan(&retiredSet); err != nil {
		t.Fatal(err)
	}
	retiredRepresentative := addFace(retiredSet, 0, 0, person)
	if _, err := dbc.Pool.Exec(ctx, `UPDATE people SET representative_id=$2 WHERE id=$1`, person, retiredRepresentative); err != nil {
		t.Fatal(err)
	}
	lock, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	if _, err = lock.Exec(ctx, `SELECT pg_advisory_xact_lock(74823191)`); err != nil {
		t.Fatal(err)
	}
	emptyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = vision.IndexFaceJob(emptyCtx, dbc, emptyJob)
	cancel()
	if err != nil {
		t.Fatalf("zero-face scan should finish without the grouping lock: %v", err)
	}
	if err = lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var representative pgtype.UUID
	if err = dbc.Pool.QueryRow(ctx, `SELECT representative_id FROM people WHERE id=$1`, person).Scan(&representative); err != nil || representative != validRepresentative {
		t.Fatalf("zero-face scan representative = %s, err = %v, want %s", representative, err, validRepresentative)
	}

	scanJob, scanSet := prepare()
	for i := range 10 {
		addFace(scanSet, i/5, i%5, pgtype.UUID{})
	}
	if _, err = dbc.Pool.Exec(ctx, `UPDATE face_index_sets SET status='processing', next_sample=1 WHERE id=$1`, scanSet); err != nil {
		t.Fatal(err)
	}
	if state, err := vision.ReadFaceScanState(ctx, q, scanJob.VideoID); err != nil || state.Progress != "Scanned through 5 of 10 seconds." {
		t.Fatalf("partially scanned state = %+v, err = %v", state, err)
	}
	if _, err = dbc.Pool.Exec(ctx, `UPDATE face_index_sets SET status='succeeded', next_sample=2 WHERE id=$1`, scanSet); err != nil {
		t.Fatal(err)
	}
	if state, err := vision.ReadFaceScanState(ctx, q, scanJob.VideoID); err != nil || state.Progress != "Frame scan complete. Finishing face analysis." {
		t.Fatalf("completed frame scan state = %+v, err = %v", state, err)
	}
	checkAssigned := func(want int) {
		t.Helper()
		var assigned, unrelated int
		if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM face_observations WHERE set_id=$1 AND person_id=$2 AND assignment='automatic'`, scanSet, person).Scan(&assigned); err != nil {
			t.Fatal(err)
		}
		if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM face_observations WHERE set_id=$1 AND grouping_checked_at IS NOT NULL`, otherSet).Scan(&unrelated); err != nil {
			t.Fatal(err)
		}
		if assigned != want || unrelated != 0 {
			t.Fatalf("got %d grouping matches and %d unrelated checks, want %d matches and no unrelated checks", assigned, unrelated, want)
		}
	}
	if err = vision.IndexFaceJob(ctx, dbc, scanJob); !errors.Is(err, vision.ErrYield) {
		t.Fatalf("first grouping batch should yield: %v", err)
	}
	checkAssigned(8)
	if err = vision.IndexFaceJob(ctx, dbc, scanJob); err != nil {
		t.Fatalf("resumed grouping batch should finish: %v", err)
	}
	checkAssigned(10)
	if _, err = dbc.Pool.Exec(ctx, `UPDATE ml_jobs SET status='failed', last_error='face preview storage is unavailable' WHERE id=$1`, scanJob.ID); err != nil {
		t.Fatal(err)
	}
	if state, err := vision.ReadFaceScanState(ctx, q, scanJob.VideoID); err != nil || state.Status != "failed" || state.Message != "face preview storage is unavailable" {
		t.Fatalf("failed scan state = %+v, err = %v", state, err)
	}
}

func TestFaceSelectionRejectsDeletedVideoWithoutPersistingSelection(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	videoID, _ := faceTestVideo(t, dbc)
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET deleted_at=now() WHERE id=$1`, videoID); err != nil {
		t.Fatal(err)
	}
	if got := vision.SelectFaceIndex(ctx, dbc, videoID); got.Status != "rejected" {
		t.Fatalf("deleted video selection = %+v, want rejected", got)
	}
	var selected bool
	if err := dbc.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM face_index_selections WHERE video_id=$1)`, videoID).Scan(&selected); err != nil || selected {
		t.Fatalf("deleted video persisted selection: selected=%v err=%v", selected, err)
	}
}

type faceTestDenyVideo struct{ denied string }

func (g faceTestDenyVideo) Allow(_ context.Context, _ *plugin.Actor, _ string, resource string) bool {
	return resource != g.denied
}

func TestBulkFaceSelectionChecksAuthorizationForEveryVideoID(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	allowedID, _ := faceTestVideo(t, dbc)
	deniedID, _ := faceTestVideo(t, dbc)
	var ownerID pgtype.UUID
	var ownerName string
	if err := dbc.Pool.QueryRow(ctx, `SELECT u.id,u.user_name FROM users u JOIN videos v ON v.archived_by=u.id WHERE v.id=$1`, allowedID).Scan(&ownerID, &ownerName); err != nil {
		t.Fatal(err)
	}
	previousPlugins := plugin.Current()
	plugin.Reset()
	plugin.Use(plugin.Set{Authz: faceTestDenyVideo{denied: deniedID.String()}})
	t.Cleanup(func() { plugin.Reset(); plugin.Use(previousPlugins) })
	modelServer := faceModelServer(true)
	defer modelServer.Close()
	t.Setenv("VISION_URL", modelServer.URL)
	manager := auth.NewSessionManager("face-bulk-handler-test-secret")
	cookieWriter := httptest.NewRecorder()
	cookieRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	if err := manager.SaveSession(cookieWriter, cookieRequest, ownerID.String(), ownerName, auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	cookies := cookieWriter.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("session cookie was not issued")
	}
	server := echo.New()
	visionapi.Register(server, manager, dbc)
	unknownID := uuid.NewString()
	body, err := json.Marshal(map[string][]string{"video_ids": {allowedID.String(), deniedID.String(), unknownID}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/face-index-selection/bulk", bytes.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.AddCookie(cookies[0])
	response := httptest.NewRecorder()
	server.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("bulk response status=%d body=%s", response.Code, response.Body.String())
	}
	var result struct {
		Results []struct {
			VideoID string `json:"video_id"`
			Status  string `json:"status"`
		} `json:"results"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode bulk response: %v body=%s", err, response.Body.String())
	}
	statuses := map[string]string{}
	for _, item := range result.Results {
		statuses[item.VideoID] = item.Status
	}
	if statuses[allowedID.String()] != "queued" || statuses[deniedID.String()] != "rejected" || statuses[unknownID] != "rejected" || len(result.Results) != 3 {
		t.Fatalf("bulk per-ID results = %#v", statuses)
	}
	var deniedSelected bool
	if err := dbc.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM face_index_selections WHERE video_id=$1)`, deniedID).Scan(&deniedSelected); err != nil || deniedSelected {
		t.Fatalf("denied video selection persisted: selected=%v err=%v", deniedSelected, err)
	}
}

func TestRepresentativeGetServesOnlyPreparedCacheAndChecksVideoAccess(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	videoID, mediaPath := faceTestVideo(t, dbc)
	var ownerID pgtype.UUID
	var ownerName string
	if err := dbc.Pool.QueryRow(ctx, `SELECT u.id,u.user_name FROM users u JOIN videos v ON v.archived_by=u.id WHERE v.id=$1`, videoID).Scan(&ownerID, &ownerName); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES('preview-face-test','buffalo_l','r1','recipe',512,'license')`); err != nil {
		t.Fatal(err)
	}
	fingerprint := frames.MediaFingerprint(frames.Asset{ID: videoID.String(), File: mediaPath, Duration: 10})
	var setID, personID, faceID uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active) VALUES($1,'preview-face-test',$2,5,0,10,'succeeded',true) RETURNING id`, videoID, fingerprint).Scan(&setID); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO people(name) VALUES('Prepared preview person') RETURNING id`).Scan(&personID); err != nil {
		t.Fatal(err)
	}
	vector := "[" + repeatZeros(512) + "]"
	box := `{"x1":10,"y1":10,"x2":90,"y2":90}`
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id) VALUES($1,0,0,1,'fixture-ref',100,100,$2,0.9,true,$3::vector,$4) RETURNING id`, setID, box, vector, personID).Scan(&faceID); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE people SET representative_id=$2 WHERE id=$1`, personID, faceID); err != nil {
		t.Fatal(err)
	}
	frame := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			frame.Set(x, y, color.RGBA{R: 180, G: 90, B: 20, A: 255})
		}
	}
	var jpegBuffer bytes.Buffer
	if err := jpeg.Encode(&jpegBuffer, frame, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	asset := frames.Asset{ID: videoID.String(), Directory: filepath.Dir(mediaPath), File: mediaPath, Duration: 10}
	if err := frames.StoreFacePreview(asset, fingerprint, setID.String(), 0, 0, []byte(box), 100, 100, jpegBuffer.Bytes()); err != nil {
		t.Fatal(err)
	}
	previousPlugins := plugin.Current()
	plugin.Reset()
	plugin.Use(plugin.Set{Authz: faceTestDenyVideo{}})
	t.Cleanup(func() { plugin.Reset(); plugin.Use(previousPlugins) })
	manager := auth.NewSessionManager("face-preview-handler-test-secret")
	cookieWriter := httptest.NewRecorder()
	if err := manager.SaveSession(cookieWriter, httptest.NewRequest(http.MethodGet, "/", nil), ownerID.String(), ownerName, auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	visionapi.Register(e, manager, dbc)
	request := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/people/"+personID.String()+"/representative", nil)
		req.AddCookie(cookieWriter.Result().Cookies()[0])
		response := httptest.NewRecorder()
		e.ServeHTTP(response, req)
		return response
	}
	served := request()
	if served.Code != http.StatusOK || served.Header().Get(echo.HeaderContentType) != "image/jpeg" {
		t.Fatalf("cache-only preview status=%d content-type=%q body=%s", served.Code, served.Header().Get(echo.HeaderContentType), served.Body.String())
	}
	// The archived fixture file contains non-video bytes. A 200 response proves
	// the GET used the prepared crop and did not invoke a decoder or ffmpeg.
	plugin.Reset()
	plugin.Use(plugin.Set{Authz: faceTestDenyVideo{denied: videoID.String()}})
	denied := request()
	if denied.Code != http.StatusNotFound {
		t.Fatalf("cross-owner representative status=%d body=%s; want not found", denied.Code, denied.Body.String())
	}
}

func TestFaceRepresentativeRebindsWhenOldIndexIsRetired(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	videoID, _ := faceTestVideo(t, dbc)
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES('old-face-test','buffalo_l','r1','recipe',512,'license'),('new-face-test','buffalo_l','r2','recipe',512,'license')`); err != nil {
		t.Fatal(err)
	}
	var oldSet, newSet, oldFace, newFace, person uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active) VALUES($1,'old-face-test','old-asset',5,0,10,'succeeded',false) RETURNING id`, videoID).Scan(&oldSet); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active) VALUES($1,'new-face-test','new-asset',5,0,10,'succeeded',true) RETURNING id`, videoID).Scan(&newSet); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO people(name) VALUES('fixture person') RETURNING id`).Scan(&person); err != nil {
		t.Fatal(err)
	}
	vector := "[" + repeatZeros(512) + "]"
	box := `{"x1":10,"y1":10,"x2":30,"y2":30}`
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id) VALUES($1,0,0,1,'old',100,100,$2,0.8,true,$3::vector,$4) RETURNING id`, oldSet, box, vector, person).Scan(&oldFace); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding) VALUES($1,0,0,2,'new',100,100,$2,0.9,true,$3::vector) RETURNING id`, newSet, box, vector).Scan(&newFace); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE people SET representative_id=$2 WHERE id=$1`, person, oldFace); err != nil {
		t.Fatal(err)
	}
	if err := vision.CorrectFace(ctx, dbc, pgtype.UUID{Bytes: newFace, Valid: true}, pgtype.UUID{Bytes: person, Valid: true}, false); err != nil {
		t.Fatal(err)
	}
	var got uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `SELECT representative_id FROM people WHERE id=$1`, person).Scan(&got); err != nil || got != newFace {
		t.Fatalf("representative after old index retirement = %s, err=%v; want %s", got, err, newFace)
	}
	var corrections int
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM face_corrections WHERE video_id=$1 AND person_id=$2 AND dismissed=false`, videoID, person).Scan(&corrections); err != nil || corrections != 1 {
		t.Fatalf("saved correction count=%d err=%v; want one restored assignment", corrections, err)
	}
}

func TestFaceGroupingMatchesAnyAssignedObservationIncludingNamedManualPeople(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	videoID, _ := faceTestVideo(t, dbc)
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES('group-face-test','buffalo_l','r1','recipe',512,'license')`); err != nil {
		t.Fatal(err)
	}
	var setID uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active) VALUES($1,'group-face-test','asset',5,0,10,'succeeded',true) RETURNING id`, videoID).Scan(&setID); err != nil {
		t.Fatal(err)
	}
	var automaticPerson, namedPerson uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO people(name) VALUES('') RETURNING id`).Scan(&automaticPerson); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO people(name) VALUES('Manually named') RETURNING id`).Scan(&namedPerson); err != nil {
		t.Fatal(err)
	}
	box := `{"x1":10,"y1":10,"x2":30,"y2":30}`
	axisX := testFaceVector(1, 0)
	axisY := testFaceVector(0, 1)
	var representative, supporting, namedFace uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment) VALUES($1,0,0,1,'rep',100,100,$2,0.9,true,$3::vector,$4,'automatic') RETURNING id`, setID, box, axisX, automaticPerson).Scan(&representative); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment) VALUES($1,1,0,2,'support',100,100,$2,0.8,true,$3::vector,$4,'automatic') RETURNING id`, setID, box, axisY, automaticPerson).Scan(&supporting); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE people SET representative_id=$2 WHERE id=$1`, automaticPerson, representative); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment) VALUES($1,2,0,3,'named',100,100,$2,0.9,true,$3::vector,$4,'manual') RETURNING id`, setID, box, axisY, namedPerson).Scan(&namedFace); err != nil {
		t.Fatal(err)
	}
	rows, err := dbc.Queries(ctx).FacePersonCandidates(ctx, &db.FacePersonCandidatesParams{ModelID: "group-face-test", TenantID: pgtype.UUID{Bytes: uuid.Nil, Valid: true}, Embedding: axisY, MatchLimit: 32})
	if err != nil {
		t.Fatal(err)
	}
	got := map[uuid.UUID]bool{}
	for _, row := range rows {
		got[row.PersonID.Bytes] = true
	}
	if len(got) != 2 || !got[automaticPerson] || !got[namedPerson] {
		t.Fatalf("candidate groups = %#v; want both the unnamed machine group and manually named identity supported by matching observations", rows)
	}
	personSuggestions, err := dbc.Queries(ctx).SimilarPeopleForPerson(ctx, &db.SimilarPeopleForPersonParams{PersonID: pgtype.UUID{Bytes: automaticPerson, Valid: true}, TenantID: pgtype.UUID{Bytes: uuid.Nil, Valid: true}, ModelID: "group-face-test"})
	if err != nil {
		t.Fatal(err)
	}
	if len(personSuggestions) != 1 || personSuggestions[0].PersonID.Bytes != namedPerson || personSuggestions[0].Distance != 0 {
		t.Fatalf("source-person similarities=%#v; want named candidate matched through the source person's non-representative face", personSuggestions)
	}
}

func TestFaceGroupingSupportExcludesAlreadyAssignedObservations(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	videoID, _ := faceTestVideo(t, dbc)
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES('group-support-test','buffalo_l','r1','recipe',512,'license')`); err != nil {
		t.Fatal(err)
	}
	var setID uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active) VALUES($1,'group-support-test','asset',5,0,10,'succeeded',true) RETURNING id`, videoID).Scan(&setID); err != nil {
		t.Fatal(err)
	}
	var person uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO people(name) VALUES('') RETURNING id`).Scan(&person); err != nil {
		t.Fatal(err)
	}
	box := `{"x1":10,"y1":10,"x2":30,"y2":30}`
	vector := testFaceVector(1, 0)
	for i := 0; i < 4; i++ {
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment) VALUES($1,$2,0,$3,'assigned',100,100,$4,0.8,true,$5::vector,$6,'automatic')`, setID, i, float64(i*30), box, vector, person); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding) VALUES($1,4,0,150,'unassigned',100,100,$2,0.8,true,$3::vector)`, setID, box, vector); err != nil {
		t.Fatal(err)
	}
	count, err := dbc.Queries(ctx).FaceSupportCount(ctx, &db.FaceSupportCountParams{ModelID: "group-support-test", TenantID: pgtype.UUID{Bytes: uuid.Nil, Valid: true}, Embedding: vector, MatchLimit: 32})
	if err != nil {
		t.Fatal(err)
	}
	if count == nil || count.Support != 1 || (count.Saturated != nil && *count.Saturated) {
		t.Fatalf("support count=%#v; want only the one unassigned observation, not already assigned group members", count)
	}
}

func testFaceVector(x, y int) string {
	values := make([]string, 512)
	for i := range values {
		values[i] = "0"
	}
	values[0] = strconv.Itoa(x)
	values[1] = strconv.Itoa(y)
	return "[" + strings.Join(values, ",") + "]"
}

func repeatZeros(n int) string {
	result := "0"
	for i := 1; i < n; i++ {
		result += ",0"
	}
	return result
}
