package stitch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/censor"
)

// RenderOptions describes a validated immutable render request.
type RenderOptions struct {
	Format           string           `json:"format"`
	Quality          string           `json:"quality"`
	CaptionMode      string           `json:"caption_mode"`
	Scope            string           `json:"scope"`
	StartUS          int64            `json:"start_us"`
	EndUS            int64            `json:"end_us"`
	FrameTimeUS      int64            `json:"frame_time_us"`
	WordHighlight    bool             `json:"word_highlight"`
	WordHighlightSet bool             `json:"word_highlight_set,omitempty"`
	Censor           *censor.Options  `json:"censor,omitempty"`
	CensorPatch      *CensorOverrides `json:"-"`
	// Priority is the queue order for this request. It is not part of the
	// render identity. Zero keeps the column default. 1 is the front.
	Priority int `json:"-"`
}

// CensorOverrides preserves which MCP censor fields were supplied until the
// project defaults or an existing idempotent job can be used as their base.
type CensorOverrides struct {
	Enabled  *bool    `json:"enabled,omitempty"`
	Mode     *string  `json:"mode,omitempty"`
	Mask     *string  `json:"mask,omitempty"`
	Moderate *bool    `json:"moderate,omitempty"`
	Mild     *bool    `json:"mild,omitempty"`
	Extra    *string  `json:"extra,omitempty"`
	Allow    *string  `json:"allow,omitempty"`
	PadMS    *float64 `json:"pad_ms,omitempty"`
	ToneHz   *float64 `json:"tone_hz,omitempty"`
	Clip     *string  `json:"clip,omitempty"`
}

func (p *CensorOverrides) Apply(base *censor.Options) *censor.Options {
	if p == nil {
		return base
	}
	out := censor.Options{}
	if base != nil {
		out = *base
	}
	if p.Enabled != nil {
		out.Enabled = *p.Enabled
	}
	if p.Mode != nil {
		out.Mode = *p.Mode
	}
	if p.Mask != nil {
		out.Mask = *p.Mask
	}
	if p.Moderate != nil {
		out.Moderate = *p.Moderate
	}
	if p.Mild != nil {
		out.Mild = *p.Mild
	}
	if p.Extra != nil {
		out.Extra = *p.Extra
	}
	if p.Allow != nil {
		out.Allow = *p.Allow
	}
	if p.PadMS != nil {
		out.PadMS = *p.PadMS
	}
	if p.ToneHz != nil {
		out.ToneHz = *p.ToneHz
	}
	if p.Clip != nil {
		out.Clip = *p.Clip
	}
	out.Normalize()
	return &out
}

// HasWordHighlightOverride reports whether word highlighting overrides cue styles.
func (o RenderOptions) HasWordHighlightOverride() bool {
	return o.WordHighlightSet || o.WordHighlight
}

func cloneRenderOptions(o RenderOptions) RenderOptions {
	if o.Censor != nil {
		copy := *o.Censor
		o.Censor = &copy
	}
	if o.CensorPatch != nil {
		copy := *o.CensorPatch
		o.CensorPatch = &copy
	}
	return o
}

// ResolveCaptionMode chooses an explicit request, then the project preference, then burn captions.
func ResolveCaptionMode(requested, project string) string {
	if value := strings.TrimSpace(requested); value != "" {
		return value
	}
	if value := strings.TrimSpace(project); value != "" {
		return value
	}
	return "burn"
}

// ResolveRenderOptions fills omitted output settings from the project and stable defaults.
func ResolveRenderOptions(o RenderOptions, d Document) RenderOptions {
	if strings.TrimSpace(o.Format) == "" {
		o.Format = strings.TrimSpace(d.Settings.Format)
		if o.Format == "" {
			o.Format = "mp4"
		}
	}
	if strings.TrimSpace(o.Quality) == "" {
		o.Quality = strings.TrimSpace(d.Settings.Quality)
		if o.Quality == "" {
			o.Quality = "high"
		}
	}
	o.CaptionMode = ResolveCaptionMode(o.CaptionMode, d.Settings.CaptionMode)
	if strings.TrimSpace(o.Scope) == "" {
		o.Scope = "all"
	}
	return o
}

