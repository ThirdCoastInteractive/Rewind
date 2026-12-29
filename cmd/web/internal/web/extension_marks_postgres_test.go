package web

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"thirdcoast.systems/rewind/internal/db"
)

// TestExtensionMarkClipIsIdempotentPostgres uses a dedicated test database DSN and
// creates all fixture tables in a random disposable schema.
func TestExtensionMarkClipIsIdempotentPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EXTENSION_MARK_TEST_DSN"))
	if dsn == "" {
		t.Skip("set EXTENSION_MARK_TEST_DSN to a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	require.NoError(t, err)
	defer admin.Close()
	var schemaToken string
	require.NoError(t, admin.QueryRow(ctx, `SELECT replace(gen_random_uuid()::text, '-', '')`).Scan(&schemaToken))
	schema := "extension_mark_test_" + schemaToken
	_, err = admin.Exec(ctx, `CREATE SCHEMA `+pgxIdentifier(schema))
	require.NoError(t, err)
	defer func() { _, _ = admin.Exec(context.Background(), `DROP SCHEMA `+pgxIdentifier(schema)+` CASCADE`) }()
	quoted := pgxIdentifier(schema)
	for _, stmt := range []string{
		`CREATE TABLE ` + quoted + `.users(id uuid primary key default gen_random_uuid())`,
		`CREATE TABLE ` + quoted + `.videos(id uuid primary key default gen_random_uuid())`,
		`CREATE TABLE ` + quoted + `.clips(id uuid primary key default gen_random_uuid(), video_id uuid not null references ` + quoted + `.videos(id), start_ts double precision not null, end_ts double precision not null, duration double precision not null, created_at timestamptz not null default now(), updated_at timestamptz not null default now(), created_by uuid not null references ` + quoted + `.users(id), title text not null default '', description text not null default '', color text not null default '#a67c52', tags jsonb not null default '[]', crops jsonb default '[]', filter_stack jsonb default '[]', shot_list jsonb default '[]', source text not null default 'user', source_ref text not null default '', archived_at timestamptz)`,
		`CREATE TABLE ` + quoted + `.extension_marks(user_id uuid not null references ` + quoted + `.users(id), video_id uuid not null references ` + quoted + `.videos(id), start_ms bigint not null, end_ms bigint not null, clip_id uuid references ` + quoted + `.clips(id), unique(user_id,video_id,start_ms,end_ms))`,
	} {
		_, err = admin.Exec(ctx, stmt)
		require.NoError(t, err)
	}
	poolConfig, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	poolConfig.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	require.NoError(t, err)
	defer pool.Close()
	var userID, videoID pgtype.UUID
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&userID))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO videos DEFAULT VALUES RETURNING id`).Scan(&videoID))
	s := &Webserver{dbc: &db.DatabaseConnection{Pool: pool}}
	const workers = 12
	ids := make(chan string, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			clip, err := s.createOrGetExtensionMarkClip(ctx, userID, videoID, extensionMarkSpan{Start: 1.2344, End: 8.7654})
			if err != nil {
				errs <- err
				return
			}
			ids <- fmt.Sprintf("%x", clip.ID.Bytes)
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	var first string
	for id := range ids {
		if first == "" {
			first = id
		}
		require.Equal(t, first, id)
	}
	// These inputs round to the same persisted millisecond range. Repeating
	// after the transaction committed simulates a lost HTTP response and retry.
	retried, err := s.createOrGetExtensionMarkClip(ctx, userID, videoID, extensionMarkSpan{Start: 1.23449, End: 8.76549})
	require.NoError(t, err)
	require.Equal(t, first, fmt.Sprintf("%x", retried.ID.Bytes))
	otherRange, err := s.createOrGetExtensionMarkClip(ctx, userID, videoID, extensionMarkSpan{Start: 1.2344, End: 8.7664})
	require.NoError(t, err)
	require.NotEqual(t, first, fmt.Sprintf("%x", otherRange.ID.Bytes))
	var otherUserID pgtype.UUID
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&otherUserID))
	otherUser, err := s.createOrGetExtensionMarkClip(ctx, otherUserID, videoID, extensionMarkSpan{Start: 1.2344, End: 8.7654})
	require.NoError(t, err)
	require.NotEqual(t, first, fmt.Sprintf("%x", otherUser.ID.Bytes))
	var count int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM clips`).Scan(&count))
	require.Equal(t, 3, count)
}

func pgxIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}
