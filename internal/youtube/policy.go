package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func ValidateStitchPublish(ctx context.Context, dbc *db.DatabaseConnection, store *stitch.Store, owner pgtype.UUID, job stitch.RenderJob, in PolicyInput) error {
	if job.Kind != "export" || job.Status != "ready" {
		return fmt.Errorf("publish requires a ready export")
	}
	current, err := store.Get(ctx, owner, job.ProjectID)
	if err != nil {
		return err
	}
	// A portrait project is Shorts intent even when a caller omits the flag
	// and the actual file was accidentally rendered in landscape.
	in.Shorts = in.Shorts || current.Document.Height > current.Document.Width
	if in.NotifySubscribers && !runtimecfg.Bool(ctx, "publishing.allow_notifications") {
		return fmt.Errorf("subscriber notifications are disabled in Publishing settings")
	}
	if in.Shorts && runtimecfg.Bool(ctx, "publishing.shorts_portrait") {
		probe, err := ffmpeg.Probe(ctx, job.FilePath)
		if err != nil {
			return fmt.Errorf("cannot inspect Shorts export: %w", err)
		}
		if err := ValidatePortraitPreset(probe); err != nil {
			return err
		}
	}
	if in.Shorts {
		if err := ValidateShortsLayout(current.Document); err != nil {
			return err
		}
		var raw []byte
		if err := dbc.QueryRow(ctx, "SELECT censor_result FROM stitch_jobs WHERE id=$1", job.ID).Scan(&raw); err != nil {
			return err
		}
		var evidence struct {
			Visual map[string]any `json:"visual_verification"`
		}
		_ = json.Unmarshal(raw, &evidence)
		// Stored face coverage is a report. Missing samples and a face outside
		// the crop used to reject every Short, including cuts with no face
		// index. Publication does not wait on that report.
		if err := acceptFreshVisual(ctx, dbc, job, evidence.Visual["status"]); err != nil {
			return err
		}
	}
	if err := validateStitchUploadCensor(ctx, dbc, job); err != nil {
		return err
	}
	if in.Shorts {
		if err := ValidateShortsEditorialReadiness(ctx, dbc, current.Document, job.Options); err != nil && !errors.Is(err, ErrEditorialUnchecked) {
			return err
		}
	}
	if runtimecfg.Bool(ctx, "publishing.forbid_source_links") {
		ids := []string{}
		for _, seg := range current.Document.Segments {
			if seg.VideoID != "" {
				ids = append(ids, seg.VideoID)
			}
		}
		if len(ids) > 0 {
			rows, err := dbc.Query(ctx, "SELECT src FROM videos WHERE id::text=ANY($1::text[]) UNION SELECT c.canonical_url FROM channels c JOIN videos v ON v.channel_row_id=c.id WHERE v.id::text=ANY($1::text[])", ids)
			if err != nil {
				return err
			}
			defer rows.Close()
			metadata := in.Title + "\n" + in.Description + "\n" + strings.Join(in.Tags, " ")
			for rows.Next() {
				var source string
				if err := rows.Scan(&source); err != nil {
					return err
				}
				if MetadataContainsSource(metadata, source) {
					return fmt.Errorf("public metadata contains an original source link; remove it before publishing")
				}
			}
			if err := rows.Err(); err != nil {
				return err
			}
		}
	}
	return nil
}

func RevisionCompatible(job stitch.RenderJob, current stitch.Snapshot) bool {
	if job.Revision == current.Revision {
		return true
	}
	var rendered stitch.Document
	var snapshot stitch.RenderSnapshot
	if json.Unmarshal(job.Document, &snapshot) == nil && snapshot.Document.Version > 0 {
		rendered = snapshot.Document
	} else if json.Unmarshal(job.Document, &rendered) != nil {
		return false
	}
	// A project title is packaging; rendered title cards are segment content.
	rendered.Title = current.Document.Title
	return reflect.DeepEqual(rendered, current.Document)
}

