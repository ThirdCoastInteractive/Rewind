package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

var errNotFound = errors.New("not found")

type exportCensorArgs struct {
	VerifyAudio bool   `json:"verify_audio,omitempty" jsonschema:"Decode a ready export now to check silence and tone on both audio channels. May take several minutes. Read-only."`
	ExportID    string `json:"export_id" jsonschema:"Stitch export job id. Required."`
}

func registerExportCensorTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "check_export_censor",
		Description: "Read stored timing and rendered audio checks for one Stitch export. export_id is required. Inspect audio_verification.status and failures for the affected export times and channels, plus spans, manual_spans, unaligned_words, unconfirmed_words and failed_words. Unconfirmed words used native times after source verification could not confirm them. Missing audio_verification means the file was not checked. Set verify_audio to true for a fresh live_audio_verification of the ready file. It does not update saved evidence or publish eligibility. Queued or processing exports return pending. Finished exports without evidence return unknown. An inaccessible export returns not found.",
	}, checkExportCensor(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "censor_recheck_exports",
		Description: "Read-only report for the latest finished export of each Stitch project. needs_reexport and reason come from the stored censor_result. needs_reexport_only defaults to false; when true, rows that do not need a re-export are omitted. since keeps a project only when that latest finished_at is on or after the date. dry_run defaults to true and writes nothing. project_ids is optional.",
	}, censorRecheckExports(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "censor_reexport",
		Description: "Queue a fresh export of each project's current revision with censor turned on. Default priority 500. Lower number renders first: 1 = top, 900 = bottom. dry_run defaults to true and writes nothing. Returns queued export ids, the priority stored on each new stitch job, and one results row per project. A project that cannot be queued is a row with its error. Other projects in the same call are still queued. Requires mcp:write when dry_run is false.",
	}, censorReexport(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "inspect_transcript_word_timings",
		Description: "Read stored cues and word start/end times for every transcript language on one archived video. Reports whether each transcript has missing or invalid word timing coverage. Does not edit transcript data or queue work.",
	}, inspectTranscriptWordTimings(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "repair_transcript_words",
		Description: "Report spoken cues that need word timings for one archived video, or every such video when all is true (administrator only). A cue needs work when it has no valid word time, or when a flagged token in the cue text has no matching timed word. dry_run defaults to true. Set dry_run false to queue repair of missing word times for playable, closed sources. This check does not queue Whisper.",
	}, repairTranscriptWords(dbc))
}

func checkExportCensor(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *exportCensorArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *exportCensorArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil || strings.TrimSpace(in.ExportID) == "" {
			return nil, nil, fmt.Errorf("export_id is required")
		}
		id, err := parseUUID(in.ExportID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid export_id")
		}
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		var file exportAudioFile
		raw, revision, exportStatus, err := loadStoredExportCensor(ctx, dbc, tokenFrom(ctx).UserID, id, in.VerifyAudio, &file)
		if err != nil {
			return nil, nil, err
		}
		body := exportCensorReport(raw, revision, exportStatus)
		body["export_id"] = uuidString(id)
		if in.VerifyAudio && exportStatus == "ready" && body["enabled"] == true {
			check := file.verify(ctx, raw)
			body["live_audio_verification"] = check
			if check.Status == "failed" {
				body["status"] = "failed"
			} else if check.Status != "passed" && body["status"] == "ok" {
				body["status"] = "incomplete"
			}
		}
		return jsonResult(body)
	}
}

// All file inputs come from the same access-checked export row, never from
// a client-supplied path or the current (possibly edited) project.
type exportAudioFile struct {
	path           string
	options, marks []byte
}

func (file exportAudioFile) verify(ctx context.Context, raw []byte) censor.AudioVerification {
	var v struct {
		Spans    []censor.Span `json:"spans"`
		Manual   []censor.Span `json:"manual_spans"`
		Timebase string        `json:"span_timebase"`
		Mode     string        `json:"mode"`
	}
	var opts stitch.RenderOptions
	unavailable := censor.AudioVerification{Status: "unchecked", Method: censor.AudioVerificationMethod, Reason: "missing file or export timing evidence"}
	if json.Unmarshal(raw, &v) != nil || v.Timebase != "export" || v.Spans == nil || json.Unmarshal(file.options, &opts) != nil || opts.Censor == nil || !opts.Censor.Enabled || opts.Censor.Mode != v.Mode {
		return unavailable
	}
	if _, ok := stitchExportFileSize(file.path); !ok {
		return unavailable
	}
	if v.Manual == nil && len(file.marks) > 0 {
		var marks []stitch.CensorMark
		if json.Unmarshal(file.marks, &marks) != nil {
			return unavailable
		}
		for _, m := range marks {
			a, b := m.StartUS, m.EndUS
			if opts.Scope == "range" {
				a = max(a, opts.StartUS) - opts.StartUS
				b = min(b, opts.EndUS) - opts.StartUS
			}
			if b > a {
				v.Manual = append(v.Manual, censor.Span{Start: float64(a) / 1e6, End: float64(b) / 1e6, Word: m.Label})
			}
		}
	}
	return censor.VerifyRenderedAudio(ctx, file.path, append(v.Spans, v.Manual...), *opts.Censor)
}

