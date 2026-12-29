package mcp

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/youtube"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestCheckExportCensorRequiresExportID(t *testing.T) {
	_, _, err := checkExportCensor(nil)(context.Background(), nil, &exportCensorArgs{})
	if err == nil || !strings.Contains(err.Error(), "export_id") {
		t.Fatalf("err=%v", err)
	}
	_, _, err = checkExportCensor(nil)(context.Background(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "export_id") {
		t.Fatalf("nil err=%v", err)
	}
}

func TestCheckExportCensorUnknownExport(t *testing.T) {
	ctx := withToken(context.Background(), &db.APIToken{
		UserID: pgtype.UUID{Bytes: uuid.MustParse("44444444-4444-4444-4444-444444444444"), Valid: true},
		Scopes: []string{"mcp:read"},
	})
	_, _, err := checkExportCensor(nil)(ctx, nil, &exportCensorArgs{ExportID: "00000000-0000-4000-8000-000000000000"})
	if !errors.Is(err, errNotFound) {
		t.Fatalf("err=%v", err)
	}
}

func TestCheckExportCensorRegistersReadOnly(t *testing.T) {
	srv := newServer(nil)
	names := listedToolDescriptions(t, srv)
	desc := names["check_export_censor"]
	if !strings.Contains(desc, "export_id") || !strings.Contains(desc, "unknown") || !strings.Contains(desc, "not found") || strings.Contains(desc, "dry_run") {
		t.Fatalf("description %q", desc)
	}
	if !strings.Contains(names["censor_recheck_exports"], "needs_reexport") || !strings.Contains(names["censor_recheck_exports"], "dry_run") {
		t.Fatalf("recheck %q", names["censor_recheck_exports"])
	}
	reexport := names["censor_reexport"]
	if !strings.Contains(reexport, "Default priority 500") || !strings.Contains(reexport, "1 = top") || strings.Contains(strings.ToLower(reexport), "fallback") {
		t.Fatalf("reexport %q", reexport)
	}
}

func TestStoredExportCensorReturnsFixtureAndRevision(t *testing.T) {
	raw := []byte(`{"status":"ok","enabled":true,"mode":"silence","pad_ms":150,"spans":[{"start":1.5,"end":2,"word":"damn"}],"failed_words":[{"word":"nope"}],"extra":"kept"}`)
	got := storedExportCensor(raw, 7)
	if got["status"] != "failed" || got["mode"] != "silence" || got["extra"] != "kept" || got["enabled"] != true || got["revision"] != int64(7) || got["span_timebase"] != "unknown" {
		t.Fatalf("%#v", got)
	}
	pad, ok := got["pad_ms"].(float64)
	if !ok || pad != 150 {
		t.Fatalf("pad %#v", got["pad_ms"])
	}
	spans, ok := got["spans"].([]any)
	if !ok || len(spans) != 1 {
		t.Fatalf("spans %#v", got["spans"])
	}
	failed, ok := got["failed_words"].([]any)
	if !ok || len(failed) != 1 {
		t.Fatalf("failed %#v", got["failed_words"])
	}
}

func TestStoredExportCensorGapIsIncomplete(t *testing.T) {
	raw := []byte(`{"status":"ok","enabled":true,"span_timebase":"export","words_flagged":20,"words_aligned":18,"fallback_words":["fucking"]}`)
	got := storedExportCensor(raw, 6)
	if got["status"] != "incomplete" || got["revision"] != int64(6) {
		t.Fatalf("%#v", got)
	}
	short := storedExportCensor([]byte(`{"status":"ok","words_flagged":48,"words_aligned":47}`), 3)
	if short["status"] != "incomplete" {
		t.Fatalf("%#v", short)
	}
	needs, reason := censor.NeedsReexport(raw)
	if !needs || reason != "incomplete" {
		t.Fatalf("recheck needs=%v reason=%s", needs, reason)
	}
	if err := youtube.ValidateCensorEvidence(raw); err == nil {
		t.Fatal("publish accepted stored gap words")
	}
}

func TestCensorToolsRejectFalseAudioSuccess(t *testing.T) {
	for _, tc := range []struct{ report, issue string }{
		{"", "incomplete"},
		{`,"audio_verification":{"status":"failed","required_spans":2,"checked_spans":1}`, "failed"},
		{`,"audio_verification":{"status":"passed","required_spans":1,"checked_spans":1}`, "incomplete"},
		{`,"audio_verification":{"status":"passed","required_spans":2,"checked_spans":2}`, ""},
	} {
		raw := []byte(`{"enabled":true,"mode":"silence","status":"ok","span_timebase":"export","words_flagged":1,"words_aligned":1,"spans":[{}],"manual_spans":[{}]` + tc.report + "}")
		got := storedExportCensor(raw, 1)
		needs, reason := censor.NeedsReexport(raw)
		err := youtube.ValidateCensorEvidence(raw)
		want := tc.issue
		if want == "" {
			want = "ok"
		}
		if got["status"] != want || needs != (tc.issue != "") || reason != tc.issue || (err != nil) != needs {
			t.Fatalf("want %s, got %+v recheck %t %s publish %v", want, got, needs, reason, err)
		}
	}
}

func TestLiveAudioCheckUsesFrozenManualRange(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	path := filepath.Join(t.TempDir(), "test.wav")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=900:duration=2", path).CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	file := exportAudioFile{path: path, options: []byte(`{"scope":"range","start_us":4000000,"end_us":6000000,"censor":{"enabled":true,"mode":"silence"}}`), marks: []byte(`[{"start_us":1000000,"end_us":1500000},{"start_us":4400000,"end_us":4800000}]`)}
	raw := []byte(`{"mode":"silence","span_timebase":"export","spans":[]}`)
	a := file.verify(context.Background(), raw)
	if a.Status != "failed" || a.Required != 1 || len(a.Failures) != 2 || a.Failures[0].Start != .4 || a.Failures[0].End != .8 {
		t.Fatalf("check %+v", a)
	}
	file.path += ".missing"
	if file.verify(context.Background(), raw).Status != "unchecked" {
		t.Fatal("claimed to verify missing file")
	}
}

func TestStoredExportCensorPreservesKnownSpanTimebase(t *testing.T) {
	got := storedExportCensor([]byte(`{"status":"ok","span_timebase":"export"}`), 3)
	if got["span_timebase"] != "export" {
		t.Fatalf("span_timebase=%v", got["span_timebase"])
	}
}

func TestStoredExportCensorEmptyIsUnknown(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte("null"), []byte(""), []byte("  "), []byte("{}")} {
		got := storedExportCensor(raw, 3)
		if got["status"] != "unknown" || got["revision"] != int64(3) {
			t.Fatalf("%s %#v", raw, got)
		}
	}
}

func TestExportCensorReportDuringRetry(t *testing.T) {
	for _, status := range []string{"processing", "queued"} {
		for _, old := range []string{"failed", "ok", "disabled"} {
			body := exportCensorReport([]byte(`{"status":"`+old+`","words_flagged":29}`), 5, status)
			if body["status"] != "pending" || body["export_status"] != status || body["words_flagged"] != nil {
				t.Fatalf("%s after %s: %#v", status, old, body)
			}
		}
	}
}
