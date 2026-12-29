package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestISOMonday(t *testing.T) {
	t.Parallel()
	zones := []*time.Location{time.UTC, time.FixedZone("east", 14*3600), time.FixedZone("west", -10*3600)}
	for _, loc := range zones {
		base := time.Date(2026, 9, 30, 12, 0, 0, 0, loc)
		monday := isoMonday(base)
		if monday.Weekday() != time.Monday {
			t.Fatalf("%s -> %s, want Monday", base, monday)
		}
		if monday.Location() != time.UTC {
			t.Fatalf("location %s", monday.Location())
		}
		y1, w1 := base.UTC().ISOWeek()
		y2, w2 := monday.ISOWeek()
		if y1 != y2 || w1 != w2 {
			t.Fatalf("week %d-%d vs %d-%d for %s", y1, w1, y2, w2, base)
		}
	}
}

func TestRefreshOneNoDirtyChannel(t *testing.T) {
	t.Parallel()
	f := newFakeDB(time.Date(2026, 9, 30, 18, 0, 0, 0, time.UTC))
	r := &Refresher{DB: f, Now: f.now}
	ok, err := r.RefreshOne(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("refreshed with no dirty channel")
	}
	if f.queries != 1 {
		t.Fatalf("queries = %d, want 1 claim", f.queries)
	}
	if len(f.execs) != 0 || len(f.claimed) != 0 {
		t.Fatalf("claimed=%d execs=%d", len(f.claimed), len(f.execs))
	}
	claim := strings.ToLower(f.sqls[0])
	for _, need := range []string{"dirty_at = null", "dirty_at is not null", "order by dirty_at", "limit 1", "for update skip locked", "returning channel_id"} {
		if !strings.Contains(claim, need) {
			t.Fatalf("claim sql missing %q: %s", need, f.sqls[0])
		}
	}
	if strings.Contains(claim, "file_count") || strings.Contains(strings.ToLower(mustNamedQuery(t, "RearmDirty")), "file_count") {
		t.Fatal("claim or rearm writes live counts")
	}
}

