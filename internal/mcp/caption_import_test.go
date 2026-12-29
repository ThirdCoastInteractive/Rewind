package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestCaptionImportSchemaAndSwitch(t *testing.T) {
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
	var setSchema, qualitySchema map[string]any
	for _, tool := range listed.Tools {
		body, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var schema map[string]any
		if err = json.Unmarshal(body, &schema); err != nil {
			t.Fatal(err)
		}
		switch tool.Name {
		case "set_caption_import":
			setSchema = schema
			if !strings.Contains(tool.Description, "dry_run") || !strings.Contains(tool.Description, "mcp:write") {
				t.Fatal(tool.Description)
			}
		case "get_caption_import":
			if !strings.Contains(tool.Description, "Read") {
				t.Fatal(tool.Description)
			}
		case "check_transcript_quality":
			qualitySchema = schema
			if strings.Contains(tool.Description, "mcp:write") {
				t.Fatal("quality tool is not read-only")
			}
		}
	}
	if setSchema == nil || qualitySchema == nil {
		t.Fatal("caption tools were not registered")
	}
	required := map[string]bool{}
	if values, ok := setSchema["required"].([]any); ok {
		for _, value := range values {
			required[fmtString(value)] = true
		}
	}
	if !required["enabled"] || required["dry_run"] {
		t.Fatalf("set schema required=%v", setSchema["required"])
	}
	qualityRequired := map[string]bool{}
	if values, ok := qualitySchema["required"].([]any); ok {
		for _, value := range values {
			qualityRequired[fmtString(value)] = true
		}
	}
	if qualityRequired["video_id"] {
		t.Fatalf("video_id required: %v", qualitySchema["required"])
	}

	if _, _, err = checkTranscriptQuality(nil)(context.Background(), nil, &checkTranscriptQualityArgs{}); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatal(err)
	}
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	t.Setenv(ingest.DisableCatchupCaptionImportEnv, "1")
	res, _, err := getCaptionImport(nil)(read, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := toolObject(t, res)
	if got["enabled"] != false || got["source"] != "env" {
		t.Fatalf("get env: %v", got)
	}
	write := dryRunWriteCtx()
	res, _, err = setCaptionImport(nil)(write, nil, &setCaptionImportArgs{Enabled: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	got = toolObject(t, res)
	if got["enabled"] != false || got["source"] != "env" {
		t.Fatalf("set dry_run env: %v", got)
	}
	t.Setenv(ingest.DisableCatchupCaptionImportEnv, "")
	enabled, source := captionImportFromSettings("", nil)
	if enabled || source != "default" {
		t.Fatalf("default %v %s", enabled, source)
	}
	enabled, source = captionImportFromSettings("", []*db.RuntimeSetting{{Key: ingest.CatchupCaptionImportKey, Value: []byte(`true`)}})
	if !enabled || source != "setting" {
		t.Fatalf("setting %v %s", enabled, source)
	}
}

func TestForceWhisperJobAndRedo(t *testing.T) {
	job, err := buildTranscribeJob(&transcribeArgs{VideoID: dryRunVideoID, Source: "whisper"}, "full", nil, nil)
	if err != nil || job.Priority != 160 || job.PromptVersion != transcription.ReplacePromptVersion {
		t.Fatalf("%+v %v", job, err)
	}
	priority := int32(40)
	job, err = buildTranscribeJob(&transcribeArgs{VideoID: dryRunVideoID, ForceWhisper: true, Priority: &priority}, "full", nil, nil)
	if err != nil || job.Priority != 40 || job.PromptVersion != transcription.ReplacePromptVersion {
		t.Fatalf("alias %+v %v", job, err)
	}
	job, err = buildTranscribeJob(&transcribeArgs{VideoID: dryRunVideoID, Priority: &priority}, "full", nil, nil)
	if err != nil || job.Priority != 10 || job.PromptVersion != "asr-v1" {
		t.Fatalf("plain %+v %v", job, err)
	}
	bad := int32(0)
	if _, err = buildTranscribeJob(&transcribeArgs{VideoID: dryRunVideoID, Source: "Whisper", Priority: &bad}, "full", nil, nil); err == nil {
		t.Fatal("accepted priority 0")
	}

	ctx := dryRunWriteCtx()
	id, err := parseUUID(dryRunVideoID)
	if err != nil {
		t.Fatal(err)
	}
	var queued plugin.Job
	load := func(context.Context, pgtype.UUID) (*db.Video, error) {
		return &db.Video{ID: id, Media: "video"}, nil
	}
	enqueue := func(_ context.Context, job plugin.Job) (string, error) {
		queued = job
		return "job-1", nil
	}
	res, _, err := runEnqueueTranscribe(nil, load, enqueue)(ctx, nil, &transcribeArgs{VideoID: dryRunVideoID, Source: "whisper"})
	if err != nil || queued.PromptVersion != transcription.ReplacePromptVersion || queued.Priority != 160 {
		t.Fatalf("enqueue %v %+v", err, queued)
	}
	if toolObject(t, res)["status"] != "queued" {
		t.Fatalf("%v", toolObject(t, res))
	}
	queued = plugin.Job{}
	res, _, err = runRedoTranscript(nil, load, enqueue)(ctx, nil, &redoAnalysisArgs{VideoID: dryRunVideoID, ForceWhisper: true})
	if err != nil || queued.PromptVersion != transcription.ReplacePromptVersion || queued.Priority != 160 || queued.Kind != plugin.KindTranscribe {
		t.Fatalf("redo %v %+v", err, queued)
	}
	if toolObject(t, res)["status"] != "queued" {
		t.Fatalf("%v", toolObject(t, res))
	}
}

func fmtString(v any) string {
	s, _ := v.(string)
	return s
}