// acceptFreshVisual writes a newly passed stored-observation check onto this
// export so the file is not encoded again. A database error is returned.
// A remaining miss or framing failure stays on the export and does not block
// publication. The check reads stored faces and does not create them.
func acceptFreshVisual(ctx context.Context, dbc *db.DatabaseConnection, job stitch.RenderJob, status any) error {
	if status == "passed" {
		return nil
	}
	doc, ok := frozenExportDocument(job)
	if !ok || dbc == nil {
		return nil
	}
	fresh := stitch.VisualCoverage(ctx, dbc.Queries(ctx), doc, false)
	if fresh["status"] != "passed" {
		return nil
	}
	encoded, err := json.Marshal(fresh)
	if err != nil {
		return err
	}
	_, err = dbc.Exec(ctx, `UPDATE stitch_jobs SET censor_result = jsonb_set(COALESCE(censor_result, '{}'::jsonb), '{visual_verification}', $2::jsonb, true) WHERE id=$1`, job.ID, encoded)
	return err
}

func frozenExportDocument(job stitch.RenderJob) (stitch.Document, bool) {
	var snapshot stitch.RenderSnapshot
	if json.Unmarshal(job.Document, &snapshot) == nil && (snapshot.Document.Version > 0 || len(snapshot.Document.Segments) > 0) {
		return snapshot.Document, true
	}
	var rendered stitch.Document
	if json.Unmarshal(job.Document, &rendered) == nil && (rendered.Version > 0 || len(rendered.Segments) > 0) {
		return rendered, true
	}
	return stitch.Document{}, false
}

// visualReadinessError describes a stored face-observation result.
// Unchecked means an observation is missing. Failed means a stored face is outside
// the crop. Publication does not reject on this result. Another export repeats
// the stored check and does not create observations.
func visualReadinessError(status any) error {
	if status == "passed" {
		return nil
	}
	text := "missing"
	if s, ok := status.(string); ok && s != "" {
		text = s
	}
	recovery := "No stored face observation is within 2.5 seconds of a layout sample. That is missing evidence, not a confirmed framing problem. The face index stores samples about every 5 seconds. This check reads stored face observations and does not create observations. Check the same export again after an observation exists within 2.5 seconds."
	if text == "failed" {
		recovery = "A stored face box falls outside a non-screen crop. That is a confirmed framing problem. Change the layout, then export. This check reads stored face observations and does not create observations."
	}
	return fmt.Errorf("visual readiness is %s; %s A pass means indexed source-frame boxes fall inside the crop. It does not identify the speaker or prove the encoded picture", text, recovery)
}

func validateCensorSpans(recorded, expected []censor.Span) error {
	for _, span := range append(append([]censor.Span(nil), recorded...), expected...) {
		if math.IsNaN(span.Start) || math.IsNaN(span.End) || math.IsInf(span.Start, 0) || math.IsInf(span.End, 0) || span.Start < 0 || span.End <= span.Start {
			return fmt.Errorf("invalid censor interval; export again")
		}
	}
	a, b := censor.ForAudio(recorded), censor.ForAudio(expected)
	if len(a) != len(b) {
		return fmt.Errorf("rendered censor intervals no longer match source speech; export again")
	}
	for i := range a {
		if math.Abs(a[i].Start-b[i].Start) > .001 || math.Abs(a[i].End-b[i].End) > .001 {
			return fmt.Errorf("rendered censor timing differs from source speech; export again")
		}
	}
	return nil
}

func ValidatePortraitPreset(probe *ffmpeg.ProbeResult) error {
	if err := ValidateShortsProbe(probe); err != nil {
		return err
	}
	aspect, err := DisplayAspect(probe)
	if err != nil {
		return err
	}
	if probe.Width*probe.Height != 1080*1920 || math.Abs(aspect-9.0/16) > 0.001 {
		return fmt.Errorf("workspace Shorts policy requires 1080x1920 portrait output; apply an existing 9:16 layout and re-export")
	}
	return nil
}

