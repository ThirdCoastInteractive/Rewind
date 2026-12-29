//go:build integration

package integration

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAnalysisSpeakerIdentityWikiOptionSearch(t *testing.T) {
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
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	tenant := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	otherTenant := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	videoID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,tenant_id) VALUES($1,$2,$3,'speaker option fixture','file',$4)", videoID, videoID.String(), user, tenant); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 61; i++ {
		if _, err := tx.Exec(ctx, "INSERT INTO wiki_pages(tenant_id,tree,slug,title,body) VALUES($1,'creator',$2,$3,'fixture body')", tenant, fmt.Sprintf("creator-%02d", i), fmt.Sprintf("Creator %02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, "INSERT INTO wiki_pages(tenant_id,tree,slug,title,body) VALUES($1,'topic','selected','Selected identity page','fixture body'),($2,'topic','other-tenant','Needle should not leak','fixture body'),($1,'topic','needle','Needle page','fixture body')", tenant, otherTenant); err != nil {
		t.Fatal(err)
	}

	q := dbc.Queries(ctx).WithTx(tx)
	videoTenant, err := q.GetSpeakerIdentityVideoTenant(ctx, videoID)
	if err != nil {
		t.Fatal(err)
	}
	defaultOptions, err := q.SearchSpeakerIdentityWikiOptions(ctx, &db.SearchSpeakerIdentityWikiOptionsParams{
		TenantID: videoTenant, Query: "", SelectedTree: "topic", SelectedSlug: "selected", PageLimit: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(defaultOptions) != 60 || defaultOptions[0].Tree != "topic" || defaultOptions[0].Slug != "selected" {
		t.Fatalf("default option set should be capped and preserve the selected page: count=%d first=%#v", len(defaultOptions), defaultOptions[0])
	}
	for _, option := range defaultOptions[1:] {
		if option.Tree != "creator" {
			t.Fatalf("empty search returned non-creator page %#v", option)
		}
	}
	searchResults, err := q.SearchSpeakerIdentityWikiOptions(ctx, &db.SearchSpeakerIdentityWikiOptionsParams{
		TenantID: videoTenant, Query: "Needle", PageLimit: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(searchResults) != 1 || searchResults[0].Slug != "needle" {
		t.Fatalf("search crossed tenant or missed the current-tenant match: %#v", searchResults)
	}
	crossTenantSelection, err := q.SearchSpeakerIdentityWikiOptions(ctx, &db.SearchSpeakerIdentityWikiOptionsParams{
		TenantID: videoTenant, Query: "", SelectedTree: "topic", SelectedSlug: "other-tenant", PageLimit: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, option := range crossTenantSelection {
		if option.Slug == "other-tenant" {
			t.Fatal("selected wiki option leaked from another tenant")
		}
	}
}
