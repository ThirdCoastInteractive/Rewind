package transcription

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAlignWordsRangeInsertKeepsTranscriptText(t *testing.T) {
	dsn := os.Getenv("TRANSCRIPTION_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRANSCRIPTION_TEST_DSN to a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dbc, pool := openAlignFixture(t, ctx, dsn)
	execScript(t, ctx, pool, gooseSection(t, "Up"))

	videoID := uuid.New()
	const originalText = "he fucking left"
	const originalCues = `[{"start":12.5,"end":14.2,"text":"he fucking left","words":[{"text":"he","start":12.5,"end":12.7}]}]`
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id,title) VALUES($1,'range fixture')`, videoID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,text,cues) VALUES($1,'en',$2,$3::jsonb)`, videoID, originalText, originalCues); err != nil {
		t.Fatal(err)
	}
	beforeText, beforeCues := transcriptSnapshot(t, ctx, pool, videoID)
	if beforeText != originalText || !strings.Contains(beforeCues, "fucking") {
		t.Fatalf("fixture text=%q cues=%s", beforeText, beforeCues)
	}
	id := pgtype.UUID{Bytes: [16]byte(videoID), Valid: true}
	start, end := 12.5, 18.25
	jobID, err := InsertAlignWords(ctx, dbc, id, &start, &end)
	if err != nil || jobID == "" {
		t.Fatalf("enqueue: %q, %v", jobID, err)
	}
	again, err := InsertAlignWords(ctx, dbc, id, &start, &end)
	if err != nil || again != jobID {
		t.Fatalf("repeat enqueue: %q, %v; first %q", again, err, jobID)
	}

	var kind, digest, prompt, input string
	var repair bool
	var rangeStart, rangeEnd *float64
	var jobs int
	if err := pool.QueryRow(ctx, `SELECT count(*), kind, model_digest, prompt_version, input_hash, repair_transcript, range_start, range_end
		FROM ml_jobs WHERE id=$1 GROUP BY kind, model_digest, prompt_version, input_hash, repair_transcript, range_start, range_end`, jobID).
		Scan(&jobs, &kind, &digest, &prompt, &input, &repair, &rangeStart, &rangeEnd); err != nil {
		t.Fatal(err)
	}
	if jobs != 1 || kind != "align_words" || digest != "whisperx-source-v1" || prompt != AlignWordsPrompt || input != "range:12.500:18.250" || repair {
		t.Fatalf("job kind=%s digest=%s prompt=%s input=%s repair=%v jobs=%d", kind, digest, prompt, input, repair, jobs)
	}
	if rangeStart == nil || rangeEnd == nil || *rangeStart != start || *rangeEnd != end {
		t.Fatalf("stored range %v %v", rangeStart, rangeEnd)
	}
	assertTranscriptUnchanged(t, ctx, pool, videoID, beforeText, beforeCues)

	for _, test := range []struct {
		status string
		retry  bool
		reset  bool
	}{
		{"failed", false, false},
		{"failed", true, true},
		{"cancelled", true, true},
		{"succeeded", true, true},
		{"retry_wait", true, false},
		{"paused", true, false},
		{"processing", true, false},
	} {
		if _, err := pool.Exec(ctx, `UPDATE ml_jobs SET status=$2, attempt_cap_count=50, failure_count=4, transport_failures=3,
            last_error='old failure', wait_reason='backoff', retry_at=now()+interval '1 hour' WHERE id=$1`, jobID, test.status); err != nil {
			t.Fatal(err)
		}
		row, err := RequestWordTiming(ctx, dbc.Queries(ctx), id, &start, &end, test.retry)
		if err != nil {
			t.Fatal(err)
		}
		if uuid.UUID(row.ID.Bytes).String() != jobID {
			t.Fatalf("retry created a duplicate job for %s", test.status)
		}
		var cleared, preserved bool
		if err := pool.QueryRow(ctx, `SELECT
            attempt_cap_count=0 AND failure_count=0 AND transport_failures=0 AND last_error='' AND wait_reason='' AND retry_at<=now(),
            attempt_cap_count=50 AND failure_count=4 AND transport_failures=3 AND last_error='old failure' AND wait_reason='backoff' AND retry_at>now()
            FROM ml_jobs WHERE id=$1`, jobID).Scan(&cleared, &preserved); err != nil {
			t.Fatal(err)
		}
		if test.reset && (!cleared || row.Status != "queued") || !test.reset && (!preserved || row.Status != test.status) {
			t.Fatalf("request %+v got status %s, cleared=%t preserved=%t", test, row.Status, cleared, preserved)
		}
	}
	expectRangeRejection(t, ctx, pool, videoID, `INSERT INTO ml_jobs(video_id,kind,transcript_hash,range_start,range_end) VALUES($1,'context_windows','hash',1,2)`)
	expectRangeRejection(t, ctx, pool, videoID, `INSERT INTO ml_jobs(video_id,kind,transcript_hash,range_start,range_end) VALUES($1,'align_words','hash',5,5)`)
	expectRangeRejection(t, ctx, pool, videoID, `INSERT INTO ml_jobs(video_id,kind,transcript_hash,range_end) VALUES($1,'align_words','hash',2)`)
	if _, err := pool.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,transcript_hash,range_start,range_end) VALUES($1,'transcribe','hash',0,1)`, videoID); err != nil {
		t.Fatal(err)
	}

	execScript(t, ctx, pool, gooseSection(t, "Down"))
	expectRangeRejection(t, ctx, pool, videoID, `INSERT INTO ml_jobs(video_id,kind,transcript_hash,input_hash,range_start,range_end) VALUES($1,'align_words','hash','range:1.000:2.000',1,2)`)
	if _, err := pool.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,transcript_hash,input_hash) VALUES($1,'align_words','hash','gaps-down')`, videoID); err != nil {
		t.Fatal(err)
	}
	assertTranscriptUnchanged(t, ctx, pool, videoID, beforeText, beforeCues)
}

