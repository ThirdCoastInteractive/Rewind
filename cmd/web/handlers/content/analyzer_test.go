package content

import (
	"os"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/analyze"
	"thirdcoast.systems/rewind/internal/cronspec"
)

func TestAnalyzerReadSQLDoesNotScanVideos(t *testing.T) {
	sqls := analyzerReadSQL()
	if len(sqls) == 0 {
		t.Fatal("analyzerReadSQL returned no statements")
	}
	joined := strings.Join(sqls, "\n")
	if !strings.Contains(joined, "channel_analyzer") || !strings.Contains(joined, "channel_count_weeks") {
		t.Fatalf("read SQL should hit the rollup tables:\n%s", joined)
	}
	if !strings.Contains(analyzerSelectSQL, "avail_public") || !strings.Contains(analyzerSelectSQL, "avail_members_only") || strings.Contains(analyzerSelectSQL, "availability_counts") {
		t.Fatalf("select SQL should read avail_* columns:\n%s", analyzerSelectSQL)
	}
	for _, sql := range sqls {
		upper := strings.ToUpper(sql)
		if strings.Contains(upper, "FROM VIDEOS") || strings.Contains(sql, "FROM videos") {
			t.Errorf("read SQL scans videos:\n%s", sql)
		}
		if strings.Contains(upper, "SUM(") {
			t.Errorf("read SQL aggregates with SUM(:\n%s", sql)
		}
	}
	keepSQL := analyzerKeepQuery(t)
	keep := strings.ToLower(keepSQL)
	if strings.Contains(keep, "download_jobs") {
		t.Fatalf("keep SQL mentions download_jobs:\n%s", keepSQL)
	}
	if !strings.Contains(keep, "watched_channels") {
		t.Fatal("keep SQL should write watched_channels")
	}
	if strings.Contains(strings.ToUpper(keepSQL), "FROM VIDEOS") || strings.Contains(strings.ToUpper(keepSQL), "SUM(") {
		t.Fatalf("keep SQL scans or aggregates:\n%s", keepSQL)
	}
}

func analyzerKeepQuery(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../../../internal/db/sql/queries/hand_cmd_web_handlers_content_analyzer.sql")
	if err != nil {
		t.Fatal(err)
	}
	const marker = "-- name: AnalyzerKeep :exec"
	text := string(b)
	i := strings.Index(text, marker)
	if i < 0 {
		t.Fatal("AnalyzerKeep query missing")
	}
	rest := text[i+len(marker):]
	if j := strings.Index(rest, "\n-- name:"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func TestAnalyzerCatalogCron(t *testing.T) {
	if err := cronspec.Validate(analyzerCatalogCron); err != nil {
		t.Fatal(err)
	}
}

func TestFormatCoverage(t *testing.T) {
	if got := formatCoverage(0, 0); got != "—" {
		t.Fatalf("empty coverage %q", got)
	}
	if got := formatCoverage(1.5, 3); got != "50%" {
		t.Fatalf("fraction coverage %q", got)
	}
	if got := formatCoverage(80, 2); got != "40.0" {
		t.Fatalf("already-scaled coverage %q", got)
	}
}

func TestParseLabeledCounts(t *testing.T) {
	months := sortCountsByLabel(parseLabeledCounts([]byte(`{"2024-03":2,"2024-01":5}`)))
	if len(months) != 2 || months[0].Label != "2024-01" || months[0].Value != 5 || months[1].Value != 2 {
		t.Fatalf("object months %#v", months)
	}
	fromArr := parseLabeledCounts([]byte(`[{"month":"2024-02","count":4}]`))
	if len(fromArr) != 1 || fromArr[0].Label != "2024-02" || fromArr[0].Value != 4 {
		t.Fatalf("array months %#v", fromArr)
	}
	avail := sortCountsByValueDesc(parseLabeledCounts([]byte(`{"premium_only":1,"public":9}`)))
	if len(avail) != 2 || avail[0].Label != "public" || avail[0].Value != 9 {
		t.Fatalf("availability %#v", avail)
	}
	if parseLabeledCounts(nil) != nil || parseLabeledCounts([]byte("null")) != nil {
		t.Fatal("empty json should not invent counts")
	}
	stored := parseLabeledCounts([]byte(`{"2026-06":{"video":2,"livestream":1,"short":4,"long_views":1000},"$in":{"video":9},"_count_job":{"state":"failed"},"2026-07":{"video":0,"livestream":0,"short":0}}`))
	if len(stored) != 2 {
		t.Fatalf("stored month object %#v", stored)
	}
	byLabel := map[string]int64{}
	for _, item := range stored {
		if strings.HasPrefix(item.Label, "$") || strings.HasPrefix(item.Label, "_") {
			t.Fatalf("operator became a month %#v", stored)
		}
		byLabel[item.Label] = item.Value
	}
	if byLabel["2026-06"] != 7 || byLabel["2026-07"] != 0 {
		t.Fatalf("counts %#v", byLabel)
	}
}

func TestDecodeAutopsy(t *testing.T) {
	status, signals := decodeAutopsy([]byte(`{"Status":"drifting","Signals":[{"Level":"warning","Format":"video","Text":"cadence dropped"}]}`))
	if status != "drifting" || len(signals) != 1 || signals[0] != (analyze.Signal{Level: "warning", Format: "video", Text: "cadence dropped"}) {
		t.Fatalf("autopsy %s %#v", status, signals)
	}
	status, signals = decodeAutopsy([]byte(`{"status":"dying","signals":[{"level":"bad","format":"","text":"collapsed"}]}`))
	if status != "dying" || len(signals) != 1 || signals[0].Level != "bad" || signals[0].Text != "collapsed" {
		t.Fatalf("lower autopsy %s %#v", status, signals)
	}
	status, signals = decodeAutopsy(nil)
	if status != "" || signals != nil {
		t.Fatalf("empty autopsy %s %#v", status, signals)
	}
}