func validateStitchUploadCensor(ctx context.Context, dbc *db.DatabaseConnection, job stitch.RenderJob) error {
	rendered, _ := frozenExportDocument(job)
	required, err := stitch.ExportCensorEnabled(ctx, dbc, rendered)
	if err != nil || !required {
		return err
	}
	var raw []byte
	err = dbc.QueryRow(ctx, "SELECT censor_result FROM stitch_jobs WHERE id=$1", job.ID).Scan(&raw)
	if err != nil {
		return err
	}
	if err := ValidateCensorEvidence(raw); err != nil {
		return err
	}
	var evidence struct {
		Spans   []censor.Span `json:"spans"`
		Flagged int           `json:"words_flagged"`
	}
	if err := json.Unmarshal(raw, &evidence); err != nil {
		return err
	}
	if evidence.Flagged > 0 && len(evidence.Spans) == 0 {
		return fmt.Errorf("censor evidence has no applied intervals; export again")
	}
	// The beeps in the finished file are the spans stored with that export.
	// A transcript written after the render does not change this file.
	return nil
}

func ValidateCensorEvidence(raw []byte) error {
	var v struct {
		Enabled  bool              `json:"enabled"`
		Status   string            `json:"status"`
		Timebase string            `json:"span_timebase"`
		Failed   []json.RawMessage `json:"failed_words"`
		Gaps     []json.RawMessage `json:"fallback_words"`
		Flagged  int               `json:"words_flagged"`
		Aligned  int               `json:"words_aligned"`
	}
	if json.Unmarshal(raw, &v) != nil || !v.Enabled || v.Status != "ok" || v.Timebase != "export" || len(v.Failed) > 0 || len(v.Gaps) > 0 || v.Flagged != v.Aligned {
		return fmt.Errorf("censor timing evidence is missing, incomplete or failed; repair alignment and export again")
	}
	if issue := censor.StoredAudioStatus(raw); issue != "" {
		return fmt.Errorf("rendered censor evidence is %s, check the affected intervals and export again", issue)
	}
	return nil
}

var metadataURLPattern = regexp.MustCompile(`(?i)(?:https?://)?(?:www\.)?(?:youtube\.com/[^\s<>]+|youtu\.be/[^\s<>]+|[a-z0-9.-]+\.[a-z]{2,}/[^\s<>]+)`)

func sourceLinkKey(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), ".,);]")
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if host == "youtu.be" {
		return "youtube:" + strings.Trim(u.Path, "/")
	}
	if host == "youtube.com" || host == "m.youtube.com" {
		if id := u.Query().Get("v"); id != "" {
			return "youtube:" + id
		}
		for _, prefix := range []string{"/shorts/", "/live/", "/embed/"} {
			if strings.HasPrefix(u.Path, prefix) {
				return "youtube:" + strings.TrimPrefix(u.Path, prefix)
			}
		}
	}
	return host + strings.TrimRight(u.EscapedPath(), "/")
}
func MetadataContainsSource(metadata, source string) bool {
	key := sourceLinkKey(source)
	if key == "" {
		return false
	}
	for _, link := range metadataURLPattern.FindAllString(metadata, -1) {
		if sourceLinkKey(link) == key {
			return true
		}
	}
	return false
}

// PolicyInput is the effective metadata checked immediately before publication.
type PolicyInput struct {
	Title, Description        string
	Tags                      []string
	NotifySubscribers, Shorts bool
}

// ShortsMediaError means the rendered file needs an edit before it can
// be uploaded as a Short.
type ShortsMediaError string

func (e ShortsMediaError) Error() string { return string(e) }

// ValidateShortsMedia checks ffprobe's actual video stream metadata before upload.
// It uses display aspect (sample aspect ratio plus rotation), not title or packaging metadata.
func ValidateShortsMedia(ctx context.Context, path string) error {
	probe, err := ffmpeg.Probe(ctx, path)
	if err != nil {
		return fmt.Errorf("cannot validate Shorts video; verify the render is a readable video: %w", err)
	}
	return ValidateShortsProbe(probe)
}

