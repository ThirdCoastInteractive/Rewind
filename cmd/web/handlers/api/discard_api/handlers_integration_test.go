package discard_api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestClipDiscardLifecyclePatchesHTMLAndRestrictsRestore(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_DSN")
	if dsn == "" {
		t.Skip("TEST_DATABASE_DSN is not set")
	}
	parsed, err := url.Parse(dsn)
	if err != nil || (parsed.Host != "localhost:15439" && parsed.Host != "127.0.0.1:15439") {
		t.Fatalf("refusing non-scratch TEST_DATABASE_DSN host %q", parsed.Host)
	}
	ctx := context.Background()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: &pgtype.TextCodec{}})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatalf("migrate scratch database: %v", err)
	}

	ownerID, otherID, videoID, clipID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	ownerName, otherName := "discard-human-"+ownerID.String(), "discard-other-"+otherID.String()
	for _, fixture := range []struct {
		id   uuid.UUID
		name string
	}{{ownerID, ownerName}, {otherID, otherName}} {
		if _, err := pool.Exec(ctx, `INSERT INTO users (id,user_name,password,email) VALUES ($1,$2,''::hashed_password,$3)`, fixture.id, fixture.name, fixture.name+"@example.invalid"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO videos (id,src,archived_by,title,duration_seconds,probe_data) VALUES ($1,$2,$3,$4,30,$5::jsonb)`, videoID, "discard-integration://"+videoID.String(), ownerID, "Discard fixture", `{"streams":[{"codec_type":"video","width":1920,"height":1080}],"format":{"duration":"30"}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO clips (id,video_id,start_ts,end_ts,duration,created_by,title) VALUES ($1,$2,1,5,4,$3,'discard clip')`, clipID, videoID, ownerID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM discards WHERE source_video_id=$1`, videoID)
		_, _ = pool.Exec(ctx, `DELETE FROM clips WHERE id=$1`, clipID)
		_, _ = pool.Exec(ctx, `DELETE FROM videos WHERE id=$1`, videoID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=ANY($1::uuid[])`, []uuid.UUID{ownerID, otherID})
	})

	previousPlugins := plugin.Current()
	plugin.Reset()
	t.Cleanup(func() { plugin.Reset(); plugin.Use(previousPlugins) })
	sm := auth.NewSessionManager("discard-handler-integration-secret")
	ownerCookie := issueCookie(t, sm, ownerID, ownerName)
	otherCookie := issueCookie(t, sm, otherID, otherName)
	e := echo.New()
	Register(e.Group("/api"), sm, dbc)
	send := func(cookie *http.Cookie, values url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/discards", strings.NewReader(values.Encode()))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
		req.Header.Set(echo.HeaderAccept, "text/event-stream")
		req.Header.Set("Referer", "http://localhost/videos/"+videoID.String()+"/cut")
		req.AddCookie(cookie)
		response := httptest.NewRecorder()
		e.ServeHTTP(response, req)
		return response
	}
	base := url.Values{"item_type": {"clip"}, "item_identity": {clipID.String()}, "reason": {""}}
	missingReason := send(ownerCookie, base)
	if missingReason.Code != http.StatusBadRequest || !strings.Contains(missingReason.Body.String(), "reason is required") {
		t.Fatalf("empty reason status=%d body=%s", missingReason.Code, missingReason.Body.String())
	}
	base.Set("reason", "bad framing")
	created := send(ownerCookie, base)
	if created.Code != http.StatusOK || !strings.Contains(created.Body.String(), "Discarded: bad framing") || !strings.Contains(created.Body.String(), ownerName) || !strings.Contains(created.Body.String(), `data-clip-id="`+clipID.String()+`"`) || !strings.Contains(created.Body.String(), "/api/clips/"+clipID.String()) {
		t.Fatalf("create did not patch the greyed clip row: status=%d body=%s", created.Code, created.Body.String())
	}
	var discardID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM discards WHERE owner_id=$1 AND item_identity=$2 AND restored_at IS NULL`, ownerID.String(), clipID.String()).Scan(&discardID); err != nil {
		t.Fatal(err)
	}

	postRestore := func(cookie *http.Cookie) *httptest.ResponseRecorder {
		form := url.Values{"owner_id": {ownerID.String()}}
		req := httptest.NewRequest(http.MethodPost, "/api/discards/"+discardID.String()+"/restore", strings.NewReader(form.Encode()))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
		req.Header.Set(echo.HeaderAccept, "text/event-stream")
		req.Header.Set("Referer", "http://localhost/videos/"+videoID.String()+"/cut")
		req.AddCookie(cookie)
		response := httptest.NewRecorder()
		e.ServeHTTP(response, req)
		return response
	}
	denied := postRestore(otherCookie)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("non-owner restore status=%d body=%s", denied.Code, denied.Body.String())
	}
	restored := postRestore(ownerCookie)
	if restored.Code != http.StatusOK || strings.Contains(restored.Body.String(), "opacity-40 grayscale") {
		t.Fatalf("human restore did not clear the grey row: status=%d body=%s", restored.Code, restored.Body.String())
	}
}

func issueCookie(t *testing.T, sm *auth.SessionManager, id uuid.UUID, name string) *http.Cookie {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if err := sm.SaveSession(w, req, id.String(), name, auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	cookies := w.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("session cookie was not issued")
	}
	return cookies[0]
}