func TestRefreshOneClearsOneDirtyChannel(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 30, 18, 0, 0, 0, time.UTC)
	f := newFakeDB(now)
	channel := testUUID(t, "11111111-1111-4111-8111-111111111111")
	dirty := now.Add(-time.Hour)
	f.channels = []fakeChannel{{
		id:    channel,
		dirty: &dirty,
		videos: [][]any{
			videoScan("video", "file", i64p(100), i64p(10), int64(4), i32p(120), "public", 0.5, timePtr(time.Date(2024, 3, 15, 0, 0, 0, 0, time.UTC))),
			videoScan("short", "catalog", i64p(40), i64p(1), int64(0), i32p(20), "missing", 0, timePtr(time.Date(2024, 3, 2, 0, 0, 0, 0, time.UTC))),
			videoScan("livestream", "catalog", nil, nil, int64(2), i32p(3600), "unlisted", 0, timePtr(time.Date(2025, 1, 8, 0, 0, 0, 0, time.UTC))),
		},
		transcripts: 2,
		chats:       1,
	}}

	r := &Refresher{DB: f, Now: f.now}
	ok, err := r.RefreshOne(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("expected a refresh")
	}
	if len(f.claimed) != 1 || f.claimed[0] != channel {
		t.Fatalf("claimed %#v", f.claimed)
	}
	if f.channels[0].dirty != nil {
		t.Fatal("dirty was not cleared")
	}
	if f.videoQueries != 1 {
		t.Fatalf("video queries = %d, want 1", f.videoQueries)
	}
	assertVideoQueryShape(t, f)

	week := f.findExec("channel_count_weeks")
	if week == nil {
		t.Fatal("missing week upsert")
	}
	if got := week.args[0].(pgtype.UUID); got != channel {
		t.Fatalf("week channel %v", got)
	}
	if got := week.args[1].(pgtype.Date).Time; !got.Equal(isoMonday(now)) {
		t.Fatalf("week_start %s, want %s", got, isoMonday(now))
	}
	wantWeek := []int64{3, 140, 11, 6}
	for i, want := range wantWeek {
		got, ok := week.args[i+2].(int64)
		if !ok || got != want {
			t.Fatalf("week arg %d = %v, want %d", i+2, week.args[i+2], want)
		}
	}

	up := f.findExec("INSERT INTO channel_analyzer")
	if up == nil {
		t.Fatal("missing analyzer upsert")
	}
	wantInts := []struct {
		idx  int
		want int64
	}{
		{1, 1},  // file
		{2, 2},  // catalog
		{3, 2},  // transcripts
		{4, 1},  // chat
		{6, 2},  // coverage_n
		{7, 1},  // public
		{8, 1},  // unlisted
		{12, 1}, // missing
	}
	for _, tc := range wantInts {
		got, ok := up.args[tc.idx].(int64)
		if !ok || got != tc.want {
			t.Fatalf("upsert arg %d = %#v, want %d", tc.idx, up.args[tc.idx], tc.want)
		}
	}
	if got := up.args[5].(float64); got != 0.5 {
		t.Fatalf("coverage_sum %v", up.args[5])
	}
	for _, idx := range []int{9, 10, 11, 13} {
		if got := up.args[idx].(int64); got != 0 {
			t.Fatalf("upsert arg %d = %d, want 0", idx, got)
		}
	}
	var months map[string]monthCounts
	if err := json.Unmarshal(jsonArg(up.args[14]), &months); err != nil {
		t.Fatal(err)
	}
	march := months["2024-03"]
	if march.Video != 1 || march.Short != 1 || march.Livestream != 0 {
		t.Fatalf("2024-03 %+v", march)
	}
	if march.LongViews != 100 || march.ShortViews != 40 || march.LongSeconds != 120 || march.ShortSeconds != 20 {
		t.Fatalf("2024-03 totals %+v", march)
	}
	jan := months["2025-01"]
	if jan.Livestream != 1 || jan.Video != 0 || jan.Short != 0 || jan.LongSeconds != 3600 {
		t.Fatalf("2025-01 %+v", jan)
	}
	var autopsy map[string]any
	if err := json.Unmarshal(jsonArg(up.args[15]), &autopsy); err != nil {
		t.Fatal(err)
	}
	if autopsy["Status"] == "" {
		t.Fatalf("autopsy missing Status: %s", up.args[15])
	}

	queriesAfter := f.queries
	ok, err = r.RefreshOne(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("second RefreshOne refreshed another channel")
	}
	if len(f.claimed) != 1 {
		t.Fatalf("claimed %d channels", len(f.claimed))
	}
	if f.queries != queriesAfter+1 {
		t.Fatalf("second call ran %d queries, want 1", f.queries-queriesAfter)
	}
	if n := f.countExec("channel_count_weeks"); n != 1 {
		t.Fatalf("week upserts = %d", n)
	}
}

func TestRefreshOneLeavesOtherDirtyChannel(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 30, 18, 0, 0, 0, time.UTC)
	f := newFakeDB(now)
	older := testUUID(t, "22222222-2222-4222-8222-222222222222")
	newer := testUUID(t, "33333333-3333-4333-8333-333333333333")
	oldDirty := now.Add(-2 * time.Hour)
	newDirty := now.Add(-time.Minute)
	f.channels = []fakeChannel{
		{id: newer, dirty: &newDirty, videos: [][]any{
			videoScan("video", "file", i64p(9), i64p(1), int64(1), i32p(30), "public", 1, timePtr(now)),
		}},
		{id: older, dirty: &oldDirty},
	}
	r := &Refresher{DB: f, Now: f.now}
	ok, err := r.RefreshOne(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("expected a refresh")
	}
	if len(f.claimed) != 1 || f.claimed[0] != older {
		t.Fatalf("claimed %#v, want older", f.claimed)
	}
	if f.channels[0].dirty == nil {
		t.Fatal("newer channel was cleared")
	}
	if f.channels[1].dirty != nil {
		t.Fatal("older channel stayed dirty")
	}
	week := f.findExec("channel_count_weeks")
	if week == nil {
		t.Fatal("missing week row")
	}
	if got := week.args[0].(pgtype.UUID); got != older {
		t.Fatalf("week written for %v", got)
	}
	if got := week.args[2].(int64); got != 0 {
		t.Fatalf("older channel video_count %d", got)
	}
	if n := f.countExec("INSERT INTO channel_analyzer"); n != 1 {
		t.Fatalf("analyzer upserts = %d", n)
	}
}

