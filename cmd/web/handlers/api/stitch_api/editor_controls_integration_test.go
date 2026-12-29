package stitch_api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

// This is an opt-in end-to-end guard. It refuses to connect anywhere except the
// dedicated local scratch Postgres port used for integration tests.
func TestEditorCommandsPatchPreviewAndQueueFrozenExportRevision(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_DSN")
	if dsn == "" {
		t.Skip("TEST_DATABASE_DSN is not set")
	}
	parsed, err := url.Parse(dsn)
	if err != nil || (parsed.Hostname() != "localhost" && parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "::1") || parsed.Port() != "15439" || !strings.HasPrefix(strings.TrimPrefix(parsed.Path, "/"), "rewind_verify_") {
		t.Fatal("refusing TEST_DATABASE_DSN outside the loopback rewind_verify_ scratch database")
	}
	ctx := context.Background()
	poolConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	poolConfig.MaxConns = 2
	poolConfig.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: &pgtype.TextCodec{}})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	username := "editor-hypermedia-" + owner.String()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id,user_name,password,email) VALUES ($1,$2,''::hashed_password,$3)`, owner, username, username+"@example.invalid"); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, owner)
	videoID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := pool.Exec(ctx, `INSERT INTO videos (id, src, archived_by, title, duration_seconds, probe_data) VALUES ($1, $2, $3, $4, 5, $5::jsonb)`, videoID, "editor-integration://"+videoID.String(), owner, "Editor preview fixture", `{"streams":[{"codec_type":"video","width":1920,"height":1080}],"format":{"duration":"5.0"}}`); err != nil {
		t.Fatal(err)
	}
	segment := stitch.Segment{ID: "integration-segment", Type: "video", VideoID: videoID.String(), DurationUS: 5_000_000}
	created, err := stitch.NewStore(dbc).CreateTeaser(ctx, stitch.TeaserCreateInput{Owner: owner, OperationKey: uuid.NewString(), Title: "Editor test", Width: 1920, Height: 1080, Segments: []stitch.Segment{segment}, Actor: stitch.Actor{Kind: "user", ID: owner.String(), Name: username}})
	if err != nil {
		t.Fatal(err)
	}
	project := created.Snapshot.ID
	defer pool.Exec(ctx, `DELETE FROM stitch_projects WHERE id=$1`, project)
	settings := created.Snapshot.Document.Settings
	settings.Censor = &censor.Options{Enabled: false, Mode: "silence", Mask: "asterisks"}
	initialized, err := stitch.NewStore(dbc).Commit(ctx, owner, project, created.Snapshot.Revision, uuid.NewString(), stitch.Actor{Kind: "user", ID: owner.String(), Name: username}, "Disable censor for integration fixture", []stitch.Operation{{Type: "set_settings", Settings: &settings}})
	if err != nil {
		t.Fatal(err)
	}
	created.Snapshot = initialized.Snapshot
	var before int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&before); err != nil {
		t.Fatal(err)
	}
	sm := auth.NewSessionManager("editor-hypermedia-integration-secret")
	previousPlugins := plugin.Current()
	plugin.Use(plugin.Set{Authn: auth.NewLocalAuth(sm), Authz: builtin.LocalAuthz{}})
	t.Cleanup(func() {
		plugin.Reset()
		plugin.Use(previousPlugins)
	})
	sessionWriter := httptest.NewRecorder()
	sessionRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	if err := sm.SaveSession(sessionWriter, sessionRequest, owner.String(), username, auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	cookies := sessionWriter.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("session cookie was not issued")
	}
	e := echo.New()
	RegisterEditor(e.Group("/api"), sm, dbc)
	videoRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	videoRequest.AddCookie(cookies[0])
	videoContext := e.NewContext(videoRequest, httptest.NewRecorder())
	if _, err := common.RequireVideo(videoContext, dbc.Queries(ctx), videoID, plugin.ActionVideoRead); err != nil {
		t.Fatalf("integration fixture video is not usable by editor requests: %v", err)
	}
	form := url.Values{"expected_revision": {strconv.FormatInt(created.Snapshot.Revision, 10)}, "action": {"trim_segment"}, "target_id": {segment.ID}, "start_seconds": {"0.125001"}, "end_seconds": {"4.875001"}}
	req := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/"+project.String()+"/commands", strings.NewReader(form.Encode()))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	req.AddCookie(cookies[0])
	recorder := httptest.NewRecorder()
	e.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("command status %d: %s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "stitch-live-preview") || !strings.Contains(body, "stitch-segment-list") || !strings.Contains(body, `data-preview-unavailable="false"`) {
		t.Fatalf("expected HTML control and preview patches, got %s", body)
	}
	updated, err := stitch.NewStore(dbc).Get(ctx, owner, project)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != created.Snapshot.Revision+1 || updated.Document.Segments[0].SourceInUS != 125001 || updated.Document.Segments[0].DurationUS != 4_750_000 {
		t.Fatalf("scalar trim did not commit at expected revision: %#v", updated)
	}
	if !strings.Contains(body, `data-editor-revision-field value="`+strconv.FormatInt(updated.Revision, 10)+`"`) {
		t.Fatalf("local successful command did not advance form revision fields: %s", body)
	}
	if !strings.Contains(body, "selector [data-editor-revision-field]") {
		t.Fatalf("local successful command did not patch untouched form revision fields: %s", body)
	}
	remotePatch := httptest.NewRecorder()
	remoteContext := e.NewContext(httptest.NewRequest(http.MethodGet, "/api/stitch/projects/"+project.String()+"/events", nil), remotePatch)
	remoteContext.SetPath("/api/stitch/projects/:id/events")
	remoteContext.SetParamNames("id")
	remoteContext.SetParamValues(project.String())
	if err := editorPatch(remoteContext, sm, dbc, owner, project, updated); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(remotePatch.Body.String(), "selector [data-editor-revision-field]") || strings.Contains(remotePatch.Body.String(), `"expected_revision":`+strconv.FormatInt(updated.Revision, 10)) {
		t.Fatalf("remote update rebased existing form revisions: %s", remotePatch.Body.String())
	}
	var fixtureVideoCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM videos WHERE id=$1`, videoID).Scan(&fixtureVideoCount); err != nil || fixtureVideoCount != 1 {
		t.Fatalf("preview fixture video missing before caption update: count=%d err=%v", fixtureVideoCount, err)
	}
	staleForm := url.Values{"expected_revision": {strconv.FormatInt(created.Snapshot.Revision, 10)}, "action": {"set_title"}, "title": {"stale draft"}}
	staleRequest := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/"+project.String()+"/commands", strings.NewReader(staleForm.Encode()))
	staleRequest.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	staleRequest.AddCookie(cookies[0])
	staleResponse := httptest.NewRecorder()
	e.ServeHTTP(staleResponse, staleRequest)
	if staleResponse.Code != http.StatusOK || !strings.Contains(staleResponse.Body.String(), "Revision conflict") || strings.Contains(staleResponse.Body.String(), `"expected_revision":`+strconv.FormatInt(updated.Revision, 10)) {
		t.Fatalf("remote stale draft was not preserved as a revision conflict: status=%d body=%s", staleResponse.Code, staleResponse.Body.String())
	}
	captionForm := url.Values{"expected_revision": {strconv.FormatInt(updated.Revision, 10)}, "action": {"add_caption"}, "target_id": {segment.ID}, "caption_start_us": {"250000"}, "caption_end_us": {"750000"}, "text": {"live caption"}}
	captionReq := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/"+project.String()+"/commands", strings.NewReader(captionForm.Encode()))
	captionReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	captionReq.AddCookie(cookies[0])
	captionResponse := httptest.NewRecorder()
	e.ServeHTTP(captionResponse, captionReq)
	if captionResponse.Code != http.StatusOK {
		t.Fatalf("caption command status %d: %s", captionResponse.Code, captionResponse.Body.String())
	}
	if !strings.Contains(captionResponse.Body.String(), "stitch-live-preview") || !strings.Contains(captionResponse.Body.String(), "stitch-caption-list") {
		t.Fatalf("caption change did not patch server HTML preview and caption controls: %s", captionResponse.Body.String())
	}
	updated, err = stitch.NewStore(dbc).Get(ctx, owner, project)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != created.Snapshot.Revision+2 || len(updated.Document.Captions) != 1 || updated.Document.Captions[0].Text != "live caption" {
		t.Fatalf("caption command did not commit at expected revision: %#v", updated)
	}
	badExport := url.Values{
		"expected_revision":  {strconv.FormatInt(updated.Revision, 10)},
		"operation_key":      {"not-a-uuid"},
		"operation_revision": {strconv.FormatInt(updated.Revision, 10)},
		"format":             {"mp4"},
		"quality":            {"high"},
		"caption_mode":       {"burn"},
	}
	exportRequest := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/"+project.String()+"/exports/html", strings.NewReader(badExport.Encode()))
	exportRequest.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	exportRequest.AddCookie(cookies[0])
	exportResponse := httptest.NewRecorder()
	e.ServeHTTP(exportResponse, exportRequest)
	if exportResponse.Code != http.StatusOK {
		t.Fatalf("invalid export response status %d: %s", exportResponse.Code, exportResponse.Body.String())
	}
	exportBody := exportResponse.Body.String()
	if !strings.Contains(exportBody, "invalid export operation key") || !strings.Contains(exportBody, "selector #stitch-export-operation-token") {
		t.Fatalf("definite export rejection did not include an actionable error and fresh token patch: %s", exportBody)
	}
	keyMarker := `data-export-operation-key value="`
	keyStart := strings.Index(exportBody, keyMarker)
	if keyStart < 0 {
		t.Fatalf("fresh export operation key missing from response: %s", exportBody)
	}
	keyStart += len(keyMarker)
	keyEnd := strings.Index(exportBody[keyStart:], `"`)
	if keyEnd < 0 {
		t.Fatalf("fresh export operation key was not closed: %s", exportBody)
	}
	if _, err := uuid.Parse(exportBody[keyStart : keyStart+keyEnd]); err != nil {
		t.Fatalf("renewed export operation key is invalid: %s", exportBody[keyStart:keyStart+keyEnd])
	}
	if !strings.Contains(exportBody, `data-export-operation-revision value="`+strconv.FormatInt(updated.Revision, 10)+`"`) {
		t.Fatalf("renewed export token did not use current project revision %d: %s", updated.Revision, exportBody)
	}
	var after int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("editor trim queued render job: before=%d after=%d", before, after)
	}

	operationKey := uuid.NewString()
	queueExport := func(key string, revision int64) *httptest.ResponseRecorder {
		t.Helper()
		form := url.Values{
			"expected_revision":  {strconv.FormatInt(revision, 10)},
			"operation_revision": {strconv.FormatInt(revision, 10)},
			"operation_key":      {key},
			"format":             {"mp4"},
			"quality":            {"high"},
			"caption_mode":       {"burn"},
			"scope":              {"all"},
		}
		request := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/"+project.String()+"/exports/html", strings.NewReader(form.Encode()))
		request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
		request.AddCookie(cookies[0])
		response := httptest.NewRecorder()
		e.ServeHTTP(response, request)
		return response
	}
	firstQueue := queueExport(operationKey, updated.Revision)
	if firstQueue.Code != http.StatusOK {
		t.Fatalf("successful export queue status %d: %s", firstQueue.Code, firstQueue.Body.String())
	}
	var queuedID pgtype.UUID
	var queuedStatus string
	var queuedRevision int64
	var frozenJSON []byte
	if err := pool.QueryRow(ctx, `SELECT id,status::text,project_revision,document_snapshot FROM stitch_jobs WHERE project_id=$1 AND export_operation_key=$2`, project, operationKey).Scan(&queuedID, &queuedStatus, &queuedRevision, &frozenJSON); err != nil {
		t.Fatalf("read queued export row: %v", err)
	}
	if queuedStatus != "queued" || queuedRevision != updated.Revision {
		t.Fatalf("queued export state: status=%q revision=%d want=%d", queuedStatus, queuedRevision, updated.Revision)
	}
	var frozen stitch.RenderSnapshot
	if err := json.Unmarshal(frozenJSON, &frozen); err != nil {
		t.Fatalf("decode queued snapshot: %v", err)
	}
	if frozen.Document.Title != updated.Document.Title || len(frozen.Document.Captions) != 1 || frozen.Document.Captions[0].Text != "live caption" {
		t.Fatalf("queued export did not freeze saved revision %d: title=%q captions=%+v", updated.Revision, frozen.Document.Title, frozen.Document.Captions)
	}
	if !strings.Contains(firstQueue.Body.String(), "Export queued: "+queuedID.String()) {
		t.Fatalf("HTTP response did not identify queued job %s: %s", queuedID, firstQueue.Body.String())
	}

	retryQueue := queueExport(operationKey, updated.Revision)
	if retryQueue.Code != http.StatusOK || !strings.Contains(retryQueue.Body.String(), "Export queued: "+queuedID.String()) {
		t.Fatalf("same export operation retry changed the queued job: status=%d body=%s", retryQueue.Code, retryQueue.Body.String())
	}
	var jobCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&jobCount); err != nil || jobCount != int(before)+1 {
		t.Fatalf("export retry created an extra job: before=%d after=%d err=%v", before, jobCount, err)
	}
	var retrySnapshot []byte
	if err := pool.QueryRow(ctx, `SELECT document_snapshot FROM stitch_jobs WHERE id=$1`, queuedID).Scan(&retrySnapshot); err != nil || string(retrySnapshot) != string(frozenJSON) {
		t.Fatalf("export retry changed frozen snapshot: err=%v", err)
	}

	laterEdit, err := stitch.NewStore(dbc).Commit(ctx, owner, project, updated.Revision, uuid.NewString(), stitch.Actor{Kind: "user", ID: owner.String(), Name: username}, "Edit after export queue", []stitch.Operation{{Type: "set_title", Title: "Changed after queue"}})
	if err != nil {
		t.Fatal(err)
	}
	if laterEdit.Snapshot.Document.Title != "Changed after queue" {
		t.Fatalf("later edit did not update project: %+v", laterEdit.Snapshot.Document)
	}
	var stableSnapshot []byte
	if err := pool.QueryRow(ctx, `SELECT document_snapshot FROM stitch_jobs WHERE id=$1`, queuedID).Scan(&stableSnapshot); err != nil {
		t.Fatal(err)
	}
	if string(stableSnapshot) != string(frozenJSON) {
		t.Fatal("later project edit changed the queued export snapshot")
	}
	postEditRetry := queueExport(operationKey, updated.Revision)
	if postEditRetry.Code != http.StatusOK || !strings.Contains(postEditRetry.Body.String(), "Export queued: "+queuedID.String()) {
		t.Fatalf("retry after later project edit changed queued job: status=%d body=%s", postEditRetry.Code, postEditRetry.Body.String())
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&jobCount); err != nil || jobCount != int(before)+1 {
		t.Fatalf("post-edit retry created an extra job: before=%d after=%d err=%v", before, jobCount, err)
	}

	store := stitch.NewStore(dbc)
	actor := stitch.Actor{Kind: "user", ID: owner.String(), Name: username}
	undone, err := store.Undo(ctx, owner, project, laterEdit.Snapshot.Revision, uuid.NewString(), actor, "Undo title edit")
	if err != nil {
		t.Fatal(err)
	}
	assertLibraryTitle := func(want string, snapshot stitch.Snapshot) {
		t.Helper()
		var title string
		if err := pool.QueryRow(ctx, `SELECT title FROM stitch_projects WHERE id=$1`, project).Scan(&title); err != nil {
			t.Fatal(err)
		}
		if title != want || title != snapshot.Document.Title {
			t.Fatalf("library title %q and document title %q, want %q", title, snapshot.Document.Title, want)
		}
	}
	assertLibraryTitle(updated.Document.Title, undone.Snapshot)
	redone, err := store.Redo(ctx, owner, project, undone.Snapshot.Revision, uuid.NewString(), actor, "Redo title edit")
	if err != nil {
		t.Fatal(err)
	}
	assertLibraryTitle(laterEdit.Snapshot.Document.Title, redone.Snapshot)
}