func exportCensorReport(raw []byte, revision int64, exportStatus string) map[string]any {
	// A retry reuses its row. Its old evidence describes a different attempt.
	if exportStatus == "queued" || exportStatus == "processing" {
		return map[string]any{"status": "pending", "export_status": exportStatus, "revision": revision, "span_timebase": "unknown"}
	}
	out := storedExportCensor(raw, revision)
	out["export_status"] = exportStatus
	return out
}

// storedExportCensor returns the stored censor_result object plus the project revision.
// A missing or null result is status unknown.
func storedExportCensor(raw []byte, revision int64) map[string]any {
	out := map[string]any{}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var obj map[string]any
		if json.Unmarshal(trimmed, &obj) == nil && obj != nil {
			out = obj
		}
	}
	status, _ := out["status"].(string)
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "" {
		out["status"] = "unknown"
		status = "unknown"
	}
	if timebase, _ := out["span_timebase"].(string); strings.TrimSpace(timebase) == "" {
		out["span_timebase"] = "unknown"
	}
	if status != "disabled" && status != "unknown" {
		timing, audio := storedCensorEvidenceStatus(out), censor.StoredAudioStatus(raw)
		switch {
		case status == "failed" || timing == "failed" || audio == "failed":
			out["status"] = "failed"
		case timing == "incomplete" || audio == "incomplete":
			out["status"] = "incomplete"
		}
	}
	out["revision"] = revision
	return out
}

// storedCensorEvidenceStatus refuses a stored "ok" when the row still has
// failed words, words beeped without a word time, or fewer alignments than flags.
func storedCensorEvidenceStatus(obj map[string]any) string {
	failedN := arrayLen(obj["failed_words"])
	gapN := arrayLen(obj["fallback_words"])
	flagged, _ := numberField(obj, "words_flagged")
	aligned, alignedOK := numberField(obj, "words_aligned")
	switch {
	case failedN > 0:
		return "failed"
	case gapN > 0 || (alignedOK && flagged > aligned):
		return "incomplete"
	default:
		return ""
	}
}

func arrayLen(v any) int {
	switch items := v.(type) {
	case []any:
		return len(items)
	default:
		return 0
	}
}

const exportCensorLookupSQL = `
SELECT j.status, COALESCE(j.project_revision, 0), j.censor_result,
       CASE WHEN $3::boolean THEN j.file_path ELSE '' END,
       CASE WHEN $3::boolean THEN j.render_options END,
       CASE WHEN $3::boolean THEN j.document_snapshot->'document'->'censor_marks' END
FROM stitch_jobs j
JOIN stitch_projects p ON p.id = j.project_id
WHERE j.id = $1
  AND (
        p.created_by = $2
        OR j.created_by = $2
        OR EXISTS (
            SELECT 1 FROM stitch_project_grants g
            WHERE g.project_id = p.id AND g.user_id = $2 AND g.role = 'editor'
        )
        OR EXISTS (SELECT 1 FROM users u WHERE u.id = $2 AND u.role = 'admin')
  )`

const exportCensorLookupNoColumnSQL = `
SELECT j.status, COALESCE(j.project_revision, 0), NULL::jsonb, CASE WHEN $3::boolean THEN j.file_path ELSE '' END, NULL::jsonb, NULL::jsonb
FROM stitch_jobs j
JOIN stitch_projects p ON p.id = j.project_id
WHERE j.id = $1
  AND (
        p.created_by = $2
        OR j.created_by = $2
        OR EXISTS (
            SELECT 1 FROM stitch_project_grants g
            WHERE g.project_id = p.id AND g.user_id = $2 AND g.role = 'editor'
        )
        OR EXISTS (SELECT 1 FROM users u WHERE u.id = $2 AND u.role = 'admin')
  )`

func loadStoredExportCensor(ctx context.Context, dbc *db.DatabaseConnection, viewer, id pgtype.UUID, verify bool, file *exportAudioFile) ([]byte, int64, string, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, 0, "", errNotFound
	}
	raw, revision, status, err := scanStoredExportCensor(ctx, dbc, exportCensorLookupSQL, id, viewer, verify, file)
	if err != nil && missingCensorColumn(err) {
		return scanStoredExportCensor(ctx, dbc, exportCensorLookupNoColumnSQL, id, viewer, false, file)
	}
	return raw, revision, status, err
}

func scanStoredExportCensor(ctx context.Context, dbc *db.DatabaseConnection, query string, id, viewer pgtype.UUID, verify bool, file *exportAudioFile) ([]byte, int64, string, error) {
	var status string
	var revision int64
	var raw []byte
	err := dbc.QueryRow(ctx, query, id, viewer, verify).Scan(&status, &revision, &raw, &file.path, &file.options, &file.marks)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, "", errNotFound
	}
	if err != nil {
		return nil, 0, "", err
	}
	return raw, revision, status, nil
}
