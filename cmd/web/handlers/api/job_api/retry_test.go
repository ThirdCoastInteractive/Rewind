package job_api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/db"
)

type fakeRetryStore struct {
	job           *db.DownloadJob
	retried       bool
	params        *db.RetryDownloadJobIfStatusParams
	statusChanged bool
}

func (f *fakeRetryStore) GetDownloadJobByID(context.Context, pgtype.UUID) (*db.DownloadJob, error) {
	return f.job, nil
}

func (f *fakeRetryStore) RetryDownloadJobIfStatus(_ context.Context, params *db.RetryDownloadJobIfStatusParams) (int64, error) {
	f.params = params
	if f.statusChanged {
		return 0, nil
	}
	f.retried = true
	return 1, nil
}

func retryRequest(t *testing.T, sm *auth.SessionManager, target string, body string, contentType string) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set(echo.HeaderContentType, contentType)
	}
	rec := httptest.NewRecorder()
	if err := sm.SaveSession(rec, req, "11111111-1111-1111-1111-111111111111", "tester", auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	out := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	if contentType != "" {
		out.Header.Set(echo.HeaderContentType, contentType)
	}
	for _, cookie := range rec.Result().Cookies() {
		out.AddCookie(cookie)
	}
	return out, httptest.NewRecorder()
}

func callRetry(t *testing.T, store *fakeRetryStore, target, body, contentType string) error {
	t.Helper()
	sm := auth.NewSessionManager("retry-force-test-secret")
	req, rec := retryRequest(t, sm, target, body, contentType)
	e := echo.New()
	c := e.NewContext(req, rec)
	c.SetParamNames("id")
	c.SetParamValues("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	return handleRetry(sm, nil, func(context.Context) downloadJobRetrier { return store })(c)
}

func TestRetrySucceededWithoutForceReturns409(t *testing.T) {
	store := &fakeRetryStore{job: &db.DownloadJob{Status: db.JobStatusSucceeded, Kind: "video"}}
	err := callRetry(t, store, "/api/jobs/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/retry", "", "")
	httpErr, ok := err.(*echo.HTTPError)
	if !ok || httpErr.Code != http.StatusConflict {
		t.Fatalf("succeeded retry without force = %v, want 409", err)
	}
	if store.retried {
		t.Fatal("succeeded job was re-queued without force=true")
	}
}

func TestRetrySucceededWithForceReruns(t *testing.T) {
	store := &fakeRetryStore{job: &db.DownloadJob{Status: db.JobStatusSucceeded, Kind: "video"}}
	err := callRetry(t, store, "/api/jobs/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/retry?force=true", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !store.retried {
		t.Fatal("force=true did not re-run the succeeded job")
	}
}

func TestRetryFailedWithoutForceReruns(t *testing.T) {
	store := &fakeRetryStore{job: &db.DownloadJob{Status: db.JobStatusFailed, Kind: "video"}}
	err := callRetry(t, store, "/api/jobs/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/retry", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !store.retried {
		t.Fatal("failed job was not retried")
	}
}

func TestRetrySucceededJSONForceReruns(t *testing.T) {
	store := &fakeRetryStore{job: &db.DownloadJob{Status: db.JobStatusSucceeded, Kind: "video"}}
	err := callRetry(t, store, "/api/jobs/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/retry", `{"force":true}`, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if !store.retried {
		t.Fatal("JSON force=true did not re-run the succeeded job")
	}
}

func TestRetryChecksPreviousStatus(t *testing.T) {
	const id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	store := &fakeRetryStore{job: &db.DownloadJob{Kind: "video", Status: db.JobStatusSucceeded}, statusChanged: true}
	err := callRetry(t, store, "/api/jobs/"+id+"/retry?force=true", "", "")
	if e, ok := err.(*echo.HTTPError); !ok || e.Code != http.StatusConflict {
		t.Fatalf("stale retry = %v, want conflict", err)
	}
	if store.params == nil || store.params.ID.String() != id || store.params.Status != db.JobStatusSucceeded {
		t.Fatalf("wrong retry condition: %+v", store.params)
	}
}

func TestRetryRefusesNonDownloadOrActiveJobEvenWithForce(t *testing.T) {
	for _, job := range []*db.DownloadJob{
		{Kind: "video", Status: db.JobStatusCancelled},
		{Kind: "video", Status: db.JobStatusQueued},
		{Kind: "video", Status: db.JobStatusProcessing},
		{Kind: "assets", Status: db.JobStatusFailed},
		{Kind: "video", Status: db.JobStatusSucceeded, Refresh: true, VideoID: db.OSSTenant()},
	} {
		store := &fakeRetryStore{job: job}
		err := callRetry(t, store, "/api/jobs/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/retry?force=true", "", "")
		if e, ok := err.(*echo.HTTPError); !ok || e.Code != http.StatusConflict || store.params != nil {
			t.Errorf("retry %s %s = %v, params=%+v", job.Kind, job.Status, err, store.params)
		}
	}
}