func assertVideoQueryShape(t *testing.T, f *fakeDB) {
	t.Helper()
	var q string
	for _, sql := range f.sqls {
		if strings.Contains(sql, "transcript_coverage") && strings.Contains(sql, "FROM videos") {
			q = sql
			break
		}
	}
	if q == "" {
		t.Fatal("missing channel video query")
	}
	lower := strings.ToLower(q)
	for _, bad := range []string{"description", "title", " info", "info,"} {
		if strings.Contains(lower, bad) {
			t.Fatalf("video query selects %q: %s", bad, q)
		}
	}
	for _, need := range []string{"format", "media", "view_count", "like_count", "comment_count", "duration_seconds", "availability", "transcript_coverage", "upload_date"} {
		if !strings.Contains(lower, need) {
			t.Fatalf("video query missing %s: %s", need, q)
		}
	}
}

func testUUID(t *testing.T, s string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(s); err != nil {
		t.Fatal(err)
	}
	return id
}

func jsonArg(v any) []byte {
	switch t := v.(type) {
	case string:
		return []byte(t)
	case []byte:
		return t
	default:
		return nil
	}
}

func videoScan(format, media string, views, likes *int64, comments int64, duration *int32, availability string, coverage float64, uploaded *time.Time) []any {
	return []any{format, media, views, likes, comments, duration, availability, coverage, uploaded}
}

func i64p(n int64) *int64            { return &n }
func i32p(n int32) *int32            { return &n }
func timePtr(t time.Time) *time.Time { return &t }

type fakeChannel struct {
	id          pgtype.UUID
	dirty       *time.Time
	videos      [][]any
	transcripts int64
	chats       int64
}

type execCall struct {
	sql  string
	args []any
}

type fakeDB struct {
	channels     []fakeChannel
	claimed      []pgtype.UUID
	execs        []execCall
	sqls         []string
	queries      int
	videoQueries int
	clock        time.Time
}

func newFakeDB(now time.Time) *fakeDB {
	return &fakeDB{clock: now}
}

func (f *fakeDB) now() time.Time { return f.clock }

func (f *fakeDB) note(sql string) {
	f.queries++
	f.sqls = append(f.sqls, sql)
	if strings.Contains(sql, "transcript_coverage") {
		f.videoQueries++
	}
}

func (f *fakeDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.note(sql)
	f.execs = append(f.execs, execCall{sql: sql, args: args})
	if strings.Contains(sql, "SET dirty_at = NOW()") && strings.Contains(sql, "dirty_at IS NULL") {
		id, _ := args[0].(pgtype.UUID)
		for i := range f.channels {
			if f.channels[i].id == id && f.channels[i].dirty == nil {
				t := f.clock
				f.channels[i].dirty = &t
			}
		}
		return pgconn.NewCommandTag("UPDATE 1"), nil
	}
	if strings.Contains(sql, "channel_count_weeks") || strings.Contains(sql, "INSERT INTO channel_analyzer") {
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}
	return pgconn.CommandTag{}, errors.New("unexpected exec: " + sql)
}

func (f *fakeDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	f.note(sql)
	if !strings.Contains(sql, "transcript_coverage") {
		return nil, errors.New("unexpected query: " + sql)
	}
	id, _ := args[0].(pgtype.UUID)
	for i := range f.channels {
		if f.channels[i].id == id {
			return &fakeRows{rows: f.channels[i].videos}, nil
		}
	}
	return &fakeRows{}, nil
}

func (f *fakeDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	f.note(sql)
	switch {
	case strings.Contains(sql, "SKIP LOCKED"):
		return f.claim()
	case strings.Contains(sql, "video_transcripts"):
		n := f.countFor(args, true)
		if strings.Contains(sql, "FILTER") {
			return fakeRow{vals: []any{n, int64(0), n}}
		}
		return fakeRow{vals: []any{n}}
	case strings.Contains(sql, "live_chat"):
		return fakeRow{vals: []any{f.countFor(args, false)}}
	default:
		return fakeRow{err: errors.New("unexpected queryrow: " + sql)}
	}
}