func renderOptionsForRetry(request, stored RenderOptions) RenderOptions {
	if strings.TrimSpace(request.Format) == "" {
		request.Format = stored.Format
	}
	if strings.TrimSpace(request.Quality) == "" {
		request.Quality = stored.Quality
	}
	if strings.TrimSpace(request.CaptionMode) == "" {
		request.CaptionMode = stored.CaptionMode
	}
	if strings.TrimSpace(request.Scope) == "" {
		request.Scope = stored.Scope
	}
	if !request.HasWordHighlightOverride() {
		request.WordHighlight, request.WordHighlightSet = stored.WordHighlight, stored.WordHighlightSet
	}
	if request.Censor == nil {
		request.Censor = stored.Censor
	}
	if request.CensorPatch != nil {
		request.Censor = request.CensorPatch.Apply(request.Censor)
		request.CensorPatch = nil
	}
	return request
}

// RenderJob is an immutable queued render request.
type RenderJob struct {
	ID           pgtype.UUID       `json:"id"`
	ProjectID    pgtype.UUID       `json:"project_id"`
	Revision     int64             `json:"project_revision"`
	Kind         string            `json:"kind"`
	Status       string            `json:"status"`
	Options      RenderOptions     `json:"options"`
	Document     json.RawMessage   `json:"document_snapshot"`
	RequestHash  string            `json:"request_hash"`
	FilePath     string            `json:"file_path,omitempty"`
	AssetURL     string            `json:"asset_url,omitempty"`
	SidecarURLs  map[string]string `json:"sidecar_urls,omitempty"`
	MIME         string            `json:"mime,omitempty"`
	Progress     int32             `json:"progress_pct"`
	LoudnessLUFS *float32          `json:"loudness_lufs,omitempty"`
	Error        string            `json:"error,omitempty"`
	Superseded   bool              `json:"superseded,omitempty"`
}

func validateRenderOptions(o RenderOptions, d Document) error {
	return validateRenderOptionsForKind(o, d, "")
}

// ProxyRenderOptions are valid snapshot options for the immediate bounded
// proxy renderer. The encoder selects low-resolution output after snapshotting.
func ProxyRenderOptions(atUS int64, captionMode string, wordHighlight bool, censorOptions *censor.Options) RenderOptions {
	captionMode = ResolveCaptionMode(captionMode, "")
	return RenderOptions{Format: "mp4", Quality: "high", Scope: "all", FrameTimeUS: atUS, CaptionMode: captionMode, WordHighlight: wordHighlight, WordHighlightSet: wordHighlight, Censor: censorOptions}
}

func validateRenderOptionsForKind(o RenderOptions, d Document, kind string) error {
	if err := validateCanonicalRenderSettings(d.Settings); err != nil {
		return err
	}
	if err := validateOutputChoices(o, kind); err != nil {
		return err
	}
	if o.Scope != "all" && o.Scope != "range" {
		return fmt.Errorf("scope must be all or range")
	}
	if o.Scope == "range" && (o.StartUS < 0 || o.EndUS <= o.StartUS) {
		return fmt.Errorf("invalid render range")
	}
	if o.FrameTimeUS < 0 {
		return fmt.Errorf("invalid frame time")
	}
	if o.FrameTimeUS > 0 && o.FrameTimeUS >= documentDuration(d) {
		return fmt.Errorf("frame time exceeds document")
	}
	if o.WordHighlight && (o.CaptionMode != "burn" || len(d.Captions) == 0) {
		return fmt.Errorf("word highlight requires burn captions with aligned words")
	}
	if o.WordHighlight && o.HasWordHighlightOverride() {
		for _, c := range d.Captions {
			if c.Alignment != "valid" || len(c.Words) == 0 {
				return fmt.Errorf("caption %q has pending word alignment", c.ID)
			}
		}
	}
	for _, c := range d.Captions {
		wordHighlight := c.Style.WordHighlight
		if o.HasWordHighlightOverride() {
			wordHighlight = o.WordHighlight
		}
		if o.CaptionMode == "burn" && wordHighlight && (c.Alignment != "valid" || len(c.Words) == 0) {
			return fmt.Errorf("caption %q has pending word alignment", c.ID)
		}
	}
	if o.Scope == "range" && o.EndUS > documentDuration(d) {
		return fmt.Errorf("render range exceeds document")
	}
	if o.Censor != nil {
		if err := o.Censor.Valid(); err != nil {
			return err
		}
	}
	return nil
}
func documentDuration(d Document) int64 {
	var end int64
	for _, s := range d.Segments {
		if s.StartUS+s.DurationUS > end {
			end = s.StartUS + s.DurationUS
		}
	}
	return end
}

