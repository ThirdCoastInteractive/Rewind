package job_api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type fakeMLQueue struct {
	job          *db.MlJob
	video        *db.Video
	videoErr     error
	retryRows    int64
	priorityRows int64
	releaseRows  int64
	priority     *db.SetMLJobPriorityParams
	release      *db.ReleaseParkedMLJobsParams
	gets         int
}

func (f *fakeMLQueue) RetryMLJob(context.Context, pgtype.UUID) (int64, error) {
	if f.retryRows > 0 && f.job != nil {
		f.job.Status = "queued"
		f.job.FailureCount = 0
		f.job.LastError = ""
	}
	return f.retryRows, nil
}

func (f *fakeMLQueue) SetMLJobPriority(_ context.Context, arg *db.SetMLJobPriorityParams) (int64, error) {
	f.priority = arg
	if f.priorityRows > 0 && f.job != nil && arg != nil {
		f.job.Priority = arg.Priority
	}
	return f.priorityRows, nil
}

func (f *fakeMLQueue) ReleaseParkedMLJobs(_ context.Context, arg *db.ReleaseParkedMLJobsParams) (int64, error) {
	f.release = arg
	return f.releaseRows, nil
}

func (f *fakeMLQueue) GetMLJobCard(context.Context, pgtype.UUID) (*db.GetMLJobCardRow, error) {
	f.gets++
	if f.job == nil || f.videoErr != nil {
		return nil, f.videoErr
	}
	row := &db.GetMLJobCardRow{ID: f.job.ID, VideoID: f.job.VideoID, Status: f.job.Status, Priority: f.job.Priority, Kind: f.job.Kind, AllowedActions: []string{"pause", "cancel", "priority"}}
	if f.video != nil {
		row.VideoTitle = f.video.Title
	}
	return row, nil
}

func mustMLUUID(t *testing.T, raw string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(raw); err != nil {
		t.Fatal(err)
	}
	return id
}

func postML(t *testing.T, sm *auth.SessionManager, handler echo.HandlerFunc, target, body string, signedIn bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	rec := httptest.NewRecorder()
	if signedIn {
		if err := sm.SaveSession(rec, req, "11111111-1111-1111-1111-111111111111", "tester", auth.AccessUser); err != nil {
			t.Fatal(err)
		}
	}
	out := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	for _, cookie := range rec.Result().Cookies() {
		out.AddCookie(cookie)
	}
	got := httptest.NewRecorder()
	e := echo.New()
	c := e.NewContext(out, got)
	c.SetParamNames("id")
	c.SetParamValues("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	if err := handler(c); err != nil {
		e.HTTPErrorHandler(err, c)
	}
	return got
}

