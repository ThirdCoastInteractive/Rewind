package clipready

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

func mustNamedQuery(t *testing.T, name string) string {
	t.Helper()
	sql, err := db.NamedQuery(name)
	if err != nil {
		t.Fatal(err)
	}
	return sql
}

func TestTranscriptCoveragePartialCues(t *testing.T) {
	cues := []byte(`[{"start":312,"end":9000,"text":"a"},{"start":8900,"end":17700,"text":"b"}]`)
	rep := TranscriptCoverage(29148, nil, cues, nil)
	if rep.Complete {
		t.Fatal("cues from 312 to 17700 of 29148 are not complete")
	}
	if len(rep.Ranges) == 0 || rep.Ranges[0].Start != 312 || rep.Ranges[len(rep.Ranges)-1].End != 17700 {
		t.Fatalf("ranges %+v", rep.Ranges)
	}
	if rep.CoveredS != 17700-312 {
		t.Fatalf("covered_s %v", rep.CoveredS)
	}
}

func TestLegacyCoverageRequiresMergedCueThreshold(t *testing.T) {
	short := []byte(`[ {"start":0,"end":50,"text":"only five percent"} ]`)
	rep := TranscriptCoverage(1000, []byte("[]"), short, nil)
	if rep.Complete || rep.CoveredS != 50 {
		t.Fatalf("sparse legacy transcript should stay partial: %+v", rep)
	}
	merged := []byte(`[ {"start":0,"end":500}, {"start":490,"end":1000} ]`)
	if !TranscriptCoverageWithThreshold(1000, nil, merged, nil, 0.95).Complete {
		t.Fatal("overlapping cues should merge to full coverage")
	}
	below := []byte(`[ {"start":0,"end":900} ]`)
	if TranscriptCoverageWithThreshold(1000, nil, below, nil, 0.95).Complete {
		t.Fatal("coverage below configured threshold should be partial")
	}
	outOfBounds := []byte(`[ {"start":-500,"end":900,"text":"mostly outside the video"} ]`)
	if TranscriptCoverage(1000, nil, outOfBounds, nil).Complete {
		t.Fatal("out-of-range cue time must be clipped before calculating coverage")
	}
	if TranscriptCoverage(1000, nil, []byte(`[{"start":0,"end":50,"text":"hello"}]`), []Span{{Start: -1000, End: 900}}).Complete {
		t.Fatal("out-of-range silence must be clipped before calculating coverage")
	}
}

func TestInvalidStoredCoverageDoesNotFallBackToCues(t *testing.T) {
	cues := []byte(`[ {"start":0,"end":1000,"text":"apparently full"} ]`)
	rep := TranscriptCoverage(1000, []byte(`{"bad":true}`), cues, nil)
	if rep.Complete || rep.CoveredS != 0 {
		t.Fatalf("invalid stored coverage must not establish readiness: %+v", rep)
	}
}

func TestTranscriptCoverageFullWithinSlack(t *testing.T) {
	cues := []byte(`[{"start":20,"end":1800,"text":"a"},{"start":2000,"end":3560,"text":"b"}]`)
	rep := TranscriptCoverage(3600, []byte("[]"), cues, nil)
	if rep.Complete {
		t.Fatalf("gap leaves less than 95 percent actual coverage, expected partial: %+v", rep)
	}
	if rep.Ranges[0].Start != 20 || rep.Ranges[len(rep.Ranges)-1].End != 3560 {
		t.Fatalf("ranges %+v", rep.Ranges)
	}
}

func TestTranscriptCoverageEmptyJSONUsesCues(t *testing.T) {
	cues := []byte(`[{"start":0,"end":120,"text":"hello"}]`)
	for _, coverage := range [][]byte{nil, []byte("null"), []byte(""), []byte("[]"), []byte("  null  ")} {
		rep := TranscriptCoverage(120, coverage, cues, nil)
		raw, err := json.Marshal(rep.Ranges)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) == "null" || len(raw) == 0 || raw[0] != '[' {
			t.Fatalf("coverage %q ranges %s", coverage, raw)
		}
		if !rep.Complete || rep.Ranges[0].Start != 0 || rep.Ranges[0].End != 120 {
			t.Fatalf("coverage %q report %+v", coverage, rep)
		}
	}
}

