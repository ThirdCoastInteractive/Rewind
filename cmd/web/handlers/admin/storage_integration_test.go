//go:build integration

package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAdminStoragePageRendersSortedChannels(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	large, small := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	for _, channel := range []struct {
		id   uuid.UUID
		name string
	}{{large, "storage-sort-large-" + large.String()}, {small, "storage-sort-small-" + small.String()}} {
		if _, err := pool.Exec(ctx, "INSERT INTO channels(id,platform,identity_key,uploader) VALUES($1,'fixture',$2,$3)", channel.id, channel.id.String(), channel.name); err != nil {
			t.Fatal(err)
		}
	}
	for _, video := range []struct {
		channel uuid.UUID
		size    int64
		title   string
	}{{large, 8_000_000_000_000_000_000, "byte-order-first"}, {small, 7_000_000_000_000_000_000, "byte-order-second"}} {
		id := uuid.New()
		if _, err := pool.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,channel_row_id,file_size) VALUES($1,$2,$3,$4,$5,$6)", id, "https://example.invalid/"+id.String(), user, video.title, video.channel, video.size); err != nil {
			t.Fatal(err)
		}
	}

	sm := auth.NewSessionManager("storage-admin-integration-secret")
	request := httptest.NewRequest(http.MethodGet, "/admin/storage?inventory=1", nil)
	request.Header.Set("Datastar-Request", "true")
	login := httptest.NewRecorder()
	if err := sm.SaveSession(login, request, user.String(), "fixture", auth.AccessAdmin); err != nil {
		t.Fatal(err)
	}
	request.AddCookie(login.Result().Cookies()[0])
	recorder := httptest.NewRecorder()
	c := echo.New().NewContext(request, recorder)
	if err := HandleAdminStoragePage(sm, dbc)(c); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	if !strings.Contains(body, `id="storage-table"`) || !strings.Contains(body, `id="storage-inventory"`) {
		t.Fatalf("storage page is missing required regions: %s", body)
	}
	firstAt, secondAt := strings.Index(body, "byte-order-first"), strings.Index(body, "byte-order-second")
	if firstAt < 0 || secondAt < 0 || firstAt >= secondAt {
		t.Fatalf("largest source was not first: first=%d second=%d", firstAt, secondAt)
	}
}
