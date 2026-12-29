//go:build integration

package content

import (
	"context"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/db"
)

func batchMergeHandlerDB(t *testing.T) *db.DatabaseConnection {
	t.Helper()
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig("postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	schema := "batch_handler_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	admin, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	admin.Close()
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	dbc := &db.DatabaseConnection{Pool: pool}
	goose.SetTableName(schema + ".goose_db_version")
	if err := dbc.Migrate(ctx); err != nil {
		goose.SetTableName("goose_db_version")
		pool.Close()
		t.Fatal(err)
	}
	goose.SetTableName("goose_db_version")
	t.Cleanup(func() {
		pool.Close()
		a, e := pgxpool.NewWithConfig(context.Background(), cfg)
		if e == nil {
			_, _ = a.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
			a.Close()
		}
	})
	return dbc
}

func TestPeopleBatchMergePreviewHandlerAcceptsRoleCards(t *testing.T) {
	dbc := batchMergeHandlerDB(t)
	ctx := context.Background()
	keeper, source := uuid.New(), uuid.New()
	for _, p := range []struct {
		id   uuid.UUID
		name string
	}{{keeper, "Handler keeper"}, {source, "Handler source"}} {
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO people(id,name) VALUES($1,$2)`, p.id, p.name); err != nil {
			t.Fatal(err)
		}
	}
	sm := auth.NewSessionManager("batch-merge-integration-test")
	form := url.Values{"participant_roles": {source.String() + ":source", keeper.String() + ":keeper"}}
	req := httptest.NewRequest("POST", "http://example.test/people/merge/preview", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.test")
	login := httptest.NewRecorder()
	if err := sm.SaveSession(login, req, uuid.NewString(), "batch-test", auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	req.AddCookie(login.Result().Cookies()[0])
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	if err := HandlePeopleBatchMergePreview(sm, dbc)(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Handler keeper") || !strings.Contains(rec.Body.String(), "Preview:") || !strings.Contains(rec.Body.String(), "This merge is final and cannot be undone.") {
		t.Fatalf("preview handler status=%d body=%s", rec.Code, rec.Body.String())
	}
	applyForm := url.Values{}
	for _, field := range []string{"keeper_id", "source_ids", "participant_versions"} {
		re := regexp.MustCompile(`name="` + field + `" value="([^"]+)"`)
		for _, match := range re.FindAllStringSubmatch(rec.Body.String(), -1) {
			applyForm.Add(field, match[1])
		}
	}
	if len(applyForm["keeper_id"]) != 1 || len(applyForm["source_ids"]) != 1 || len(applyForm["participant_versions"]) != 2 {
		t.Fatalf("preview did not render the complete confirmation form: %+v", applyForm)
	}
	applyReq := httptest.NewRequest("POST", "http://example.test/people/merge/apply", strings.NewReader(applyForm.Encode()))
	applyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	applyReq.Header.Set("Origin", "http://example.test")
	applyReq.AddCookie(login.Result().Cookies()[0])
	applyRec := httptest.NewRecorder()
	applyCtx := echo.New().NewContext(applyReq, applyRec)
	if err := HandlePeopleBatchMergeApply(sm, dbc)(applyCtx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(applyRec.Body.String(), "/people") {
		t.Fatalf("successful apply did not redirect to refreshed gallery: %s", applyRec.Body.String())
	}
	var mergedInto uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `SELECT merged_into FROM people WHERE id=$1`, source).Scan(&mergedInto); err != nil {
		t.Fatal(err)
	}
	if mergedInto != keeper {
		t.Fatalf("source redirect=%s, want keeper %s", mergedInto, keeper)
	}
}