func ValidateShortsProbe(probe *ffmpeg.ProbeResult) error {
	if probe == nil || probe.Duration <= 0 || math.IsNaN(probe.Duration) || math.IsInf(probe.Duration, 0) {
		return fmt.Errorf("cannot validate Shorts duration; verify the render has a finite, readable duration")
	}
	if probe.Duration > 180 {
		return ShortsMediaError(fmt.Sprintf("Shorts uploads must be 180 seconds or shorter (render is %.2f seconds); trim the video before uploading", probe.Duration))
	}
	aspect, err := DisplayAspect(probe)
	if err != nil {
		return err
	}
	if aspect > 1 {
		return ShortsMediaError(fmt.Sprintf("Shorts uploads require portrait or square video (detected landscape display aspect %.3f); rotate or crop the render before uploading", aspect))
	}
	return nil
}

func DisplayAspect(probe *ffmpeg.ProbeResult) (float64, error) {
	if probe == nil || probe.Width <= 0 || probe.Height <= 0 {
		return 0, fmt.Errorf("cannot validate Shorts dimensions; render has no readable video dimensions")
	}
	sar := 1.0
	rotation := 0.0
	if streams, ok := probe.RawJSON["streams"].([]any); ok {
		for _, raw := range streams {
			stream, ok := raw.(map[string]any)
			if !ok || stream["codec_type"] != "video" {
				continue
			}
			if value, ok := stream["sample_aspect_ratio"].(string); ok && value != "" && value != "N/A" {
				parts := strings.Split(value, ":")
				if len(parts) != 2 {
					return 0, fmt.Errorf("cannot validate Shorts dimensions; unrecognized sample aspect ratio %q", value)
				}
				num, e1 := strconv.ParseFloat(parts[0], 64)
				den, e2 := strconv.ParseFloat(parts[1], 64)
				if e1 != nil || e2 != nil || num <= 0 || den <= 0 || math.IsNaN(num) || math.IsNaN(den) || math.IsInf(num, 0) || math.IsInf(den, 0) {
					return 0, fmt.Errorf("cannot validate Shorts dimensions; unrecognized sample aspect ratio %q", value)
				}
				sar = num / den
				if math.IsNaN(sar) || math.IsInf(sar, 0) {
					return 0, fmt.Errorf("cannot validate Shorts dimensions; unrecognized sample aspect ratio %q", value)
				}
			}
			if tags, ok := stream["tags"].(map[string]any); ok {
				if value, found := tags["rotate"]; found && value != nil {
					parsedRotation, parseErr := parseYouTubeRotation(value)
					if parseErr != nil {
						return 0, fmt.Errorf("cannot validate Shorts dimensions: %w", parseErr)
					}
					rotation = parsedRotation
				}
			}
			if details, ok := stream["side_data_list"].([]any); ok {
				for _, rawDetails := range details {
					detail, ok := rawDetails.(map[string]any)
					if ok {
						if value, found := detail["rotation"]; found {
							parsedRotation, parseErr := parseYouTubeRotation(value)
							if parseErr != nil {
								return 0, fmt.Errorf("cannot validate Shorts dimensions: %w", parseErr)
							}
							rotation = parsedRotation
							break
						}
					}
				}
			}
			break
		}
	}
	rotation = math.Mod(rotation, 360)
	nearestQuarterTurn := math.Round(rotation/90) * 90
	if math.Abs(rotation-nearestQuarterTurn) > 0.01 {
		return 0, fmt.Errorf("cannot validate Shorts dimensions; unsupported video rotation %.3f degrees", rotation)
	}
	aspect := float64(probe.Width) * sar / float64(probe.Height)
	if math.IsNaN(aspect) || math.IsInf(aspect, 0) {
		return 0, fmt.Errorf("cannot validate Shorts dimensions; render has invalid display aspect ratio")
	}
	if int(math.Abs(nearestQuarterTurn)/90)%2 == 1 {
		aspect = 1 / aspect
	}
	return aspect, nil
}

func parseYouTubeRotation(value any) (float64, error) {
	var rotation float64
	switch v := value.(type) {
	case float64:
		rotation = v
	case string:
		parsed, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return 0, fmt.Errorf("unrecognized video rotation %q", v)
		}
		rotation = parsed
	default:
		return 0, fmt.Errorf("unrecognized video rotation metadata")
	}
	if math.IsNaN(rotation) || math.IsInf(rotation, 0) {
		return 0, fmt.Errorf("non-finite video rotation metadata")
	}
	return rotation, nil
}
