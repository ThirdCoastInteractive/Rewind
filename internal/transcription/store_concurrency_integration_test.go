package transcription

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestStoreSliceConcurrentPublication(t *testing.T) {
	dsn := os.Getenv("TRANSCRIPTION_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRANSCRIPTION_TEST_DSN to run the isolated PostgreSQL storage test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	adminConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	schema := "transcription_test_" + hex.EncodeToString(nonce[:])
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
	}()

	poolConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	poolConfig.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: &pgtype.TextCodec{}})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `CREATE TABLE video_transcripts (
		id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
		created_at timestamptz NOT NULL DEFAULT now(),
		updated_at timestamptz NOT NULL DEFAULT now(),
		video_id uuid NOT NULL,
		lang text NOT NULL,
		format text NOT NULL,
		text text NOT NULL,
		search tsvector NOT NULL DEFAULT '',
		raw text NOT NULL,
		cues jsonb NOT NULL DEFAULT '[]',
		coverage jsonb,
		analysis_ready boolean NOT NULL DEFAULT false,
		source text NOT NULL DEFAULT 'unknown',
		UNIQUE(video_id, lang)
	)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `CREATE TABLE videos (id uuid PRIMARY KEY)`)
	if err != nil {
		t.Fatal(err)
	}
	var rawID [16]byte
	if _, err := rand.Read(rawID[:]); err != nil {
		t.Fatal(err)
	}
	id := pgtype.UUID{Bytes: rawID, Valid: true}
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id) VALUES($1)`, id); err != nil {
		t.Fatal(err)
	}

	dbc := &db.DatabaseConnection{Pool: pool}
	exerciseConcurrentSlices(t, ctx, pool, dbc, id, true)
	var rawID2 [16]byte
	if _, err := rand.Read(rawID2[:]); err != nil {
		t.Fatal(err)
	}
	id2 := pgtype.UUID{Bytes: rawID2, Valid: true}
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id) VALUES($1)`, id2); err != nil {
		t.Fatal(err)
	}
	exerciseConcurrentSlices(t, ctx, pool, dbc, id2, false)
}

func exerciseConcurrentSlices(t *testing.T, ctx context.Context, pool *pgxpool.Pool, dbc *db.DatabaseConnection, id pgtype.UUID, seed bool) {
	t.Helper()
	if seed {
		if _, err := pool.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues,coverage)
			VALUES($1,'en','vtt','','','[]','[]')`, id); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 4)
	for i := range 4 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			start := float64(i * 10)
			q, tx, err := dbc.NewWithTX(ctx)
			if err != nil {
				errCh <- err
				return
			}
			defer tx.Rollback(ctx)
			cue := captions.Cue{Start: 1, End: 2, Text: fmt.Sprintf("slice %d", i)}
			if err := StoreSlice(ctx, q, id, "en", []captions.Cue{cue}, start, start+10); err != nil {
				errCh <- err
				return
			}
			if err := tx.Commit(ctx); err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}

	var cuesRaw, coverageRaw []byte
	if err := pool.QueryRow(ctx, `SELECT cues,coverage FROM video_transcripts WHERE video_id=$1 AND lang='en'`, id).Scan(&cuesRaw, &coverageRaw); err != nil {
		t.Fatal(err)
	}
	var cues []captions.Cue
	var coverage [][2]float64
	if err := json.Unmarshal(cuesRaw, &cues); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(coverageRaw, &coverage); err != nil {
		t.Fatal(err)
	}
	if len(cues) != 4 || len(coverage) != 1 || coverage[0] != [2]float64{0, 40} {
		t.Fatalf("concurrent stores lost updates: cues=%d coverage=%v", len(cues), coverage)
	}
}