func (f *fakeDB) claim() pgx.Row {
	best := -1
	for i := range f.channels {
		if f.channels[i].dirty == nil {
			continue
		}
		if best < 0 || f.channels[i].dirty.Before(*f.channels[best].dirty) {
			best = i
		}
	}
	if best < 0 {
		return fakeRow{err: pgx.ErrNoRows}
	}
	f.channels[best].dirty = nil
	f.claimed = append(f.claimed, f.channels[best].id)
	return fakeRow{vals: []any{f.channels[best].id}}
}

func (f *fakeDB) countFor(args []any, transcripts bool) int64 {
	id, _ := args[0].(pgtype.UUID)
	for i := range f.channels {
		if f.channels[i].id != id {
			continue
		}
		if transcripts {
			return f.channels[i].transcripts
		}
		return f.channels[i].chats
	}
	return 0
}

func (f *fakeDB) findExec(fragment string) *execCall {
	for i := range f.execs {
		if strings.Contains(f.execs[i].sql, fragment) {
			return &f.execs[i]
		}
	}
	return nil
}

func (f *fakeDB) countExec(fragment string) int {
	n := 0
	for _, e := range f.execs {
		if strings.Contains(e.sql, fragment) {
			n++
		}
	}
	return n
}

type fakeRow struct {
	vals []any
	err  error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return assignScan(dest, r.vals)
}

type fakeRows struct {
	rows   [][]any
	i      int
	cur    []any
	closed bool
}

func (r *fakeRows) Close()                                       { r.closed = true }
func (r *fakeRows) Err() error                                   { return nil }
func (r *fakeRows) CommandTag() pgconn.CommandTag                { return pgconn.NewCommandTag("") }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakeRows) Values() ([]any, error)                       { return r.cur, nil }
func (r *fakeRows) RawValues() [][]byte                          { return nil }
func (r *fakeRows) Conn() *pgx.Conn                              { return nil }
func (r *fakeRows) Next() bool {
	if r.closed || r.i >= len(r.rows) {
		r.closed = true
		return false
	}
	r.cur = r.rows[r.i]
	r.i++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	return assignScan(dest, r.cur)
}

func assignScan(dest []any, vals []any) error {
	if len(dest) != len(vals) {
		return errors.New("scan arity mismatch")
	}
	for i := range dest {
		if err := assignOne(dest[i], vals[i]); err != nil {
			return err
		}
	}
	return nil
}

func assignOne(dest, val any) error {
	switch d := dest.(type) {
	case *pgtype.UUID:
		id, ok := val.(pgtype.UUID)
		if !ok {
			return errors.New("uuid scan")
		}
		*d = id
	case *string:
		s, ok := val.(string)
		if !ok {
			return errors.New("string scan")
		}
		*d = s
	case *int64:
		n, ok := val.(int64)
		if !ok {
			return errors.New("int64 scan")
		}
		*d = n
	case **int64:
		if val == nil {
			*d = nil
			return nil
		}
		n, ok := val.(*int64)
		if !ok {
			return errors.New("*int64 scan")
		}
		*d = n
	case **int32:
		if val == nil {
			*d = nil
			return nil
		}
		n, ok := val.(*int32)
		if !ok {
			return errors.New("*int32 scan")
		}
		*d = n
	case *float64:
		n, ok := val.(float64)
		if !ok {
			return errors.New("float64 scan")
		}
		*d = n
	case *float32:
		switch n := val.(type) {
		case float32:
			*d = n
		case float64:
			*d = float32(n)
		default:
			return errors.New("float32 scan")
		}
	case *pgtype.Date:
		switch n := val.(type) {
		case pgtype.Date:
			*d = n
		case time.Time:
			*d = pgtype.Date{Time: n, Valid: true}
		case *time.Time:
			if n == nil {
				*d = pgtype.Date{}
				return nil
			}
			*d = pgtype.Date{Time: *n, Valid: true}
		default:
			return errors.New("date scan")
		}
	case **time.Time:
		if val == nil {
			*d = nil
			return nil
		}
		tm, ok := val.(*time.Time)
		if !ok {
			return errors.New("*time scan")
		}
		*d = tm
	default:
		return errors.New("unsupported scan dest")
	}
	return nil
}