// resolveCensor normalizes an explicit editor choice. A missing choice stays
// nil; the encoder treats a missing or disabled block as no bleep and does
// not inherit the saved runtime default.
func resolveCensor(ctx context.Context, o RenderOptions) (RenderOptions, error) {
	if o.Censor == nil {
		return o, nil
	}
	o.Censor.Normalize()
	if err := o.Censor.Valid(); err != nil {
		return o, err
	}
	return o, nil
}

func resolveProjectCensor(ctx context.Context, d Document, explicit *censor.Options) (*censor.Options, error) {
	runtimeDefault := censor.FromRuntime(ctx)
	return ResolveProjectCensorSettings(d.Settings.Censor, explicit, &runtimeDefault)
}

func resolveRenderCensor(ctx context.Context, d Document, o RenderOptions) (RenderOptions, error) {
	resolved, err := resolveProjectCensor(ctx, d, o.Censor)
	if err != nil {
		return o, err
	}
	if o.CensorPatch != nil {
		resolved = o.CensorPatch.Apply(resolved)
	}
	o.Censor = resolved
	o.CensorPatch = nil
	return o, nil
}

// QueueExport validates and queues an immutable snapshot without editing the project.
func (s *Store) QueueExport(ctx context.Context, owner, project pgtype.UUID, revision int64, key string, o RenderOptions) (RenderJob, error) {
	return s.queueRender(ctx, owner, project, revision, key, "export", o, false)
}

// QueueExportFresh queues an export even when a ready export has matching
// render settings. It still replays the same operation key and deduplicates
// matching work that is already queued or processing.
func (s *Store) QueueExportFresh(ctx context.Context, owner, project pgtype.UUID, revision int64, key string, o RenderOptions) (RenderJob, error) {
	return s.queueRender(ctx, owner, project, revision, key, "export", o, true)
}

