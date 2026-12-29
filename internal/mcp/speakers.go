package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/people"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/captions"
)

// speakerAutoFloor is the lowest automatic match kept when reliable filtering is on.
const speakerAutoFloor = 0.5

const speakerReadOnly = "Read-only speaker diarization, not proof of identity."

// No generated query lists current speaker identities for one creator.
const creatorSpeakersSQL = `
SELECT i.video_id, i.speaker,
       COALESCE(
           NULLIF(btrim(i.display_name), ''),
           NULLIF(btrim(pe.name), ''),
           NULLIF(btrim(c.name), ''),
           NULLIF(btrim(w.title), ''),
           ''
       ) AS person,
       COALESCE(i.creator_id, pe.creator_id, $1::uuid) AS creator_id,
       i.person_id
FROM video_speaker_identities i
JOIN speaker_turns st
  ON st.video_id = i.video_id
 AND st.source_fingerprint = i.source_fingerprint
 AND st.turn_hash = i.turn_hash
JOIN videos v ON v.id = i.video_id
LEFT JOIN people pe ON pe.id = i.person_id
LEFT JOIN creators c ON c.id = i.creator_id
LEFT JOIN wiki_pages w
  ON w.tenant_id = i.wiki_tenant_id
 AND w.tree = i.wiki_tree
 AND w.slug = i.wiki_slug
WHERE (
      i.creator_id = $1
   OR pe.creator_id = $1
   OR EXISTS (
        SELECT 1 FROM person_shows h
        WHERE h.show_creator_id = $1 AND h.person_id = i.person_id
      )
  )
  AND ($2::uuid IS NULL OR v.tenant_id = $2)
ORDER BY v.upload_date NULLS LAST, i.video_id, i.speaker
`

func registerSpeakerTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_speaker_turns",
		Description: "List diarized speaker turns for one video. When end is greater than start, keep turns that overlap that range; otherwise return every turn. reliable_only defaults to false. Set it true to drop a turn with no stored name, a name equal to the raw speaker label, or an automatic match below 0.5. " + speakerReadOnly,
	}, getSpeakerTurns(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_speaker_tags",
		Description: "List stored speaker name tags for one video: speaker label, person, creator, and confidence. " + speakerReadOnly,
	}, listSpeakerTags(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_creator_speakers",
		Description: "List speaker name tags for one creator across videos so a host can be lined up from night to night. " + speakerReadOnly,
	}, listCreatorSpeakers(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "enqueue_speaker_turns",
		Description: "Queue speaker diarization for one archived video by the existing diarize enqueue (kind diarize). Does not rewrite speaker matching. Returns queued true only when a diarize job id exists (status queued or already_queued); otherwise queued is false and reason says why. already_present means current turns already describe this file. Requires mcp:write. dry_run checks the same preconditions and does not write. Diarization is not proof of identity.",
	}, enqueueSpeakerTurns(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "tag_person",
		Description: "Store the name a person gives for one current speaker label on one video. Pass person_id or name. An exact display name or alias match stores that person_id and the person's display name. Several matches return candidates and write nothing. No match stores the typed name. Does not create a person. Uses the saved diarization version. Does not infer a person from a face, costume, or title. Requires mcp:write. dry_run checks the same preconditions and does not write. A stored name is not proof of identity.",
	}, tagPerson(dbc))
}

type speakerTurnArgs struct {
	VideoID      string  `json:"video_id" jsonschema:"Video UUID"`
	Start        jsnum.F `json:"start,omitempty" jsonschema:"Range start in seconds. Used only when end is greater than start."`
	End          jsnum.F `json:"end,omitempty" jsonschema:"Range end in seconds. Used only when greater than start."`
	ReliableOnly *bool   `json:"reliable_only,omitempty" jsonschema:"Drop turns with no real name or an automatic match below 0.5. Default false."`
}

type speakerVideoArgs struct {
	VideoID string `json:"video_id" jsonschema:"Video UUID"`
}