func expectRangeRejection(t *testing.T, ctx context.Context, pool *pgxpool.Pool, videoID uuid.UUID, statement string) {
	t.Helper()
	_, err := pool.Exec(ctx, statement, videoID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "ml_transcription_range" {
		t.Fatalf("statement %s error=%v", statement, err)
	}
}

func transcriptSnapshot(t *testing.T, ctx context.Context, pool *pgxpool.Pool, videoID uuid.UUID) (string, string) {
	t.Helper()
	var text, cues string
	if err := pool.QueryRow(ctx, `SELECT text, cues::text FROM video_transcripts WHERE video_id=$1`, videoID).Scan(&text, &cues); err != nil {
		t.Fatal(err)
	}
	return text, cues
}

func assertTranscriptUnchanged(t *testing.T, ctx context.Context, pool *pgxpool.Pool, videoID uuid.UUID, text, cues string) {
	t.Helper()
	gotText, gotCues := transcriptSnapshot(t, ctx, pool, videoID)
	if gotText != text || gotCues != cues {
		t.Fatalf("transcript text=%q cues=%s", gotText, gotCues)
	}
}

func openAlignFixture(t *testing.T, ctx context.Context, dsn string) (*db.DatabaseConnection, *pgxpool.Pool) {
	t.Helper()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	schema := "align_range_" + hex.EncodeToString(nonce[:])
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		_, _ = admin.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
		admin.Close()
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		_, _ = admin.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
		admin.Close()
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TABLE videos(id uuid PRIMARY KEY, title text NOT NULL)`,
		`CREATE TABLE video_transcripts(video_id uuid PRIMARY KEY REFERENCES videos(id), lang text NOT NULL, text text NOT NULL, cues jsonb NOT NULL)`,
		`CREATE FUNCTION transcript_fingerprint(target uuid) RETURNS text LANGUAGE sql STABLE AS $$
			SELECT encode(sha256(convert_to(lang || E'\n' || text || E'\n' || cues::text, 'UTF8')), 'hex')
			FROM video_transcripts WHERE video_id = target LIMIT 1 $$`,
		`CREATE TABLE ml_jobs(
			id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
			video_id uuid NOT NULL REFERENCES videos(id),
			kind text NOT NULL,
			status text NOT NULL DEFAULT 'queued',
			priority int NOT NULL DEFAULT 100,
			attempt_cap_count int NOT NULL DEFAULT 0,
            failure_count int NOT NULL DEFAULT 0,
            transport_failures int NOT NULL DEFAULT 0,
            last_error text NOT NULL DEFAULT '',
            wait_reason text NOT NULL DEFAULT '',
			retry_at timestamptz NOT NULL DEFAULT now(),
			transcript_hash text NOT NULL DEFAULT '',
			model_digest text NOT NULL DEFAULT '',
			prompt_version text NOT NULL DEFAULT '',
			input_hash text NOT NULL DEFAULT '',
			range_start double precision,
			range_end double precision,
			repair_transcript boolean NOT NULL DEFAULT false,
			created_at timestamptz NOT NULL DEFAULT now(),
			updated_at timestamptz NOT NULL DEFAULT now(),
			CONSTRAINT ml_jobs_kind_check CHECK (kind IN ('transcribe','align_words','context_windows')),
			CONSTRAINT ml_jobs_input_identity_key UNIQUE (video_id, kind, transcript_hash, model_digest, prompt_version, input_hash)
		)`,
	} {
		if _, err = pool.Exec(ctx, statement); err != nil {
			pool.Close()
			_, _ = admin.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
			admin.Close()
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
		admin.Close()
	})
	return &db.DatabaseConnection{Pool: pool}, pool
}

func gooseSection(t *testing.T, section string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "db", "sql", "migrations", "00219_align_words_range.sql"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	upMarker, downMarker := "-- +goose Up", "-- +goose Down"
	upAt := strings.Index(body, upMarker)
	downAt := strings.Index(body, downMarker)
	if upAt < 0 || downAt < upAt {
		t.Fatal("migration is missing goose sections")
	}
	if section == "Up" {
		return body[upAt+len(upMarker) : downAt]
	}
	return body[downAt+len(downMarker):]
}

func execScript(t *testing.T, ctx context.Context, pool *pgxpool.Pool, script string) {
	t.Helper()
	for _, statement := range sqlStatements(script) {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

func sqlStatements(script string) []string {
	var out []string
	for _, part := range strings.Split(script, ";") {
		var lines []string
		for _, line := range strings.Split(part, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "--") {
				continue
			}
			lines = append(lines, line)
		}
		statement := strings.TrimSpace(strings.Join(lines, "\n"))
		if statement != "" {
			out = append(out, statement)
		}
	}
	return out
}