// RenderJobRevisionByOperationKey returns the frozen project revision for an
// existing export operation. The editor uses it before replay so a successful
// enqueue can be recovered even when the response containing its new revision
// was lost.
func (s *Store) RenderJobRevisionByOperationKey(ctx context.Context, owner, project pgtype.UUID, key string) (int64, bool, error) {
	if _, err := s.ResolveOwner(ctx, owner, project); err != nil {
		return 0, false, err
	}
	var revision int64
	err := func() error {
		v, err := sqlcQueries(s.db).RenderJobsRenderJobRevisionByOperationKeyArgs(ctx, project, key)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&revision, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return revision, err == nil, err
}

// QueueFrame queues a single frame at an explicit document timestamp.
func (s *Store) QueueFrame(ctx context.Context, owner, project pgtype.UUID, revision int64, key string, o RenderOptions) (RenderJob, error) {
	if o.FrameTimeUS < 0 {
		return RenderJob{}, fmt.Errorf("frame timestamp is required")
	}
	o.Scope = "range"
	o.StartUS = o.FrameTimeUS
	o.EndUS = o.FrameTimeUS + 1
	return s.queueRender(ctx, owner, project, revision, key, "frame", o, false)
}

// FrameSnapshot returns a validated immutable snapshot for a one-frame render
// without inserting a render job. The transaction and project lock are released
// before the caller starts the potentially expensive encoder work.
func (s *Store) FrameSnapshot(ctx context.Context, owner, project pgtype.UUID, revision int64, o RenderOptions) (RenderSnapshot, error) {
	if revision < 0 || o.FrameTimeUS < 0 {
		return RenderSnapshot{}, fmt.Errorf("revision and frame timestamp are required")
	}
	if o.Format != "" && o.Format != "png" && o.Format != "mp4" && o.Format != "webm" {
		return RenderSnapshot{}, fmt.Errorf("format must be png, mp4, or webm")
	}
	var err error
	o, err = resolveCensor(ctx, o)
	if err != nil {
		return RenderSnapshot{}, err
	}
	owner, err = s.ResolveOwner(ctx, owner, project)
	if err != nil {
		return RenderSnapshot{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return RenderSnapshot{}, err
	}
	defer tx.Rollback(ctx)
	snap, _, _, err := s.snapshot(ctx, tx, owner, project, true)
	if err != nil {
		return RenderSnapshot{}, err
	}
	if snap.Document, err = validateSources(ctx, tx, owner, snap.Document); err != nil {
		return RenderSnapshot{}, err
	}
	o = ResolveRenderOptions(o, snap.Document)
	if o, err = resolveRenderCensor(ctx, snap.Document, o); err != nil {
		return RenderSnapshot{}, err
	}
	if snap.Revision != revision {
		return RenderSnapshot{}, &ConflictError{CurrentRevision: snap.Revision}
	}
	if !snap.Enabled {
		return RenderSnapshot{}, ErrNotFound
	}
	o.Format = "png"
	o.Scope = "range"
	o.StartUS = o.FrameTimeUS
	o.EndUS = o.FrameTimeUS + 1
	if err = validateRenderOptionsForKind(o, snap.Document, "frame"); err != nil {
		return RenderSnapshot{}, err
	}
	envelope, err := BuildRenderSnapshotWithAssets(ctx, tx, owner, project, snap.Document, o, "frame")
	if err != nil {
		return RenderSnapshot{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return RenderSnapshot{}, err
	}
	return s.retimeFramePlayback(ctx, envelope), nil
}

// FrameSnapshotDocument builds a one-frame render envelope for a validated
// in-memory document at an existing revision. It performs read-only database
// access and never creates a render job or project history entry.
func (s *Store) FrameSnapshotDocument(ctx context.Context, viewer, project pgtype.UUID, revision int64, document Document, o RenderOptions) (RenderSnapshot, error) {
	if revision < 0 || o.FrameTimeUS < 0 {
		return RenderSnapshot{}, fmt.Errorf("revision and frame timestamp are required")
	}
	owner, err := s.ResolveOwner(ctx, viewer, project)
	if err != nil {
		return RenderSnapshot{}, err
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return RenderSnapshot{}, err
	}
	defer tx.Rollback(ctx)
	snap, _, _, err := s.snapshot(ctx, tx, owner, project, false)
	if err != nil {
		return RenderSnapshot{}, err
	}
	if !snap.Enabled {
		return RenderSnapshot{}, ErrNotFound
	}
	if snap.Revision != revision {
		return RenderSnapshot{}, &ConflictError{CurrentRevision: snap.Revision}
	}
	document, err = validateSources(ctx, tx, owner, document)
	if err != nil {
		return RenderSnapshot{}, err
	}
	o = ResolveRenderOptions(o, document)
	if o, err = resolveRenderCensor(ctx, document, o); err != nil {
		return RenderSnapshot{}, err
	}
	o.Format = "png"
	o.Scope = "range"
	o.StartUS = o.FrameTimeUS
	o.EndUS = o.FrameTimeUS + 1
	if err := validateRenderOptionsForKind(o, document, "frame"); err != nil {
		return RenderSnapshot{}, err
	}
	envelope, err := BuildRenderSnapshotWithAssets(ctx, tx, owner, project, document, o, "frame")
	if err != nil {
		return RenderSnapshot{}, err
	}
	_ = tx.Rollback(ctx)
	return s.retimeFramePlayback(ctx, envelope), nil
}

func (s *Store) queueRender(ctx context.Context, owner, project pgtype.UUID, revision int64, key, kind string, o RenderOptions, fresh bool) (RenderJob, error) {
	if revision < 0 || strings.TrimSpace(key) == "" {
		return RenderJob{}, fmt.Errorf("revision and operation key are required")
	}
	if o.Priority != 0 && (o.Priority < 1 || o.Priority > 1000) {
		return RenderJob{}, fmt.Errorf("priority must be from 1 to 1000")
	}
	var cerr error
	o, cerr = resolveCensor(ctx, o)
	if cerr != nil {
		return RenderJob{}, cerr
	}
	owner, cerr = s.ResolveOwner(ctx, owner, project)
	if cerr != nil {
		return RenderJob{}, cerr
	}
	// Source checks can start after commit. Final verification runs on the worker.
	// A long source must not stay on the caller's request deadline, or the
	// insert never happens and retry_stitch_exports has nothing to retry.
	tx, e := s.db.Begin(ctx)
	if e != nil {
		return RenderJob{}, e
	}
	defer tx.Rollback(ctx)
	snap, _, _, e := s.snapshot(ctx, tx, owner, project, true)
	if e != nil {
		return RenderJob{}, e
	}
	// Resolve a repeated operation key against the immutable job before reading
	// current project defaults. A lost response must replay the original job
	// even if project settings or runtime censor defaults have since changed.
	var existing RenderJob
	var existingOptions []byte
	e = tx.QueryRow(ctx, `SELECT id,project_revision,render_kind,status,document_snapshot,render_request_hash,render_options,COALESCE(file_path,''),superseded_at IS NOT NULL FROM stitch_jobs WHERE project_id=$1 AND export_operation_key=$2`, project, key).Scan(&existing.ID, &existing.Revision, &existing.Kind, &existing.Status, &existing.Document, &existing.RequestHash, &existingOptions, &existing.FilePath, &existing.Superseded)
	if e == nil {
		if err := json.Unmarshal(existingOptions, &existing.Options); err != nil {
			return RenderJob{}, err
		}
		candidate := renderOptionsForRetry(o, existing.Options)
		// Compare the frozen request under the same schema as the retry. Older
		// hashes predate the explicit moderate field in censor options.
		if renderRequestHash(revision, kind, candidate) != renderRequestHash(existing.Revision, existing.Kind, existing.Options) {
			return RenderJob{}, ErrIdempotency
		}
		existing.ProjectID = project
		return s.releaseRenderTx(ctx, tx, existing, o.Priority)
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return RenderJob{}, e
	}
	if snap.Document, e = validateSources(ctx, tx, owner, snap.Document); e != nil {
		return RenderJob{}, e
	}
	o = ResolveRenderOptions(o, snap.Document)
	if o, e = resolveRenderCensor(ctx, snap.Document, o); e != nil {
		return RenderJob{}, e
	}
	if kind == "export" {
		allow, cerr := ExportCensorEnabled(ctx, s.db, snap.Document)
		if cerr != nil {
			return RenderJob{}, cerr
		}
		if !allow {
			o = forceCensorOff(o)
		}
	}
	o = effectiveExportCaptions(o, snap.Document, kind)
	var job RenderJob
	opts, _ := json.Marshal(struct {
		Revision int64         `json:"revision"`
		Kind     string        `json:"kind"`
		Options  RenderOptions `json:"options"`
	}{revision, kind, o})
	optionsJSON, _ := json.Marshal(o)
	requestHash := renderRequestHash(revision, kind, o)
	settingsHash := ""
	if kind == "export" {
		// Settings identity deliberately excludes the project revision while
		// retaining every output-affecting option, including censor settings.
		settingsHash = renderRequestHash(0, "export", o)
	}
	// Serialize requests with the same project/kind/request identity so two
	// concurrent calls cannot both miss the in-flight dedupe lookup.
	lockRequest := requestHash
	if kind == "export" {
		lockRequest = "title:" + snap.Document.Title
	}
	lockKey := fmt.Sprintf("%x:%s:%s", project.Bytes, kind, lockRequest)
	if _, e = sqlcQueries(tx).RenderJobsQueueRender2Args(ctx, lockKey); e != nil {
		return RenderJob{}, e
	}
	e = tx.QueryRow(ctx, `SELECT id,project_revision,render_kind,status,document_snapshot,render_request_hash,render_options,COALESCE(file_path,''),superseded_at IS NOT NULL FROM stitch_jobs WHERE project_id=$1 AND export_operation_key=$2`, project, key).Scan(&job.ID, &job.Revision, &job.Kind, &job.Status, &job.Document, &job.RequestHash, &opts, &job.FilePath, &job.Superseded)
	if e == nil {
		if job.RequestHash != requestHash {
			return RenderJob{}, ErrIdempotency
		}
		_ = json.Unmarshal(opts, &job.Options)
		job.ProjectID = project
		return s.releaseRenderTx(ctx, tx, job, o.Priority)
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return RenderJob{}, e
	}
	// Previews and frames dedupe only identical immutable requests so distinct
	// ranges/times can render side by side. Exports also reuse a ready result
	// when its settings match and its output file is still available.
	if kind == "export" {
		readyReuse := " OR (status='ready' AND superseded_at IS NULL AND file_path<>''"
		if (o.Censor != nil && o.Censor.Enabled) || len(snap.Document.Captions) > 0 {
			readyReuse += " AND censor_result->>'timing_version'='" + censor.TimingVersion + "'"
		}
		if o.Censor != nil && o.Censor.Enabled {
			readyReuse += " AND censor_result->'audio_verification'->>'method'='" + censor.AudioVerificationMethod + "' AND censor_result->>'status'='ok'"
		}
		readyReuse += ")"
		if fresh {
			readyReuse = ""
		}
		rows, queryErr := tx.Query(ctx, `SELECT id,project_revision,render_kind,status,document_snapshot,render_request_hash,render_options,COALESCE(file_path,''),superseded_at IS NOT NULL FROM stitch_jobs WHERE project_id=$1 AND title=$2 AND render_kind=$3 AND render_request_hash=$4 AND (status IN ('queued','processing')`+readyReuse+`) ORDER BY CASE WHEN status IN ('queued','processing') THEN 0 ELSE 1 END, superseded_at NULLS FIRST, created_at DESC FOR UPDATE`, project, snap.Document.Title, kind, requestHash)
		if queryErr != nil {
			e = queryErr
		} else {
			e = pgx.ErrNoRows
			for rows.Next() {
				var candidate RenderJob
				var candidateOptions []byte
				if scanErr := rows.Scan(&candidate.ID, &candidate.Revision, &candidate.Kind, &candidate.Status, &candidate.Document, &candidate.RequestHash, &candidateOptions, &candidate.FilePath, &candidate.Superseded); scanErr != nil {
					e = scanErr
					break
				}
				if candidate.Status == "ready" && !candidate.Superseded {
					info, statErr := os.Stat(candidate.FilePath)
					if statErr != nil || !info.Mode().IsRegular() {
						continue
					}
				}
				job = candidate
				opts = candidateOptions
				e = nil
				break
			}
			if rowsErr := rows.Err(); rowsErr != nil && (e == nil || errors.Is(e, pgx.ErrNoRows)) {
				e = rowsErr
			}
			rows.Close()
		}
	} else {
		e = func() error {
			v, err := sqlcQueries(tx).RenderJobsQueueRender4Args(ctx, project, kind, requestHash)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&job.ID, v.ID); err != nil {
				return err
			}
			if err = sqlcAssign(&job.Revision, v.ProjectRevision); err != nil {
				return err
			}
			if err = sqlcAssign(&job.Kind, v.RenderKind); err != nil {
				return err
			}
			if err = sqlcAssign(&job.Status, v.Status); err != nil {
				return err
			}
			if err = sqlcAssign(&job.Document, v.DocumentSnapshot); err != nil {
				return err
			}
			if err = sqlcAssign(&job.RequestHash, v.RenderRequestHash); err != nil {
				return err
			}
			if err = sqlcAssign(&opts, v.RenderOptions); err != nil {
				return err
			}
			return nil
		}()
	}
	if e == nil {
		_ = json.Unmarshal(opts, &job.Options)
		job.ProjectID = project
		return s.releaseRenderTx(ctx, tx, job, o.Priority)
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return RenderJob{}, e
	}
	if snap.Revision != revision {
		return RenderJob{}, &ConflictError{CurrentRevision: snap.Revision}
	}
	if !snap.Enabled {
		return RenderJob{}, ErrNotFound
	}
	if e = validateRenderOptionsForKind(o, snap.Document, kind); e != nil {
		return RenderJob{}, e
	}
	envelope, e := BuildRenderSnapshotWithAssets(ctx, tx, owner, project, snap.Document, o, kind)
	if e != nil {
		return RenderJob{}, e
	}
	doc, _ := json.Marshal(envelope)
	e = func() error {
		v, err := sqlcQueries(tx).RenderJobsQueueRender5Args(ctx, owner, snap.Document.Title, o.Format, o.Quality, []byte("[]"), project, key, kind, revision, doc, optionsJSON, requestHash, o.StartUS, o.EndUS, o.FrameTimeUS, settingsHash)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&job.ID, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&job.Status, v.Status); err != nil {
			return err
		}
		return nil
	}()
	if e != nil {
		return RenderJob{}, e
	}
	job.ProjectID = project
	job.Revision = revision
	job.Kind = kind
	job.Options = o
	job.Document = doc
	job.RequestHash = requestHash
	if e = queuePriority(ctx, db.New(tx), job.ID, initialRenderPriority(kind, envelope, o)); e != nil {
		return RenderJob{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return RenderJob{}, e
	}
	hintExportTiming(exportTimingHints, job)
	_, _ = s.db.Exec(ctx, "SELECT pg_notify('stitch_jobs', $1)", job.ID.String())
	return job, nil
}

var exportTimingHints = make(chan pgtype.UUID, 64)

// ExportTimingHints carries only committed job IDs. A full queue or a restart
// leaves the usual source checks to preflight. Never delay an enqueue for it.
func ExportTimingHints() <-chan pgtype.UUID { return exportTimingHints }

func hintExportTiming(hints chan<- pgtype.UUID, job RenderJob) {
	if job.Kind != "export" || job.Status != "queued" || job.Options.Censor == nil || !job.Options.Censor.Enabled {
		return
	}
	select {
	case hints <- job.ID:
	default:
	}
}

// With no caption track, the renderer skips the burn pass. Make a review
// approval reuse the same render as a captionless request for this cut.
func effectiveExportCaptions(o RenderOptions, d Document, kind string) RenderOptions {
	if kind == "export" && len(d.Captions) == 0 && o.CaptionMode == "burn" && !o.WordHighlight {
		o.CaptionMode = "none"
	}
	return o
}

func renderRequestHash(revision int64, kind string, o RenderOptions) string {
	opts, _ := json.Marshal(struct {
		Revision int64         `json:"revision"`
		Kind     string        `json:"kind"`
		Options  RenderOptions `json:"options"`
	}{revision, kind, o})
	sum := sha256.Sum256(opts)
	return hex.EncodeToString(sum[:])
}

// OutputSettingsHash returns the stable identity for an export's normalized render settings.
func OutputSettingsHash(o RenderOptions) string { return renderRequestHash(0, "export", o) }

// releaseRenderTx drops the open transaction before returning an existing job.
// A queued replay stores the requested priority in that same transaction.
func (s *Store) releaseRenderTx(ctx context.Context, tx pgx.Tx, job RenderJob, priority int) (RenderJob, error) {
	if priority >= 1 && priority <= 1000 && job.Status == "queued" && job.ID.Valid && tx != nil {
		if err := queuePriority(ctx, db.New(tx), job.ID, priority); err != nil {
			_ = tx.Rollback(ctx)
			return RenderJob{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return RenderJob{}, err
		}
		return job, nil
	}
	if tx != nil {
		_ = tx.Rollback(ctx)
	}
	return job, nil
}

// Match the queue's portrait or under-one-minute rule using the frozen
// timeline. The DB's legacy detector expects top-level dimensions. Reserve
// 90..99 for automatic short exports, leaving manual and retry order intact.
func initialRenderPriority(kind string, snap RenderSnapshot, o RenderOptions) int {
	if kind != "export" || o.Priority != 0 {
		return o.Priority
	}
	d := snap.Timeline.DurationUS
	if o.Scope == "range" {
		d = o.EndUS - o.StartUS
	}
	portrait := snap.Document.Width > 0 && snap.Document.Height > snap.Document.Width
	if !portrait && (d <= 0 || d >= 60_000_000) {
		return 0
	}
	if d <= 0 {
		return 99
	}
	return 90 + int(min((d-1)/30_000_000, 9))
}

// queuePriority stores a queue order before the insert transaction commits.
// Zero leaves the column default. The value is not part of the render hash.
func queuePriority(ctx context.Context, q *db.Queries, id pgtype.UUID, priority int) error {
	if q == nil || priority == 0 || !id.Valid {
		return nil
	}
	if priority < 1 || priority > 1000 {
		return fmt.Errorf("priority must be from 1 to 1000")
	}
	return q.SetStitchJobQueuePriority(ctx, &db.SetStitchJobQueuePriorityParams{
		Priority: int32(priority),
		ID:       id,
	})
}

// ListRenderJobs returns recent render jobs for a project the caller may view.
// View-only viewers fail ResolveOwner; that write error is not a missing project.
func (s *Store) ListRenderJobs(ctx context.Context, owner, project pgtype.UUID) ([]RenderJob, error) {
	owner, err := s.ResolveViewOwner(ctx, owner, project)
	if err != nil {
		return nil, err
	}
	rows, err := sqlcQueries(s.db).RenderJobsListRenderJobsArgs(ctx, project, owner)
	if err != nil {
		return nil, err
	}
	var ids []pgtype.UUID
	for _, sqlcRow := range rows {
		var id pgtype.UUID
		if err := sqlcAssign(&id, sqlcRow); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err != nil {
		return nil, err
	}
	out := make([]RenderJob, 0, len(ids))
	for _, id := range ids {
		job, err := s.GetRenderJob(ctx, owner, id)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, nil
}

// GetRenderJob returns a render job only when it belongs to the owner.
func (s *Store) GetRenderJob(ctx context.Context, owner, id pgtype.UUID) (RenderJob, error) {
	if s != nil && s.db != nil {
		projectID, lookupErr := s.db.Queries(ctx).StitchJobProjectID(ctx, id)
		if lookupErr != nil && !errors.Is(lookupErr, pgx.ErrNoRows) {
			return RenderJob{}, lookupErr
		}
		if lookupErr == nil && projectID.Valid {
			if acting, resolveErr := s.ResolveOwner(ctx, owner, projectID); resolveErr == nil {
				owner = acting
			} else if !errors.Is(resolveErr, ErrNotFound) {
				return RenderJob{}, resolveErr
			}
		}
	}
	var j RenderJob
	var doc []byte
	var format, quality string
	var project pgtype.UUID
	var opts RenderOptions
	var filePath, lastError *string
	var progress *int32
	var optsRaw []byte
	var revision *int64
	var requestHash *string
	if e := func() error {
		v, err := sqlcQueries(s.db).RenderJobsGetRenderJobArgs(ctx, id, owner)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&j.ID, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&project, v.ProjectID); err != nil {
			return err
		}
		if err = sqlcAssign(&revision, v.ProjectRevision); err != nil {
			return err
		}
		if err = sqlcAssign(&j.Kind, v.RenderKind); err != nil {
			return err
		}
		if err = sqlcAssign(&j.Status, v.Status); err != nil {
			return err
		}
		if err = sqlcAssign(&doc, v.DocumentSnapshot); err != nil {
			return err
		}
		if err = sqlcAssign(&format, v.Format); err != nil {
			return err
		}
		if err = sqlcAssign(&quality, v.Quality); err != nil {
			return err
		}
		if err = sqlcAssign(&optsRaw, v.RenderOptions); err != nil {
			return err
		}
		if err = sqlcAssign(&requestHash, v.RenderRequestHash); err != nil {
			return err
		}
		if err = sqlcAssign(&filePath, v.FilePath); err != nil {
			return err
		}
		if err = sqlcAssign(&progress, v.ProgressPct); err != nil {
			return err
		}
		if err = sqlcAssign(&lastError, v.LastError); err != nil {
			return err
		}
		if err = sqlcAssign(&j.Superseded, v.Column14); err != nil {
			return err
		}
		if err = sqlcAssign(&j.LoudnessLUFS, v.LoudnessLufs); err != nil {
			return err
		}
		return nil
	}(); e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			return RenderJob{}, ErrNotFound
		}
		return RenderJob{}, e
	}
	j.ProjectID = project
	if revision != nil {
		j.Revision = *revision
	}
	if requestHash != nil {
		j.RequestHash = *requestHash
	}
	j.Document = doc
	j.Options = opts
	_ = json.Unmarshal(optsRaw, &j.Options)
	j.Options.Format = format
	j.Options.Quality = quality
	if filePath != nil {
		j.FilePath = *filePath
		if j.Status == "ready" && !j.Superseded && j.FilePath != "" {
			j.AssetURL = "/api/stitch/" + j.ID.String() + "/stream"
		}
	}
	if progress != nil {
		j.Progress = *progress
	}
	if lastError != nil {
		j.Error = *lastError
	}
	if j.Kind == "frame" {
		j.MIME = "image/png"
	} else if format == "webm" {
		j.MIME = "video/webm"
	} else {
		j.MIME = "video/mp4"
	}
	j.SidecarURLs = renderSidecarURLs(j.ID, j.Status, j.Options.CaptionMode)
	return j, nil
}

func renderSidecarURLs(id pgtype.UUID, status, mode string) map[string]string {
	if status != "ready" || (mode != "srt" && mode != "vtt") {
		return nil
	}
	return map[string]string{mode: "/api/stitch/" + id.String() + "/captions?format=" + mode}
}

var _ = db.DatabaseConnection{}
