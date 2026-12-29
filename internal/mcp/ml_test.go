package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestMLQueueToolsOnMCPWire(t *testing.T) {
	ctx := context.Background()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerMLTools(srv, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "generic-agent", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, tool := range listed.Tools {
		names[tool.Name] = tool.Description
	}
	for _, name := range []string{
		"enqueue_context_windows", "enqueue_transcribe", "enqueue_speakers",
		"enqueue_audio_events", "enqueue_missing", "redo_transcript", "redo_context", "redo_audio", "list_ml_jobs",
		"set_ml_job_priority", "cancel_ml_job", "clear_ml_queue", "retry_ml_job",
		"release_parked_ml_jobs", "get_ml_job", "get_caption_import", "set_caption_import", "check_transcript_quality",
		"list_skip_sections", "skip_section", "remove_skip_section",
	} {
		if _, ok := names[name]; !ok {
			t.Fatalf("missing ML queue tool %s", name)
		}
	}
	got := names["get_ml_job"]
	if !strings.Contains(got, "lost") || !strings.Contains(got, "requeued") {
		t.Fatalf("get_ml_job description: %s", got)
	}
	var schema map[string]any
	for _, tool := range listed.Tools {
		if tool.Name != "get_ml_job" {
			continue
		}
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
	}
	props, _ := schema["properties"].(map[string]any)
	if _, ok := props["job_id"]; !ok {
		t.Fatalf("get_ml_job schema = %#v", schema)
	}
	list := names["list_ml_jobs"]
	for _, workflow := range plugin.MLWorkflows {
		if !strings.Contains(list, workflow.Kind) {
			t.Errorf("list_ml_jobs omits %s", workflow.Kind)
		}
	}
	if strings.Contains(list, "visual index) with priority") {
		t.Fatalf("stale list_ml_jobs description: %s", list)
	}
	if !strings.Contains(list, "Visual index is off") || !strings.Contains(list, "Started transcription jobs are claimed first") {
		t.Fatalf("list_ml_jobs description missing lanes: %s", list)
	}
}

func TestMLJobStatusTextLostOrRequeued(t *testing.T) {
	now := time.Date(2026, 10, 16, 22, 30, 0, 0, time.UTC)
	fresh := pgtype.Timestamptz{Time: now.Add(-time.Minute), Valid: true}
	stale := pgtype.Timestamptz{Time: now.Add(-db.MLLeaseTTL - time.Second), Valid: true}
	cases := []struct {
		name     string
		status   string
		err      string
		lockedBy string
		lockedAt pgtype.Timestamptz
		want     string
	}{
		{"fresh processing", "processing", "", "ml-host-diarize", fresh, "processing"},
		{"stale lease", "processing", "", "ml-host-diarize", stale, "lost"},
		{"no worker", "processing", "", "", fresh, "lost"},
		{"blocked requeue", "processing", db.MLJobLostNote, "ml-dead-diarize", fresh, "lost"},
		{"startup requeue", "queued", db.MLJobRequeuedNote, "", pgtype.Timestamptz{}, "requeued"},
		{"plain queued", "queued", "", "", pgtype.Timestamptz{}, "queued"},
		{"succeeded keeps stored status", "succeeded", db.MLJobRequeuedNote, "", fresh, "succeeded"},
	}
	for _, tc := range cases {
		if got := mlJobStatusText(tc.status, tc.err, tc.lockedBy, tc.lockedAt, now); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestReleaseParkedKind(t *testing.T) {
	for _, kind := range []string{"", "all", "  all  "} {
		got, err := releaseParkedKind(kind)
		if err != nil || got != "" {
			t.Fatalf("%q -> %q %v", kind, got, err)
		}
	}
	got, err := releaseParkedKind("audio_events")
	if err != nil || got != "audio_events" {
		t.Fatalf("got %q %v", got, err)
	}
	if _, err := releaseParkedKind("Audio Events"); err == nil {
		t.Fatal("accepted spaced kind")
	}
}

func TestMLJobFieldsCheckpointPercent(t *testing.T) {
	const checkpoint = `{"message":"Captions 0–300 of 3600","slice_start":0,"slice_end":300}`
	dur := int32(3600)
	created := time.Now().Add(-45 * time.Second).UTC().Truncate(time.Second)
	updated := created.Add(10 * time.Second)
	locked := created.Add(20 * time.Second)
	row := &db.ListRecentMLJobsRow{
		Kind:            "transcribe",
		Status:          "processing",
		Priority:        10,
		Attempts:        2,
		FailureCount:    4,
		LastError:       "timed out",
		CreatedAt:       pgtype.Timestamptz{Time: created, Valid: true},
		UpdatedAt:       pgtype.Timestamptz{Time: updated, Valid: true},
		LockedAt:        pgtype.Timestamptz{Time: locked, Valid: true},
		Checkpoint:      []byte(checkpoint),
		DurationSeconds: &dur,
		VideoTitle:      "Show",
	}
	got := mlRecentJobView(row)
	if got["percent"] != 8 {
		t.Fatalf("percent = %#v, want 8", got["percent"])
	}
	if got["message"] != "Captions 0–300 of 3600" {
		t.Fatalf("message = %#v", got["message"])
	}
	if got["failure_count"] != 4 {
		t.Fatalf("failure_count = %#v", got["failure_count"])
	}
	age, ok := got["age_s"].(int)
	if !ok || age < 0 {
		t.Fatalf("age_s = %#v", got["age_s"])
	}
	if got["created_at"] != created.Format(time.RFC3339) {
		t.Fatalf("created_at = %#v", got["created_at"])
	}
	if got["updated_at"] != updated.Format(time.RFC3339) {
		t.Fatalf("updated_at = %#v", got["updated_at"])
	}
	if got["locked_at"] != locked.Format(time.RFC3339) {
		t.Fatalf("locked_at = %#v", got["locked_at"])
	}
	if _, ok := got["retry_at"]; ok {
		t.Fatal("null retry_at was included")
	}
	if got["last_error"] != "timed out" {
		t.Fatalf("last_error = %#v", got["last_error"])
	}
	if got["title"] != "Show" {
		t.Fatalf("title = %#v", got["title"])
	}

	row.Checkpoint = nil
	row.LastError = ""
	got = mlRecentJobView(row)
	if _, ok := got["percent"]; ok {
		t.Fatal("percent without checkpoint")
	}
	if _, ok := got["message"]; ok {
		t.Fatal("message without checkpoint")
	}
	if _, ok := got["last_error"]; ok {
		t.Fatal("empty last_error was included")
	}
	if got["failure_count"] != 4 {
		t.Fatalf("failure_count = %#v", got["failure_count"])
	}

	row.Checkpoint = []byte(checkpoint)
	row.DurationSeconds = nil
	got = mlRecentJobView(row)
	if _, ok := got["percent"]; ok {
		t.Fatal("percent without duration")
	}
	if got["message"] != "Captions 0–300 of 3600" {
		t.Fatalf("message = %#v", got["message"])
	}
	row.DurationSeconds = &dur
	row.Checkpoint = []byte(`{"slice_end":300}`)
	got = mlRecentJobView(row)
	if got["percent"] != 8 {
		t.Fatalf("legacy checkpoint percent = %#v, want 8", got["percent"])
	}
	row.Checkpoint = []byte(`{"slice_end":300,"device":"cuda","rtf":12.5}`)
	got = mlRecentJobView(row)
	if got["percent"] != 8 || got["device"] != "cuda" || got["rtf"] != float64(12.5) {
		t.Fatalf("legacy device checkpoint fields = %#v, want percent 8 with device and rtf", got)
	}

	queue := &db.ListMLQueueRow{
		Kind:         "transcribe",
		Status:       "processing",
		FailureCount: 1,
		CreatedAt:    pgtype.Timestamptz{Time: created, Valid: true},
		UpdatedAt:    pgtype.Timestamptz{},
		Checkpoint:   []byte(checkpoint),
		VideoTitle:   "Queue",
	}
	got = mlQueueRowView(queue, 50)
	if _, ok := got["percent"]; ok {
		t.Fatal("queue row invented a duration")
	}
	if got["message"] != "Captions 0–300 of 3600" {
		t.Fatalf("queue message = %#v", got["message"])
	}
	if _, ok := got["updated_at"]; ok {
		t.Fatal("zero updated_at was included")
	}
	if _, ok := got["locked_at"]; ok {
		t.Fatal("null locked_at was included")
	}
	age, ok = got["age_s"].(int)
	if !ok || age < 0 {
		t.Fatalf("queue age_s = %#v", got["age_s"])
	}
}

func TestMLTranscribeMetricsClampPercent(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  float64
	}{{`{"percent":-1}`, 0}, {`{"percent":150}`, 100}} {
		fields, ok := mlTranscribeMetrics([]byte(tc.value))
		if !ok || fields.Percent != tc.want {
			t.Errorf("mlTranscribeMetrics(%s) = %#v, %v", tc.value, fields, ok)
		}
	}
	if _, ok := mlTranscribeMetrics([]byte(`{"message":"legacy","slice_end":300}`)); ok {
		t.Fatal("legacy checkpoint was mistaken for slice metrics")
	}
}

func TestMLJobFieldsTranscribeCheckpointMetrics(t *testing.T) {
	row := &db.ListRecentMLJobsRow{
		Kind:         "transcribe",
		FailureCount: 3,
		Checkpoint:   []byte(`{"slices_done":4,"slices_total":10,"percent":40,"device":"cuda","rtf":12.5}`),
	}
	got := mlRecentJobView(row)
	for key, want := range map[string]any{
		"slices_done":   4,
		"slices_total":  10,
		"percent":       float64(40),
		"device":        "cuda",
		"rtf":           float64(12.5),
		"failure_count": 3,
	} {
		if got[key] != want {
			t.Errorf("%s = %#v, want %#v", key, got[key], want)
		}
	}
}