func TestTranscriptCoverageGapAndSilence(t *testing.T) {
	cues := []byte(`[{"start":0,"end":100,"text":"a"},{"start":500,"end":1000,"text":"b"}]`)
	rep := TranscriptCoverage(1000, nil, cues, nil)
	if rep.Complete {
		t.Fatal("400s gap should be incomplete")
	}
	if rep.CoveredS != 600 {
		t.Fatalf("covered_s %v, want sum 600 not last-minus-first", rep.CoveredS)
	}
	rep = TranscriptCoverage(1000, nil, cues, []Span{{Start: 100, End: 500}})
	if !rep.Complete {
		t.Fatal("silence should excuse the gap")
	}
	if rep.CoveredS != 1000 {
		t.Fatalf("coverage percentage must include silence used to complete, got %v", rep.CoveredS)
	}

	exact := []byte(`[{"start":0,"end":100,"text":"a"},{"start":400,"end":1000,"text":"b"}]`)
	if TranscriptCoverage(1000, nil, exact, nil).Complete {
		t.Fatal("a five-minute gap without an explicit silence cue leaves insufficient coverage")
	}
	over := []byte(`[{"start":0,"end":100,"text":"a"},{"start":401,"end":1000,"text":"b"}]`)
	if TranscriptCoverage(1000, nil, over, nil).Complete {
		t.Fatal("a gap over 5 minutes is incomplete without silence")
	}
}

func TestTranscriptCoverageEndSlack(t *testing.T) {
	if !TranscriptCoverage(1000, []byte(`[[60,1000]]`), nil, nil).Complete {
		t.Fatal("60s from the start is complete")
	}
	if TranscriptCoverage(1000, []byte(`[[61,1000]]`), nil, nil).Complete {
		t.Fatal("61s from the start is incomplete")
	}
	if !TranscriptCoverage(1000, []byte(`[[0,940]]`), nil, nil).Complete {
		t.Fatal("60s from the end is complete")
	}
	if TranscriptCoverage(1000, []byte(`[[0,939]]`), nil, nil).Complete {
		t.Fatal("61s from the end is incomplete")
	}
}

func TestTranscriptCoverageStoredRangesWin(t *testing.T) {
	cues := []byte(`[{"start":0,"end":10,"text":"no"}]`)
	rep := TranscriptCoverage(29148, []byte(`[[312,17700]]`), cues, nil)
	if rep.Complete || len(rep.Ranges) != 1 || rep.Ranges[0].Start != 312 || rep.Ranges[0].End != 17700 {
		t.Fatalf("stored coverage %+v", rep)
	}
	objs := TranscriptCoverage(1000, []byte(`[{"start":0,"end":1000}]`), cues, nil)
	raw, err := json.Marshal(objs.Ranges)
	if err != nil || !objs.Complete || !strings.Contains(string(raw), `"start"`) {
		t.Fatalf("object ranges %s %+v", raw, objs)
	}
}

func TestTranscriptCoverageSilenceCueFillsGap(t *testing.T) {
	cues := []byte(`[{"start":0,"end":100,"text":"hello"},{"start":100,"end":500,"text":"[silence]"},{"start":500,"end":1000,"text":"more"}]`)
	rep := TranscriptCoverage(1000, nil, cues, nil)
	if !rep.Complete {
		t.Fatalf("placeholder silence should excuse the hole, %+v", rep)
	}
	if rep.CoveredS != 1000 {
		t.Fatalf("covered_s %v", rep.CoveredS)
	}
	if rep.Ranges[0].Start != 0 || rep.Ranges[len(rep.Ranges)-1].End != 1000 {
		t.Fatalf("ranges %+v", rep.Ranges)
	}
}

func TestTranscriptReadinessStatus(t *testing.T) {
	if got := transcriptReadinessStatus("ready", true, false); got != "partial" {
		t.Fatalf("incomplete transcript: %s", got)
	}
	if got := transcriptReadinessStatus("processing", true, false); got != "partial" {
		t.Fatalf("incomplete transcript with a live job: %s", got)
	}
	if got := transcriptReadinessStatus("ready", true, true); got != "ready" {
		t.Fatalf("complete transcript: %s", got)
	}
	if got := transcriptReadinessStatus("queued", true, true); got != "queued" {
		t.Fatalf("complete with a live job: %s", got)
	}
	if got := transcriptReadinessStatus("missing", false, false); got != "missing" {
		t.Fatalf("missing: %s", got)
	}
	if got := transcriptReadinessStatus("failed", false, false); got != "failed" {
		t.Fatalf("failed: %s", got)
	}
	if got := transcriptReadinessStatus("processing", false, false); got != "processing" {
		t.Fatalf("job status: %s", got)
	}
}