func TestJobsProcessingListOffersRetryPriorityAndRelease(t *testing.T) {
	failedID := mustMLUUID(t, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	queuedID := mustMLUUID(t, "cccccccc-cccc-cccc-cccc-cccccccccccc")
	doneID := mustMLUUID(t, "dddddddd-dddd-dddd-dddd-dddddddddddd")
	jobs := []*db.ListRecentMLJobsRow{
		{ID: failedID, AllowedActions: []string{"retry"}, Kind: "audio_events", Status: "failed", Priority: 40, VideoTitle: "Failed episode"},
		{ID: queuedID, AllowedActions: []string{"priority", "pause", "cancel"}, Kind: "transcribe", Status: "queued", Priority: 80, VideoTitle: "Caption job"},
		{ID: doneID, Kind: "clip_judgment", Status: "succeeded", Priority: 30, VideoTitle: "Finished episode"},
	}
	var out bytes.Buffer
	if err := templates.MLJobsList(jobs, nil, "", true, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`id="ml-release-parked"`,
		"@post(&#39;/api/jobs/ml/release-parked&#39;, {filterSignals: {include: /^$/}})",
		`id="ml-job-retry-` + failedID.String() + `"`,
		"@post(&#39;/api/jobs/ml/" + failedID.String() + "/retry&#39;, {filterSignals: {include: /^$/}})",
		`id="ml-job-priority-` + queuedID.String() + `"`,
		"@post(&#39;/api/jobs/ml/" + queuedID.String() + "/priority&#39;, {filterSignals: {include: /^$/}, payload: {priority: Number(el.value)}})",
		`value="80"`,
		"Lower runs first",
		`id="ml-sweep-control"`,
		`Sweep: On`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, "ml-job-priority-"+failedID.String()) || strings.Contains(html, "ml-job-retry-"+doneID.String()) || strings.Contains(html, "ml-job-priority-"+doneID.String()) {
		t.Fatal("retry or priority showed on a row the server will not change")
	}
	start := strings.Index(html, `id="ml-release-parked"`)
	if start < 0 {
		t.Fatal("release button missing")
	}
	end := strings.Index(html[start:], "</button>")
	if end < 0 || strings.Contains(html[start:start+end], "confirm(") {
		t.Fatal("release parked asks for confirmation")
	}
}

func TestRegisterMLQueueActions(t *testing.T) {
	e := echo.New()
	RegisterMLQueueActions(e.Group("/api"), auth.NewSessionManager("ml-queue-card-test-secret"), nil)
	found := map[string]bool{}
	for _, route := range e.Routes() {
		found[route.Method+" "+route.Path] = true
	}
	for _, want := range []string{
		"POST /api/jobs/ml/release-parked",
		"POST /api/jobs/ml/:id/retry",
		"POST /api/jobs/ml/:id/priority",
	} {
		if !found[want] {
			t.Errorf("missing %s in %v", want, found)
		}
	}
}

func TestMLJobRetryCardMorphsTheRow(t *testing.T) {
	sm := auth.NewSessionManager("ml-queue-card-test-secret")
	id := mustMLUUID(t, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	videoID := mustMLUUID(t, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	store := &fakeMLQueue{
		job:       &db.MlJob{ID: id, VideoID: videoID, Kind: "audio_events", Status: "failed", Priority: 40},
		video:     &db.Video{ID: videoID, Title: "Open video"},
		retryRows: 1,
	}
	notified := 0
	restore := swapJobsNotify(t, func() { notified++ })
	defer restore()
	rec := postML(t, sm, handleMLJobRetryCard(sm, func(context.Context) mlQueueStore { return store }), "/api/jobs/ml/"+id.String()+"/retry", "", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"event: datastar-patch-elements",
		"selector #ml-job-" + id.String(),
		`id="ml-job-` + id.String() + `"`,
		"Open video",
		"waiting",
		`id="ml-job-priority-` + id.String() + `"`,
		`value="40"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "ml-job-retry-") {
		t.Fatal("queued card still offered retry")
	}
	if strings.Contains(body, `"status":"queued"`) {
		t.Fatal("retry returned JSON instead of a card")
	}
	if notified != 1 || store.gets != 1 {
		t.Fatalf("notified %d gets %d", notified, store.gets)
	}
}

func TestMLJobRetryConflictDoesNotMorph(t *testing.T) {
	sm := auth.NewSessionManager("ml-queue-card-test-secret")
	store := &fakeMLQueue{retryRows: 0}
	rec := postML(t, sm, handleMLJobRetryCard(sm, func(context.Context) mlQueueStore { return store }), "/api/jobs/ml/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/retry", "", true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d", rec.Code)
	}
	if store.gets != 0 {
		t.Fatal("conflict loaded a card")
	}
	if strings.Contains(rec.Body.String(), "datastar-patch-elements") {
		t.Fatal("conflict morphed a card")
	}
}

func TestMLJobPriorityCardMorphsTheRow(t *testing.T) {
	sm := auth.NewSessionManager("ml-queue-card-test-secret")
	id := mustMLUUID(t, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	videoID := mustMLUUID(t, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	store := &fakeMLQueue{
		job:          &db.MlJob{ID: id, VideoID: videoID, Kind: "transcribe", Status: "queued", Priority: 200},
		video:        &db.Video{ID: videoID, Title: "Sweep video"},
		priorityRows: 1,
	}
	rec := postML(t, sm, handleMLJobPriorityCard(sm, func(context.Context) mlQueueStore { return store }), "/api/jobs/ml/"+id.String()+"/priority", `{"priority":12}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if store.priority == nil || store.priority.Priority != 12 || store.priority.ID != id {
		t.Fatalf("priority params %+v", store.priority)
	}
	body := rec.Body.String()
	for _, want := range []string{"event: datastar-patch-elements", "selector #ml-job-" + id.String(), `value="12"`, "Sweep video"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, `"priority":12`) && !strings.Contains(body, "datastar-patch-elements") {
		t.Fatal("priority returned JSON instead of a card")
	}
}

func TestMLJobPriorityRejectsOutOfRange(t *testing.T) {
	sm := auth.NewSessionManager("ml-queue-card-test-secret")
	store := &fakeMLQueue{priorityRows: 1, job: &db.MlJob{Status: "queued"}}
	handler := handleMLJobPriorityCard(sm, func(context.Context) mlQueueStore { return store })
	for _, body := range []string{`{"priority":0}`, `{"priority":1001}`, `{}`, ``} {
		rec := postML(t, sm, handler, "/api/jobs/ml/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/priority", body, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status %d", body, rec.Code)
		}
	}
	if store.priority != nil {
		t.Fatal("invalid priority was written")
	}
}

func TestReleaseParkedMovesClaimableSweepWithoutListingRows(t *testing.T) {
	sm := auth.NewSessionManager("ml-queue-card-test-secret")
	store := &fakeMLQueue{releaseRows: 4}
	notified := 0
	restore := swapJobsNotify(t, func() { notified++ })
	defer restore()
	rec := postML(t, sm, handleReleaseParkedMLJobs(sm, func(context.Context) mlQueueStore { return store }), "/api/jobs/ml/release-parked", "", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if store.release == nil || store.release.Priority != plugin.PriorityReleased {
		t.Fatalf("release %+v", store.release)
	}
	kind, _ := store.release.Kind.(string)
	if kind != "" {
		t.Fatalf("kind %q, want every kind", kind)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: datastar-patch-signals") || !strings.Contains(body, "Released 4 parked jobs into the active queue. Archive catchup stays off.") {
		t.Fatalf("notice missing: %s", body)
	}
	if strings.Contains(body, "datastar-patch-elements") || strings.Contains(body, "ml-job-") {
		t.Fatal("release dumped job rows")
	}
	if notified != 1 {
		t.Fatalf("notified %d", notified)
	}
}

func TestReleaseParkedZeroDoesNotNotify(t *testing.T) {
	sm := auth.NewSessionManager("ml-queue-card-test-secret")
	store := &fakeMLQueue{}
	notified := 0
	restore := swapJobsNotify(t, func() { notified++ })
	defer restore()
	rec := postML(t, sm, handleReleaseParkedMLJobs(sm, func(context.Context) mlQueueStore { return store }), "/api/jobs/ml/release-parked", "", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if notified != 0 {
		t.Fatal("empty release woke the jobs stream")
	}
	if !strings.Contains(rec.Body.String(), "Released 0 parked jobs") {
		t.Fatalf("body %s", rec.Body.String())
	}
}

func TestMLQueueActionsRequireSession(t *testing.T) {
	sm := auth.NewSessionManager("ml-queue-card-test-secret")
	store := &fakeMLQueue{retryRows: 1, priorityRows: 1, releaseRows: 1}
	open := func(context.Context) mlQueueStore { return store }
	for _, handler := range []echo.HandlerFunc{
		handleMLJobRetryCard(sm, open),
		handleMLJobPriorityCard(sm, open),
		handleReleaseParkedMLJobs(sm, open),
	} {
		rec := postML(t, sm, handler, "/api/jobs/ml/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/retry", `{"priority":10}`, false)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status %d", rec.Code)
		}
	}
	if store.priority != nil || store.release != nil || store.gets != 0 {
		t.Fatal("anonymous request wrote")
	}
}

func swapJobsNotify(t *testing.T, fn func()) func() {
	t.Helper()
	old := notifyJobsUI
	notifyJobsUI = fn
	return func() { notifyJobsUI = old }
}