type enqueueMediaArgs struct {
	VideoID string `json:"video_id" jsonschema:"Video UUID"`
	DryRun  bool   `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

type creatorSpeakerArgs struct {
	CreatorID string `json:"creator_id" jsonschema:"Creator UUID"`
}

type speakerTurnView struct {
	Pooled     bool    `json:"pooled,omitempty"`
	Start      float64 `json:"start"`
	End        float64 `json:"end"`
	SpeakerID  string  `json:"speaker_id"`
	Person     string  `json:"person"`
	CreatorID  string  `json:"creator_id"`
	Confidence float64 `json:"confidence"`
}

type speakerTagView struct {
	SpeakerID  string  `json:"speaker_id"`
	Person     string  `json:"person"`
	CreatorID  string  `json:"creator_id"`
	Confidence float64 `json:"confidence"`
}

type creatorSpeakerTag struct {
	VideoID    string  `json:"video_id"`
	SpeakerID  string  `json:"speaker_id"`
	Person     string  `json:"person"`
	CreatorID  string  `json:"creator_id"`
	Confidence float64 `json:"confidence"`
}

type speakerTranscriptCue = transcriptCueOut

type transcriptActivity struct {
	Start     float64 `json:"start"`
	End       float64 `json:"end"`
	SpeakerID string  `json:"speaker_id"`
	Person    string  `json:"person"`
}

type transcriptSpeechSpan struct {
	Start     float64 `json:"start"`
	End       float64 `json:"end"`
	Text      string  `json:"text"`
	SpeakerID string  `json:"speaker_id"`
	Person    string  `json:"person"`
}

func getSpeakerTurns(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *speakerTurnArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *speakerTurnArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireSpeakerDB(dbc); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		if err = requireWorkspaceVideo(ctx, q, id); err != nil {
			return nil, nil, err
		}
		video, err := q.GetVideoByID(ctx, id)
		if err = requireSpeakerVideo(video, err); err != nil {
			return nil, nil, err
		}
		row, err := q.GetSpeakerTurns(ctx, id)
		_, usable, err := speakerTurnsStored(row, err)
		if err != nil {
			return nil, nil, err
		}
		jobs, err := q.ListMLJobsForVideo(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		keepReliable := reliableOnly(args.ReliableOnly)
		turns := []speakerTurnView{}
		dropped := 0
		if usable {
			state, loadErr := speakeridentity.LoadForTranscript(ctx, q, id)
			var names map[string]people.PersonNames
			if loadErr == nil {
				names, loadErr = speakerNamesFor(ctx, dbc, state.Identities)
			}
			turns, dropped, loadErr = speakerTurnsFromLoad(state, loadErr, row.Turns, float64(args.Start), float64(args.End), keepReliable, names)
			if loadErr != nil {
				return nil, nil, loadErr
			}
		}
		ready := speakerReadinessFromJobs(jobs)
		out := map[string]any{
			"video_id":      uuidString(id),
			"status":        speakerTurnStatus(usable, len(turns), latestDiarizeJobStatus(jobs)),
			"job_id":        ready["job_id"],
			"error":         ready["error"],
			"failed_at":     ready["failed_at"],
			"turns":         turns,
			"dropped_count": dropped,
		}
		if note := speakerTurnsDropNote(keepReliable, len(turns), dropped); note != "" {
			out["note"] = note
		}
		return jsonResult(out)
	}
}

func enqueueSpeakerTurns(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *enqueueMediaArgs) (*mcpsdk.CallToolResult, any, error) {
	return runEnqueueSpeakerTurns(dbc, nil, nil, nil)
}

func runEnqueueSpeakerTurns(dbc *db.DatabaseConnection, video func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error), turns func(context.Context, *db.Queries, pgtype.UUID) (*db.GetSpeakerTurnsRow, error), enqueue func(context.Context, *db.Queries, pgtype.UUID, string) error) func(context.Context, *mcpsdk.CallToolRequest, *enqueueMediaArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *enqueueMediaArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireSpeakerDB(dbc); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		if err = requireWorkspaceVideo(ctx, q, id); err != nil {
			return nil, nil, err
		}
		if !diarize.Enabled(ctx) {
			return nil, nil, fmt.Errorf("speaker detection is turned off")
		}
		if video == nil {
			video = func(ctx context.Context, q *db.Queries, id pgtype.UUID) (*db.Video, error) {
				return q.GetVideoByID(ctx, id)
			}
		}
		if turns == nil {
			turns = func(ctx context.Context, q *db.Queries, id pgtype.UUID) (*db.GetSpeakerTurnsRow, error) {
				return q.GetSpeakerTurns(ctx, id)
			}
		}
		loaded, err := video(ctx, q, id)
		if err != nil {
			if isNoRows(err) {
				return nil, nil, fmt.Errorf("video not found")
			}
			return nil, nil, err
		}
		if loaded == nil {
			return nil, nil, fmt.Errorf("video not found")
		}
		path := speakerFilePath(loaded)
		mediaFP := speakerMediaFingerprint(loaded, path)
		if mediaFP == "" {
			return nil, nil, fmt.Errorf("no video file to scan for speakers")
		}
		row, err := turns(ctx, q, id)
		already, err := speakerTurnsAlreadyPresent(row, mediaFP, err)
		if err != nil {
			return nil, nil, err
		}
		if args.DryRun {
			if !already {
				if err = requireMLPlugin(false); err != nil {
					return nil, nil, err
				}
			}
			return jsonResult(dryRunBody(wouldEnqueue, map[string]any{
				"video_id":        uuidString(id),
				"kind":            "diarize",
				"already_present": already,
			}))
		}
		if enqueue != nil {
			if err = enqueue(ctx, q, id, path); err != nil {
				return nil, nil, err
			}
			return jsonResult(analysisEnqueueResult(uuidString(id), already))
		}
		out, err := diarize.EnqueueIfMissingOutcome(ctx, q, id, path)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(speakerEnqueueResult(uuidString(id), out))
	}
}

// speakerEnqueueResult is queued only when the diarize outcome has a job id.
func speakerEnqueueResult(videoID string, out diarize.EnqueueOutcome) map[string]any {
	queued := out.JobID != "" && (out.Status == "queued" || out.Status == "already_queued")
	prereq := out.Prereq
	if prereq == nil {
		prereq = []diarize.EnqueueOutcome{}
	}
	kind := out.Kind
	if kind == "" {
		kind = "diarize"
	}
	body := map[string]any{
		"video_id":        videoID,
		"queued":          queued,
		"already_present": out.Status == "already_present",
		"kind":            kind,
		"status":          out.Status,
		"priority":        out.Priority,
		"job_id":          out.JobID,
		"prereq_jobs":     prereq,
	}
	if reason := strings.TrimSpace(out.Reason); reason != "" {
		body["reason"] = reason
	}
	return body
}

// SpeakerReadiness is the latest diarize job for one video.
// status, job_id, error, and failed_at are always set.
// error is that job's error text. failed_at is set when the job failed.
func SpeakerReadiness(ctx context.Context, q *db.Queries, videoID pgtype.UUID) map[string]any {
	if q == nil || !videoID.Valid {
		return speakerReadinessFromJobs(nil)
	}
	jobs, err := q.ListMLJobsForVideo(ctx, videoID)
	if err != nil {
		out := speakerReadinessFromJobs(nil)
		out["error"] = err.Error()
		return out
	}
	return speakerReadinessFromJobs(jobs)
}

func speakerReadinessFromJobs(jobs []*db.MlJob) map[string]any {
	out := map[string]any{
		"status":    "not_run",
		"job_id":    "",
		"error":     "",
		"failed_at": "",
	}
	for _, job := range jobs {
		if job == nil || strings.TrimSpace(job.Kind) != "diarize" {
			continue
		}
		out["job_id"] = uuidString(job.ID)
		out["error"] = strings.TrimSpace(job.LastError)
		status := strings.TrimSpace(job.Status)
		if status == "" {
			status = "not_run"
		}
		out["status"] = status
		if strings.EqualFold(status, string(db.JobStatusFailed)) && job.UpdatedAt.Valid && !job.UpdatedAt.Time.IsZero() {
			out["failed_at"] = job.UpdatedAt.Time.UTC().Format(time.RFC3339)
		}
		return out
	}
	return out
}

func listSpeakerTags(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *speakerVideoArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *speakerVideoArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireSpeakerDB(dbc); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		if err = requireWorkspaceVideo(ctx, q, id); err != nil {
			return nil, nil, err
		}
		state, err := speakeridentity.Load(ctx, q, id)
		if err != nil {
			return nil, nil, err
		}
		names, err := speakerNamesFor(ctx, dbc, state.Identities)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"video_id": uuidString(id),
			"speakers": speakerTagViews(state.Identities, names),
		})
	}
}

func listCreatorSpeakers(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *creatorSpeakerArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *creatorSpeakerArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("creator_id is required")
		}
		id, err := parseUUID(args.CreatorID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireSpeakerDB(dbc); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		if _, err = q.GetCreator(ctx, id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
				return nil, nil, fmt.Errorf("creator not found")
			}
			return nil, nil, err
		}
		tenant, scoped, err := workspaceTenant(ctx)
		if err != nil {
			return nil, nil, err
		}
		speakers, err := queryCreatorSpeakers(ctx, dbc, id, tenant, scoped)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"creator_id": uuidString(id),
			"speakers":   speakers,
		})
	}
}

func requireSpeakerDB(dbc *db.DatabaseConnection) error {
	if dbc == nil || dbc.Pool == nil {
		return fmt.Errorf("database unavailable")
	}
	return nil
}

// requireSpeakerVideo rejects a missing video after the workspace check.
// An unscoped token skips the workspace check, so this lookup still runs.
func requireSpeakerVideo(video *db.Video, err error) error {
	if isNoRows(err) || (err == nil && video == nil) {
		return fmt.Errorf("video not found")
	}
	return err
}

func speakerFilePath(video *db.Video) string {
	if video == nil || video.VideoPath == nil {
		return ""
	}
	return strings.TrimSpace(*video.VideoPath)
}

// speakerMediaFingerprint matches diarize's unexported media fingerprint, including the database fallback.
func speakerMediaFingerprint(video *db.Video, mediaPath string) string {
	if fp, err := audioevents.FingerprintFile(mediaPath); err == nil {
		return fp
	}
	if video != nil && video.VideoPath != nil {
		if fp, err := audioevents.FingerprintFile(*video.VideoPath); err == nil {
			return fp
		}
	}
	if video != nil && video.FileHash != nil && strings.TrimSpace(*video.FileHash) != "" {
		return "db-sha256:" + strings.TrimSpace(*video.FileHash)
	}
	if video != nil && strings.TrimSpace(video.Src) != "" {
		return "source:" + strings.TrimSpace(video.Src)
	}
	return ""
}

func speakerTurnsAlreadyPresent(row *db.GetSpeakerTurnsRow, mediaFP string, rowErr error) (bool, error) {
	if rowErr != nil {
		if isNoRows(rowErr) {
			return false, nil
		}
		return false, rowErr
	}
	if mediaFP == "" || row == nil {
		return false, nil
	}
	return diarize.SpeakersCurrent(row.Fingerprint, row.SourceFingerprint, mediaFP, row.Turns), nil
}

// reliableOnly reports whether the caller asked to drop unnamed turns.
// Omitted keeps every turn.
func reliableOnly(v *bool) bool {
	if v == nil {
		return false
	}
	return *v
}

// speakerTurnsStored reports a diarization row and whether its turn list can be shown.
// A missing row is not an error. Any other query error is returned.
func speakerTurnsStored(row *db.GetSpeakerTurnsRow, rowErr error) (hasRow bool, usable bool, err error) {
	if rowErr != nil {
		if isNoRows(rowErr) {
			return false, false, nil
		}
		return false, false, rowErr
	}
	if row == nil {
		return false, false, nil
	}
	return true, speakerTurnsUsable(row.Turns), nil
}

// speakerTurnsUsable reports a stored non-empty turn array.
// One bad interval does not hide the rest, so timeline validation is not required.
func speakerTurnsUsable(raw []byte) bool {
	turns, ok := decodeSpeakerTurnList(raw)
	return ok && len(turns) > 0
}

func decodeSpeakerTurnList(raw []byte) ([]analysistimeline.Turn, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var turns []analysistimeline.Turn
	if err := json.Unmarshal(raw, &turns); err != nil {
		return nil, false
	}
	return turns, true
}

// speakerTurnsFromLoad returns stored turns even when timeline validation rejects one interval.
func speakerTurnsFromLoad(state speakeridentity.State, loadErr error, raw []byte, start, end float64, reliable bool, names map[string]people.PersonNames) ([]speakerTurnView, int, error) {
	if loadErr != nil {
		if !speakerTurnValidationError(loadErr) {
			return nil, 0, loadErr
		}
		decoded, ok := decodeSpeakerTurnList(raw)
		if !ok || len(decoded) == 0 {
			return nil, 0, loadErr
		}
		views, dropped := filterSpeakerTurns(decoded, nil, start, end, reliable, nil)
		return views, dropped, nil
	}
	views, dropped := filterSpeakerTurns(state.Turns, state.Identities, start, end, reliable, names)
	return views, dropped, nil
}

func speakerTurnValidationError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "validate diarized speaker turns")
}

// latestDiarizeJobStatus is the newest diarize job. Jobs are newest first.
func latestDiarizeJobStatus(jobs []*db.MlJob) string {
	for _, job := range jobs {
		if job == nil || strings.TrimSpace(job.Kind) != "diarize" {
			continue
		}
		return strings.TrimSpace(job.Status)
	}
	return ""
}

// speakerTurnStatus is ready when turns are returned, failed when the latest
// diarize job failed and there is no non-empty turn list, and not_run when
// there is no row and that job did not fail.
func speakerTurnStatus(usable bool, returned int, latest string) string {
	if usable || returned > 0 {
		return "ready"
	}
	if strings.EqualFold(strings.TrimSpace(latest), string(db.JobStatusFailed)) {
		return "failed"
	}
	return "not_run"
}

// speakerTurnsDropNote explains an empty list when reliable_only dropped every turn.
func speakerTurnsDropNote(reliable bool, returned, dropped int) string {
	if !reliable || returned != 0 || dropped == 0 {
		return ""
	}
	return "Turns were dropped because they have no stored name, the name equals the raw label, or the automatic match is below 0.5."
}

func reliableSpeakersOn(v *bool) bool {
	return v != nil && *v
}

func typedSpeakerName(id speakeridentity.Identity) string {
	if name := strings.TrimSpace(id.DisplayName); name != "" {
		return name
	}
	if name := strings.TrimSpace(id.CreatorName); name != "" {
		return name
	}
	return strings.TrimSpace(id.WikiTitle)
}

// effectiveSpeakerName is the label safe to show.
// A linked person replaces an offensive alias with that person's display name.
// No person id leaves the typed name alone.
func effectiveSpeakerName(id speakeridentity.Identity, names map[string]people.PersonNames) string {
	typed := typedSpeakerName(id)
	info, ok := personNamesFor(names, id.PersonID)
	if !ok {
		return typed
	}
	return people.SafeLabel(info.Name, info.Aliases, typed)
}

func personNamesFor(names map[string]people.PersonNames, personID string) (people.PersonNames, bool) {
	if len(names) == 0 {
		return people.PersonNames{}, false
	}
	personID = strings.ToLower(strings.TrimSpace(personID))
	if personID == "" {
		return people.PersonNames{}, false
	}
	info, ok := names[personID]
	return info, ok
}

// speakerNamesFor loads aliases once for the distinct person ids on a video.
func speakerNamesFor(ctx context.Context, dbc *db.DatabaseConnection, identities map[string]speakeridentity.Identity) (map[string]people.PersonNames, error) {
	ids := speakerPersonIDs(identities)
	if len(ids) == 0 {
		return nil, nil
	}
	if dbc == nil || dbc.Pool == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	return people.NamesByID(ctx, dbc, ids)
}

func speakerPersonIDs(identities map[string]speakeridentity.Identity) []string {
	if len(identities) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, id := range identities {
		raw := strings.TrimSpace(id.PersonID)
		if raw == "" {
			continue
		}
		key := strings.ToLower(raw)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, raw)
	}
	return out
}

func lookupIdentity(identities map[string]speakeridentity.Identity, label string) (speakeridentity.Identity, bool) {
	if identities == nil {
		return speakeridentity.Identity{}, false
	}
	if id, ok := identities[label]; ok {
		return id, true
	}
	trimmed := strings.TrimSpace(label)
	if trimmed != label {
		if id, ok := identities[trimmed]; ok {
			return id, true
		}
	}
	return speakeridentity.Identity{}, false
}

// reliableSpeaker reports whether a diarized label has a name worth showing.
// Missing identities, blank names, names equal to the raw label, and automatic
// matches below speakerAutoFloor are not reliable.
func reliableSpeaker(label string, identities map[string]speakeridentity.Identity, names map[string]people.PersonNames) (speakeridentity.Identity, bool) {
	label = strings.TrimSpace(label)
	if label == "" {
		return speakeridentity.Identity{}, false
	}
	id, ok := lookupIdentity(identities, label)
	if !ok {
		return speakeridentity.Identity{}, false
	}
	name := effectiveSpeakerName(id, names)
	if name == "" || name == label {
		return id, false
	}
	if id.IsAuto && id.MatchScore < speakerAutoFloor {
		return id, false
	}
	return id, true
}

func speakerConfidence(label string, id speakeridentity.Identity, known bool, names map[string]people.PersonNames) float64 {
	if !known {
		return 0
	}
	name := effectiveSpeakerName(id, names)
	if !id.IsAuto && id.MatchScore == 0 && name != "" && name != strings.TrimSpace(label) {
		return 1
	}
	return id.MatchScore
}

func filterSpeakerTurns(turns []analysistimeline.Turn, identities map[string]speakeridentity.Identity, start, end float64, keepReliable bool, names map[string]people.PersonNames) ([]speakerTurnView, int) {
	selected := turns
	if end > start {
		selected = make([]analysistimeline.Turn, 0, len(turns))
		for _, turn := range turns {
			if turn.Start < end && turn.End > start {
				selected = append(selected, turn)
			}
		}
	}
	views := make([]speakerTurnView, 0, len(selected))
	dropped := 0
	for _, turn := range selected {
		label := strings.TrimSpace(turn.Speaker)
		if turn.Pooled {
			if keepReliable {
				dropped++
			} else {
				views = append(views, speakerTurnView{Start: turn.Start, End: turn.End, SpeakerID: label, Pooled: true})
			}
			continue
		}
		id, known := lookupIdentity(identities, label)
		if keepReliable {
			if _, ok := reliableSpeaker(label, identities, names); !ok {
				dropped++
				continue
			}
		}
		person := ""
		creator := ""
		if known {
			person = effectiveSpeakerName(id, names)
			creator = strings.TrimSpace(id.CreatorID)
		}
		views = append(views, speakerTurnView{
			Start:      turn.Start,
			End:        turn.End,
			SpeakerID:  label,
			Person:     person,
			CreatorID:  creator,
			Confidence: speakerConfidence(label, id, known, names),
		})
	}
	return views, dropped
}

func speakerTagViews(identities map[string]speakeridentity.Identity, names map[string]people.PersonNames) []speakerTagView {
	labels := make([]string, 0, len(identities))
	for label := range identities {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	out := make([]speakerTagView, 0, len(labels))
	for _, label := range labels {
		id := identities[label]
		out = append(out, speakerTagView{
			SpeakerID:  strings.TrimSpace(label),
			Person:     effectiveSpeakerName(id, names),
			CreatorID:  strings.TrimSpace(id.CreatorID),
			Confidence: speakerConfidence(label, id, true, names),
		})
	}
	return out
}

func attachCueSpeakers(cues []captions.Cue, turns []analysistimeline.Turn, identities map[string]speakeridentity.Identity, reliableOnly bool, names map[string]people.PersonNames) []speakerTranscriptCue {
	out := make([]speakerTranscriptCue, 0, len(cues))
	index := analysistimeline.NewSpeakerIndex(turns)
	person := func(label string) string {
		if id, ok := reliableSpeaker(label, identities, names); ok {
			return effectiveSpeakerName(id, names)
		}
		return ""
	}
	for _, cue := range cues {
		c := index.Attribute(cue)
		view := speakerTranscriptCue{Start: c.Start, End: c.End, Text: c.Text, SpeakerID: c.Speaker, Person: person(c.Speaker)}
		if reliableOnly && view.Person == "" {
			continue
		}
		if c.Speaker == "" && len(c.Spans) == 0 {
			for _, t := range index.Activity(c.Start, c.End) {
				if name := person(t.Speaker); name != "" {
					view.Activity = append(view.Activity, transcriptActivity{Start: t.Start, End: t.End, SpeakerID: t.Speaker, Person: name})
				}
			}
		}
		for _, span := range index.Concurrent(c.Start, c.End) {
			view.Concurrent = append(view.Concurrent, transcriptSpeechSpan{Start: span.Start, End: span.End, Text: span.Text, SpeakerID: span.Speaker, Person: person(span.Speaker)})
		}
		for _, span := range c.Spans {
			view.Spans = append(view.Spans, transcriptSpeechSpan{Start: span.Start, End: span.End, Text: span.Text, SpeakerID: span.Speaker, Person: person(span.Speaker)})
		}
		out = append(out, view)
	}
	return out
}

func transcriptCuesWithSpeakers(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, cues []captions.Cue, reliable bool) ([]speakerTranscriptCue, error) {
	state, err := speakeridentity.LoadForTranscript(ctx, dbc.Queries(ctx), videoID)
	if err != nil {
		return nil, err
	}
	names, err := speakerNamesFor(ctx, dbc, state.Identities)
	if err != nil {
		return nil, err
	}
	out := attachCueSpeakers(cues, state.Turns, state.Identities, reliable, names)
	if !reliable && len(state.Anonymous) > 0 {
		ix := analysistimeline.NewSpeakerIndex(state.Anonymous)
		for i, c := range out {
			for _, span := range ix.Concurrent(c.Start, c.End) {
				out[i].Concurrent = append(out[i].Concurrent, transcriptSpeechSpan{Start: span.Start, End: span.End, Text: span.Text, SpeakerID: span.Speaker})
			}
		}
	}
	return out, nil
}

func plainCues(cues []speakerTranscriptCue) []captions.Cue {
	out := make([]captions.Cue, len(cues))
	for i, cue := range cues {
		out[i] = captions.Cue{Start: cue.Start, End: cue.End, Text: cue.Text}
	}
	return out
}

func queryCreatorSpeakers(ctx context.Context, dbc *db.DatabaseConnection, creatorID, tenant pgtype.UUID, scoped bool) ([]creatorSpeakerTag, error) {
	var tenantArg any
	if scoped {
		tenantArg = tenant
	}
	rows, err := sqlcQueries(dbc).CreatorSpeakersArgs(ctx, creatorID, tenantArg)
	if err != nil {
		return nil, err
	}
	type creatorSpeakerRow struct {
		videoID   pgtype.UUID
		speaker   string
		person    string
		creatorID pgtype.UUID
		personID  pgtype.UUID
	}
	scanned := []creatorSpeakerRow{}
	ids := []string{}
	seen := map[string]struct{}{}
	for _, sqlcRow := range rows {
		var row creatorSpeakerRow
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&row.videoID, sqlcRow.VideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&row.speaker, sqlcRow.Speaker); err != nil {
				return err
			}
			if err := sqlcAssign(&row.person, sqlcRow.Person); err != nil {
				return err
			}
			if err := sqlcAssign(&row.creatorID, sqlcRow.CreatorID); err != nil {
				return err
			}
			if err := sqlcAssign(&row.personID, sqlcRow.PersonID); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		row.speaker = strings.TrimSpace(row.speaker)
		row.person = strings.TrimSpace(row.person)
		if row.personID.Valid {
			raw := row.personID.String()
			if _, ok := seen[strings.ToLower(raw)]; !ok {
				seen[strings.ToLower(raw)] = struct{}{}
				ids = append(ids, raw)
			}
		}
		scanned = append(scanned, row)
	}
	if err != nil {
		return nil, err
	}
	var names map[string]people.PersonNames
	if len(ids) > 0 {
		names, err = people.NamesByID(ctx, dbc, ids)
		if err != nil {
			return nil, err
		}
	}
	out := []creatorSpeakerTag{}
	for _, row := range scanned {
		person := effectiveSpeakerName(speakeridentity.Identity{DisplayName: row.person, PersonID: uuidString(row.personID)}, names)
		confidence := 0.0
		if person != "" && person != row.speaker {
			confidence = 1
		}
		out = append(out, creatorSpeakerTag{
			VideoID:    uuidString(row.videoID),
			SpeakerID:  row.speaker,
			Person:     person,
			CreatorID:  uuidString(row.creatorID),
			Confidence: confidence,
		})
	}
	return out, nil
}

type tagPersonArgs struct {
	VoiceEligibility string `json:"voice_eligibility,omitempty" jsonschema:"Use public_figure or consented to enable voice learning, skip to prevent enrollment on this save, or omit to reuse existing eligibility."`
	VideoID          string `json:"video_id" jsonschema:"Video UUID"`
	SpeakerID        string `json:"speaker_id" jsonschema:"Current diarized speaker label, such as speaker_0"`
	PersonID         string `json:"person_id,omitempty" jsonschema:"Existing person UUID. Optional when name is set."`
	Name             string `json:"name,omitempty" jsonschema:"Display name to store for this speaker on this video. Optional when person_id is set."`
	DryRun           bool   `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

func tagPerson(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *tagPersonArgs) (*mcpsdk.CallToolResult, any, error) {
	return runTagPerson(dbc, nil, nil, nil, nil)
}

type tagPersonHit struct {
	ID   string
	Name string
}

func runTagPerson(dbc *db.DatabaseConnection, load func(context.Context, *db.Queries, pgtype.UUID) (speakeridentity.State, error), person func(context.Context, pgtype.UUID) (string, error), save func(context.Context, speakeridentity.SaveInput) (speakeridentity.State, error), match func(context.Context, string) ([]tagPersonHit, error)) func(context.Context, *mcpsdk.CallToolRequest, *tagPersonArgs) (*mcpsdk.CallToolResult, any, error) {
	if load == nil {
		load = speakeridentity.Load
	}
	if person == nil {
		person = func(ctx context.Context, id pgtype.UUID) (string, error) {
			return lookupTagPerson(ctx, dbc, id)
		}
	}
	if save == nil {
		save = func(ctx context.Context, in speakeridentity.SaveInput) (speakeridentity.State, error) {
			return speakeridentity.Save(ctx, dbc, in)
		}
	}
	if match == nil {
		match = func(ctx context.Context, name string) ([]tagPersonHit, error) {
			return matchTagPeople(ctx, dbc, name)
		}
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *tagPersonArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		speaker := strings.TrimSpace(args.SpeakerID)
		name := strings.TrimSpace(args.Name)
		if !speakeridentity.ValidVoiceEligibility(args.VoiceEligibility) {
			return nil, nil, fmt.Errorf("voice_eligibility must be public_figure, consented or skip")
		}
		if speaker == "" || (name == "" && strings.TrimSpace(args.PersonID) == "") {
			return nil, nil, fmt.Errorf("speaker_id and a person_id or name are required")
		}
		if err = requireSpeakerDB(dbc); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		if err = requireWorkspaceVideo(ctx, q, id); err != nil {
			return nil, nil, err
		}
		tok := tokenFrom(ctx)
		if tok == nil || !tok.UserID.Valid {
			return nil, nil, fmt.Errorf("authentication required")
		}
		state, err := load(ctx, q, id)
		if err != nil {
			return nil, nil, err
		}
		if state.SourceFingerprint == "" || state.TurnHash == "" {
			return nil, nil, fmt.Errorf("no speaker turns are saved for this video")
		}
		canonical := ""
		for _, turn := range state.Turns {
			if strings.EqualFold(strings.TrimSpace(turn.Speaker), speaker) {
				canonical = strings.TrimSpace(turn.Speaker)
				break
			}
		}
		if canonical == "" {
			return nil, nil, speakeridentity.ErrInvalidSpeaker
		}
		var personID pgtype.UUID
		if strings.TrimSpace(args.PersonID) != "" {
			if err = personID.Scan(strings.TrimSpace(args.PersonID)); err != nil || !personID.Valid {
				return nil, nil, fmt.Errorf("person_id must be a person uuid")
			}
			found, err := person(ctx, personID)
			if err != nil {
				return nil, nil, err
			}
			if name == "" {
				name = strings.TrimSpace(found)
			}
		} else if name != "" {
			hits, err := match(ctx, name)
			if err != nil {
				return nil, nil, err
			}
			switch len(hits) {
			case 0:
			case 1:
				found := strings.TrimSpace(hits[0].Name)
				if found == "" {
					return nil, nil, fmt.Errorf("person not found")
				}
				if err = personID.Scan(strings.TrimSpace(hits[0].ID)); err != nil || !personID.Valid {
					return nil, nil, fmt.Errorf("person_id must be a person uuid")
				}
				name = found
			default:
				return nil, nil, tagPersonCandidatesError(hits)
			}
		}
		fields := map[string]any{"video_id": uuidString(id), "speaker_id": canonical, "person": name}
		if personID.Valid {
			fields["person_id"] = uuidString(personID)
		}
		if args.DryRun {
			return jsonResult(dryRunBody(wouldTag, fields))
		}
		tenant, _, err := workspaceTenant(ctx)
		if err != nil {
			return nil, nil, err
		}
		saved, err := save(ctx, speakeridentity.SaveInput{
			VideoID: id, SourceFingerprint: state.SourceFingerprint, TurnHash: state.TurnHash,
			Speaker: canonical, DisplayName: name, PersonID: personID, ActorID: tok.UserID,
			VoiceEligibility: args.VoiceEligibility, ExpectedTenantID: tenant,
		})
		if err != nil {
			return nil, nil, err
		}
		identity := saved.Label(canonical)
		fields["person"] = identity.DisplayName
		return jsonResult(fields)
	}
}

func lookupTagPerson(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) (string, error) {
	if dbc == nil {
		return "", fmt.Errorf("database unavailable")
	}
	var name string
	err := func() error {
		v, err := sqlcQueries(dbc).SpeakersLookupTagPersonArgs(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&name, v); err != nil {
			return err
		}
		return nil
	}()
	if isNoRows(err) {
		return "", speakeridentity.ErrInvalidReference
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(name), nil
}

// matchTagPeople finds non-hidden, non-merged people by exact display name or alias.
// Offensive aliases count. It does not create a person.
func matchTagPeople(ctx context.Context, dbc *db.DatabaseConnection, name string) ([]tagPersonHit, error) {
	name = people.NormalizeName(name)
	if name == "" {
		return nil, nil
	}
	if dbc == nil || dbc.Pool == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	rows, err := sqlcQueries(dbc).MatchTagPeopleArgs(ctx, name)
	if err != nil {
		return nil, err
	}
	var out []tagPersonHit
	for _, sqlcRow := range rows {
		var hit tagPersonHit
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&hit.ID, sqlcRow.PID); err != nil {
				return err
			}
			if err := sqlcAssign(&hit.Name, sqlcRow.Name); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		out = append(out, hit)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func tagPersonCandidatesError(hits []tagPersonHit) error {
	parts := make([]string, 0, len(hits))
	for _, hit := range hits {
		label := strings.TrimSpace(hit.Name)
		if id := strings.TrimSpace(hit.ID); id != "" {
			if label != "" {
				label = id + " " + label
			} else {
				label = id
			}
		}
		if label == "" {
			continue
		}
		parts = append(parts, label)
	}
	return fmt.Errorf("candidates: %s", strings.Join(parts, "; "))
}