func TestReadinessJSONIncludesCoverage(t *testing.T) {
	body, err := json.Marshal(Readiness{
		VideoID:           "v",
		AvailableAnalyses: []string{},
		CoveredS:          600,
		DurationS:         1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.Contains(text, `"covered_s":600`) || !strings.Contains(text, `"duration_s":1000`) {
		t.Fatalf("body %s", text)
	}
}

func TestRecordVideoCreatedDecision(t *testing.T) {
	if !recordVideoCreatedDecision(false, false) {
		t.Fatal("a file on an existing metadata row should still emit video.created")
	}
	if !recordVideoCreatedDecision(true, false) {
		t.Fatal("the first archive should emit video.created")
	}
	if recordVideoCreatedDecision(true, true) || recordVideoCreatedDecision(false, true) {
		t.Fatal("an existing video.created row must not emit another")
	}
}

func TestVideoCreatedIn(t *testing.T) {
	id := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	rows := []*db.DomainEvent{
		nil,
		{Type: EventJobCompleted, VideoID: id},
		{Type: EventVideoCreated, VideoID: other},
		{Type: EventVideoCreated, VideoID: pgtype.UUID{}},
	}
	if videoCreatedIn(rows, id) {
		t.Fatal("unrelated rows matched")
	}
	rows = append(rows, &db.DomainEvent{Type: EventVideoCreated, VideoID: id})
	if !videoCreatedIn(rows, id) {
		t.Fatal("expected the matching video.created row")
	}
	if videoCreatedIn(rows, pgtype.UUID{}) {
		t.Fatal("invalid id matched")
	}
}

func TestVideoCreatedExistsSQL(t *testing.T) {
	id := pgtype.UUID{Bytes: [16]byte{9}, Valid: true}
	fake := &videoCreatedFakeDB{exists: true}
	q := db.New(fake)
	ok, err := videoCreatedExists(context.Background(), q, id)
	if err != nil || !ok {
		t.Fatalf("exists %v err %v", ok, err)
	}
	if !strings.Contains(fake.sql, "EXISTS") || !strings.Contains(fake.sql, "video.created") {
		t.Fatalf("sql %s", fake.sql)
	}
	if strings.Contains(fake.sql, "LIMIT") {
		t.Fatalf("lookup still pages: %s", fake.sql)
	}
	if len(fake.args) != 1 || fake.args[0] != id {
		t.Fatalf("args %+v", fake.args)
	}
	fake.exists = false
	ok, err = videoCreatedExists(context.Background(), q, id)
	if err != nil || ok {
		t.Fatalf("missing row: exists %v err %v", ok, err)
	}
	if _, err = videoCreatedExists(context.Background(), nil, id); err != nil {
		t.Fatal(err)
	}
}

func TestBackfillVideoCreatedSQL(t *testing.T) {
	since := time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)
	fake := &videoCreatedFakeDB{tag: pgconn.NewCommandTag("INSERT 0 2")}
	n, err := BackfillVideoCreated(context.Background(), fake, since)
	if err != nil || n != 2 {
		t.Fatalf("inserted %d err %v", n, err)
	}
	if !strings.Contains(fake.sql, "name: BackfillVideoCreated") {
		t.Fatal("backfill did not use the idempotent insert")
	}
	for _, part := range []string{
		"video.created",
		"WHERE NOT EXISTS",
		"ON CONFLICT DO NOTHING",
		"v.created_at >= $1",
		"btrim(v.video_path)",
		"'video_id'",
		"'title'",
		"'source_url'",
		"'creator_id'",
		"effective_video_shows evs",
		"'channel_id'",
		"'duration_s'",
		"'published_at'",
	} {
		if !strings.Contains(fake.sql, part) {
			t.Fatalf("sql missing %s", part)
		}
	}
	got, ok := fake.args[0].(pgtype.Timestamptz)
	if len(fake.args) != 1 || !ok || !got.Valid || !got.Time.Equal(since) {
		t.Fatalf("args %+v", fake.args)
	}
	fake.tag = pgconn.NewCommandTag("INSERT 0 0")
	n, err = BackfillVideoCreated(context.Background(), fake, since)
	if err != nil || n != 0 {
		t.Fatalf("second call inserted %d err %v", n, err)
	}

	q := db.New(fake)
	fake.tag = pgconn.NewCommandTag("INSERT 0 1")
	n, err = BackfillVideoCreated(context.Background(), q, since)
	if err != nil || n != 1 {
		t.Fatalf("queries insert %d err %v", n, err)
	}
	if _, err = BackfillVideoCreated(context.Background(), nil, since); err == nil {
		t.Fatal("nil database should fail")
	}
	if _, err = BackfillVideoCreated(context.Background(), db.New(nil), since); err == nil {
		t.Fatal("empty queries should fail")
	}
}

func TestVideoCreatedBackfillMigration(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "db", "sql", "migrations", "00133_video_created_once.sql"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	lower := strings.ToLower(text)
	if !strings.Contains(lower, "create unique index if not exists domain_events_video_created_uidx") {
		t.Fatal("missing unique index")
	}
	if !strings.Contains(lower, "on domain_events (video_id)") {
		t.Fatal("index is not on video_id")
	}
	if !strings.Contains(lower, "where type = 'video.created' and video_id is not null") {
		t.Fatal("missing partial index predicate")
	}
	if !strings.Contains(lower, "where not exists") && !strings.Contains(lower, "on conflict") {
		t.Fatal("backfill insert is not idempotent")
	}
	if !strings.Contains(text, "video.created") {
		t.Fatal("missing video.created")
	}
	for _, key := range []string{"video_id", "title", "source_url", "creator_id", "channel_id", "duration_s", "published_at"} {
		if !strings.Contains(text, "'"+key+"'") {
			t.Fatalf("migration payload missing %s", key)
		}
	}
	downAt := strings.Index(lower, "-- +goose down")
	if downAt < 0 {
		t.Fatal("missing goose down")
	}
	down := lower[downAt:]
	if !strings.Contains(down, "drop index if exists domain_events_video_created_uidx") {
		t.Fatal("down must drop only the video.created index")
	}
	if strings.Contains(down, "drop table") || strings.Contains(down, "domain_events;") {
		t.Fatal("down must not drop domain_events")
	}
}

// Compile-time: startup can pass the pool wrapper.
var _ videoCreatedExec = (*db.DatabaseConnection)(nil)
var _ videoCreatedExec = (*pgxpool.Pool)(nil)

type videoCreatedFakeDB struct {
	sql    string
	args   []any
	tag    pgconn.CommandTag
	exists bool
	err    error
}

func (f *videoCreatedFakeDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.sql = sql
	f.args = args
	if f.err != nil {
		return pgconn.CommandTag{}, f.err
	}
	return f.tag, nil
}

func (f *videoCreatedFakeDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	f.sql = sql
	f.args = args
	if f.err != nil {
		return nil, f.err
	}
	return &videoCreatedFakeRows{exists: f.exists}, nil
}

func (f *videoCreatedFakeDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	f.sql = sql
	f.args = args
	return videoCreatedFakeRow{exists: f.exists, err: f.err}
}

func (f *videoCreatedFakeDB) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults {
	return nil
}

type videoCreatedFakeRow struct {
	exists bool
	err    error
}

type videoCreatedFakeRows struct {
	exists bool
	done   bool
}

func (r *videoCreatedFakeRows) Close()                                       {}
func (r *videoCreatedFakeRows) Err() error                                   { return nil }
func (r *videoCreatedFakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *videoCreatedFakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *videoCreatedFakeRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}
func (r *videoCreatedFakeRows) Scan(dest ...any) error {
	if len(dest) != 1 {
		return os.ErrInvalid
	}
	flag, ok := dest[0].(*bool)
	if !ok {
		return os.ErrInvalid
	}
	*flag = r.exists
	return nil
}
func (r *videoCreatedFakeRows) Values() ([]any, error) { return nil, nil }
func (r *videoCreatedFakeRows) RawValues() [][]byte    { return nil }
func (r *videoCreatedFakeRows) Conn() *pgx.Conn        { return nil }

func (r videoCreatedFakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 1 {
		return os.ErrInvalid
	}
	flag, ok := dest[0].(*bool)
	if !ok {
		return os.ErrInvalid
	}
	*flag = r.exists
	return nil
}

func TestTranscriptCoverageBoundsSilenceAndRequiresInRangeSpeech(t *testing.T) {
	for _, cues := range []string{
		`[{"start":0,"end":1000,"text":"[silence]"}]`,
		`[{"start":0,"end":1000,"text":"[silence]"},{"start":1100,"end":1200,"text":"outside"}]`,
	} {
		if report := TranscriptCoverage(1000, nil, []byte(cues), nil); report.Complete {
			t.Fatalf("silence without in-range speech established readiness: %+v", report)
		}
	}
	report := TranscriptCoverage(1000, nil, []byte(`[{"start":0,"end":100,"text":"hello"}]`), []Span{{Start: -500, End: 1100}})
	if !report.Complete || report.CoveredS != 1000 {
		t.Fatalf("silence must be clipped and counted once: %+v", report)
	}
	report = TranscriptCoverage(1000, []byte(`[[-500,1500]]`), nil, nil)
	if !report.Complete || report.CoveredS != 1000 {
		t.Fatalf("stored coverage must be bounded to the video: %+v", report)
	}
}
