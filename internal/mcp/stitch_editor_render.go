package mcp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/encode"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/pkg/censor"
)

// stitchFrameRawBudget matches get_video_frames. MCP JSON base64 expands bytes by four thirds.
const stitchFrameRawBudget = (6 << 20) * 3 / 4

const exportCensorDescription = "Word timing runs automatically for every transcribed show. A missing word time stops the export before encoding. An inconclusive source check keeps the existing word mute and records a warning. Without an explicit priority, portrait and under-one-minute exports go first. The render inherits the project's censor settings, then the server defaults. Setting censor.enabled=false makes an uncensored render. YouTube accepts an uncensored upload only when every source show is marked uncensored. Exports made entirely from shows marked uncensored, including Redbar, render without beeps."
const stitchRenderHydration = "For a legacy project without a canonical document, the first render call imports its stored segments into the editor document and enables the editor. This metadata update creates no render job or output file."

const (
	stitchFrameTooLarge = "image is too large"
	stitchFrameMissing  = "image unavailable"
	stitchMediaTooLarge = "file is too large for the tool result"
)

// stitchFrameURLTTL is the longest a signed frame-still URL may live.
const stitchFrameURLTTL = time.Hour

// stitchMediaByteBudget is the largest preview or export inlined in a tool result.
// The frame PNG path keeps stitchFrameRawBudget. Bigger media stays on disk.
const stitchMediaByteBudget int64 = 8 << 20

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

type stitchExportArgs struct {
	ProjectID     string `json:"project_id" jsonschema:"Owned Stitch project UUID"`
	Revision      *int64 `json:"revision" jsonschema:"Explicit project revision to render"`
	OperationKey  string `json:"operation_key" jsonschema:"Idempotency key, at most 200 characters"`
	WordHighlight *bool  `json:"word_highlight,omitempty" jsonschema:"Optional project-wide word-highlight override; omit to use caption styles."`
	Priority      int    `json:"priority,omitempty" jsonschema:"Optional queue order stored with the job. Lower number renders first: 1 = top of the queue, 900 = bottom. Omit to keep the normal queue priority."`
	stitch.RenderOptions
	Censor *stitchCensorArgs `json:"censor,omitempty" jsonschema:"Optional partial override of saved project/server censor settings. Omit to inherit; omitted fields in a supplied object retain saved values. Pass enabled false to explicitly disable."`
}

func (a stitchExportArgs) options() stitch.RenderOptions {
	opts := a.RenderOptions
	opts.Priority = a.Priority
	if a.WordHighlight != nil {
		opts.WordHighlight, opts.WordHighlightSet = *a.WordHighlight, true
	}
	return opts
}

type stitchPreviewArgs struct {
	ProjectID     string            `json:"project_id" jsonschema:"Owned Stitch project UUID"`
	Revision      *int64            `json:"revision" jsonschema:"Explicit project revision to render"`
	StartUS       int64             `json:"start_us" jsonschema:"Preview range start in microseconds. The range may be at most 4 seconds."`
	EndUS         int64             `json:"end_us" jsonschema:"Preview range end in microseconds. The range may be at most 4 seconds."`
	FrameTimeUS   *int64            `json:"frame_time_us,omitempty" jsonschema:"Optional timestamp to center the preview around, in microseconds; defaults to the range midpoint."`
	CaptionMode   string            `json:"caption_mode,omitempty" jsonschema:"Caption handling: explicit request, otherwise the saved project mode, then burn. Only burned captions appear in visual previews."`
	WordHighlight *bool             `json:"word_highlight,omitempty" jsonschema:"Optional project-wide word-highlight override; omit to use caption styles."`
	Censor        *stitchCensorArgs `json:"censor,omitempty" jsonschema:"Optional partial override of saved project/server censor settings. Omit to inherit; omitted fields in a supplied object retain saved values. Pass enabled false to explicitly disable."`
}

// stitchCensorArgs keeps the nested MCP object optional. The shared censor.Options
// has non-optional JSON fields, which would make the tool schema require every
// tuning field even when the caller only wants to set enabled.
type stitchCensorArgs struct {
	Enabled  *bool    `json:"enabled,omitempty" jsonschema:"Enable censoring; false explicitly disables it."`
	Mode     string   `json:"mode,omitempty" jsonschema:"Censor mode override."`
	Mask     string   `json:"mask,omitempty" jsonschema:"Censor mask override."`
	Moderate *bool    `json:"moderate,omitempty" jsonschema:"Include moderate language and abbreviations in addition to strong profanity and slurs."`
	Mild     *bool    `json:"mild,omitempty" jsonschema:"Include both mild and moderate terms."`
	Extra    *string  `json:"extra,omitempty" jsonschema:"Additional terms; empty string clears saved additional terms."`
	Allow    *string  `json:"allow,omitempty" jsonschema:"Allowed terms; an explicit empty string allows no terms."`
	PadMS    *float64 `json:"pad_ms,omitempty" jsonschema:"Censor padding in milliseconds."`
	ToneHz   *float64 `json:"tone_hz,omitempty" jsonschema:"Bleep tone frequency in hertz."`
	Clip     *string  `json:"clip,omitempty" jsonschema:"Clip filter override; empty string clears the saved clip."`
}

func (a *stitchCensorArgs) options(base censor.Options) *censor.Options {
	if a == nil {
		return nil
	}
	// Fields the caller left out keep the saved filter. {enabled:true} must
	// not wipe allow, pad, or mode.
	out := base
	if a.Enabled != nil {
		out.Enabled = *a.Enabled
	}
	if a.Mode != "" {
		out.Mode = a.Mode
	}
	if a.Mask != "" {
		out.Mask = a.Mask
	}
	if a.Extra != nil {
		out.Extra = *a.Extra
	}
	if a.Allow != nil {
		out.Allow = *a.Allow
	}
	if a.Clip != nil {
		out.Clip = *a.Clip
	}
	if a.Moderate != nil {
		out.Moderate = *a.Moderate
	}
	if a.Mild != nil {
		out.Mild = *a.Mild
	}
	if a.PadMS != nil {
		out.PadMS = *a.PadMS
	}
	if a.ToneHz != nil {
		out.ToneHz = *a.ToneHz
	}
	out.Normalize()
	return &out
}

func censorBaseForDocument(document stitch.Document, runtimeDefault censor.Options) censor.Options {
	if document.Settings.Censor != nil {
		return *document.Settings.Censor
	}
	return runtimeDefault
}

// applyStitchCensorArg preserves field presence for queue-time resolution.
// A nil argument leaves the options unchanged so the store can inherit defaults.
func applyStitchCensorArg(opts stitch.RenderOptions, arg *stitchCensorArgs) stitch.RenderOptions {
	if arg == nil {
		return opts
	}
	opts.CensorPatch = arg.overrides()
	return opts
}

func (a *stitchCensorArgs) overrides() *stitch.CensorOverrides {
	if a == nil {
		return nil
	}
	if a.Enabled == nil && a.Mode == "" && a.Mask == "" && a.Moderate == nil && a.Mild == nil && a.Extra == nil && a.Allow == nil && a.PadMS == nil && a.ToneHz == nil && a.Clip == nil {
		return nil
	}
	out := &stitch.CensorOverrides{Enabled: a.Enabled, Moderate: a.Moderate, Mild: a.Mild, Allow: a.Allow, PadMS: a.PadMS, ToneHz: a.ToneHz}
	if a.Mode != "" {
		out.Mode = &a.Mode
	}
	if a.Mask != "" {
		out.Mask = &a.Mask
	}
	out.Extra = a.Extra
	out.Clip = a.Clip
	return out
}

type stitchFrameArgs struct {
	ProjectID     string            `json:"project_id" jsonschema:"Owned Stitch project UUID"`
	Revision      *int64            `json:"revision" jsonschema:"Explicit project revision to render"`
	OperationKey  string            `json:"operation_key" jsonschema:"Idempotency key, at most 200 characters"`
	FrameTimeUS   *int64            `json:"frame_time_us" jsonschema:"Timestamp of the single frame in microseconds"`
	Format        string            `json:"format,omitempty" jsonschema:"Frame format: png by default. mp4 and webm are ignored for compatibility."`
	Quality       string            `json:"quality,omitempty" jsonschema:"Use an export quality preset. Frame stills stay on the project canvas at every quality."`
	CaptionMode   string            `json:"caption_mode,omitempty" jsonschema:"Caption handling: explicit request, otherwise the saved project mode, then burn. Only burned captions appear in visual previews."`
	WordHighlight *bool             `json:"word_highlight,omitempty" jsonschema:"Optional project-wide word-highlight override; omit to use caption styles."`
	StartUS       *int64            `json:"start_us,omitempty" jsonschema:"Not supported. stitch_frame renders one instant; use stitch_preview for a range."`
	EndUS         *int64            `json:"end_us,omitempty" jsonschema:"Not supported. stitch_frame renders one instant; use stitch_preview for a range."`
	Censor        *stitchCensorArgs `json:"censor,omitempty" jsonschema:"Optional partial override of saved project/server censor settings. Omit to inherit; omitted fields in a supplied object retain saved values. Pass enabled false to explicitly disable."`
}

type captionFramePreviewArgs struct {
	ProjectID string `json:"project_id" jsonschema:"Owned Stitch project UUID"`
	Revision  *int64 `json:"revision" jsonschema:"Explicit project revision to render"`
	TimeUS    *int64 `json:"time_us" jsonschema:"Timestamp of the caption preview frame in microseconds"`
}

type stitchRenderArgs struct {
	ProjectID     string
	Revision      *int64
	OperationKey  string
	FrameTimeUS   *int64
	RenderOptions stitch.RenderOptions
}
type stitchRenderStatusArgs struct {
	ProjectID string `json:"project_id"`
	JobID     string `json:"job_id"`
}

func mcpRenderJobResponse(job stitch.RenderJob) map[string]any {
	result := map[string]any{"id": job.ID, "project_id": job.ProjectID, "revision": job.Revision, "kind": job.Kind, "status": job.Status, "options": job.Options, "mime": job.MIME, "progress": job.Progress}
	if job.AssetURL != "" {
		result["asset_url"] = mcpStitchAssetURL(job)
	}
	if len(job.SidecarURLs) > 0 {
		result["sidecar_urls"] = job.SidecarURLs
	}
	if job.Error != "" {
		result["error"] = job.Error
	}
	if job.Kind == "export" && job.Status == "ready" && job.LoudnessLUFS != nil {
		result["loudness_lufs"] = *job.LoudnessLUFS
		result["loudness_source"] = "rendered_export"
	}
	return result
}

// mcpStitchAssetURL signs ready frame, preview, and export assets for one hour.
func mcpStitchAssetURL(job stitch.RenderJob) string {
	id := job.ID.String()
	base := "/api/stitch/" + id + "/stream"
	if (job.Kind != "frame" && job.Kind != "preview" && job.Kind != "export") || job.Status != "ready" || !job.ID.Valid {
		return base
	}
	signed, err := SignStitchAssetURL(id, job.Kind, time.Now())
	if err != nil {
		return base
	}
	return signed
}

func stitchFrameSecret() string {
	return strings.TrimSpace(os.Getenv("SESSION_SECRET"))
}

func stitchAssetMAC(secret, jobID, kind string, exp int64) string {
	return stitchPathAssetMAC(secret, jobID, kind, "stream", exp)
}

func stitchPathAssetMAC(secret, jobID, kind, action string, exp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("GET\n/api/stitch/" + jobID + "/" + action + "\n" + kind + "\n" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func stitchFrameMAC(secret, jobID string, exp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("GET\n/api/stitch/" + jobID + "/stream\n" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

// StitchFrameMAC is the hex HMAC for GET /api/stitch/{id}/stream at exp.
// Callers must keep exp within an hour; ValidStitchFrameSignature enforces that.
func StitchFrameMAC(jobID string, exp int64) (string, error) {
	secret := stitchFrameSecret()
	if secret == "" {
		return "", fmt.Errorf("session secret is not configured")
	}
	jobID = strings.TrimSpace(jobID)
	if jobID == "" || strings.ContainsAny(jobID, "\r\n/?#&") {
		return "", fmt.Errorf("invalid job id")
	}
	return stitchFrameMAC(secret, jobID, exp), nil
}

// SignStitchAssetURL signs a ready render stream URL for at most one hour.
func SignStitchAssetURL(jobID, kind string, now time.Time) (string, error) {
	if kind != "preview" && kind != "frame" && kind != "export" {
		return "", fmt.Errorf("invalid render asset kind")
	}
	if kind == "frame" {
		return SignStitchFrameURL(jobID, now)
	}
	exp := now.Add(stitchFrameURLTTL).Unix()
	secret := stitchFrameSecret()
	if secret == "" {
		return "", fmt.Errorf("session secret is not configured")
	}
	jobID = strings.TrimSpace(jobID)
	if jobID == "" || strings.ContainsAny(jobID, "\r\n/?#&") {
		return "", fmt.Errorf("invalid job id")
	}
	sig := stitchAssetMAC(secret, jobID, kind, exp)
	q := url.Values{}
	q.Set("exp", strconv.FormatInt(exp, 10))
	q.Set("sig", sig)
	q.Set("kind", kind)
	return "/api/stitch/" + jobID + "/stream?" + q.Encode(), nil
}

// SignStitchFrameURL returns a stream URL that expires one hour after now.
func SignStitchFrameURL(jobID string, now time.Time) (string, error) {
	exp := now.Add(stitchFrameURLTTL).Unix()
	sig, err := StitchFrameMAC(jobID, exp)
	if err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("exp", strconv.FormatInt(exp, 10))
	q.Set("sig", sig)
	return "/api/stitch/" + strings.TrimSpace(jobID) + "/stream?" + q.Encode(), nil
}

// ValidStitchFrameSignature reports whether sig authorizes jobID at now.
// Expired signatures and signatures dated more than an hour ahead fail.
func ValidStitchFrameSignature(jobID, expText, sig string, now time.Time) bool {
	return validStitchSignature(jobID, "", expText, sig, now, true)
}

// ValidStitchAssetSignature validates a URL bound to one render kind.
func ValidStitchAssetSignature(jobID, kind, expText, sig string, now time.Time) bool {
	if kind == "frame" {
		return ValidStitchFrameSignature(jobID, expText, sig, now)
	}
	return validStitchSignature(jobID, kind, expText, sig, now, false)
}

func validStitchSignature(jobID, kind, expText, sig string, now time.Time, legacyFrame bool) bool {
	if stitchFrameSecret() == "" {
		return false
	}
	if kind != "preview" && kind != "export" && !(legacyFrame && kind == "") {
		return false
	}
	jobID = strings.TrimSpace(jobID)
	expText = strings.TrimSpace(expText)
	sig = strings.TrimSpace(sig)
	exp, err := strconv.ParseInt(expText, 10, 64)
	if err != nil || jobID == "" || sig == "" {
		return false
	}
	expTime := time.Unix(exp, 0)
	if !expTime.After(now) || expTime.After(now.Add(stitchFrameURLTTL)) {
		return false
	}
	wantHex := stitchAssetMAC(stitchFrameSecret(), jobID, kind, exp)
	if legacyFrame {
		wantHex = stitchFrameMAC(stitchFrameSecret(), jobID, exp)
	}
	want, err := hex.DecodeString(wantHex)
	got, err2 := hex.DecodeString(sig)
	if err != nil || err2 != nil || len(want) == 0 || len(got) != len(want) {
		return false
	}
	return hmac.Equal(got, want)
}

// SignStitchDownloadURL creates a capability bound to the attachment path and render kind.
func SignStitchDownloadURL(jobID, kind string, now time.Time) (string, error) {
	if kind != "frame" && kind != "preview" && kind != "export" {
		return "", fmt.Errorf("invalid render asset kind")
	}
	if _, err := StitchFrameMAC(jobID, now.Unix()); err != nil {
		return "", err
	}
	exp := now.Add(stitchFrameURLTTL).Unix()
	q := url.Values{"kind": {kind}, "exp": {strconv.FormatInt(exp, 10)}, "sig": {stitchPathAssetMAC(stitchFrameSecret(), jobID, kind, "download", exp)}}
	return "/api/stitch/" + jobID + "/download?" + q.Encode(), nil
}

// ValidStitchDownloadSignature never accepts a stream-path signature.
func ValidStitchDownloadSignature(jobID, kind, expText, sig string, now time.Time) bool {
	if kind != "frame" && kind != "preview" && kind != "export" {
		return false
	}
	exp, err := strconv.ParseInt(expText, 10, 64)
	if err != nil || stitchFrameSecret() == "" || !time.Unix(exp, 0).After(now) || time.Unix(exp, 0).After(now.Add(stitchFrameURLTTL)) {
		return false
	}
	want, _ := hex.DecodeString(stitchPathAssetMAC(stitchFrameSecret(), jobID, kind, "download", exp))
	got, err := hex.DecodeString(sig)
	return err == nil && len(got) == len(want) && hmac.Equal(got, want)
}

func registerStitchEditorRenderTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	captionModes := " Caption modes: " + strings.Join(stitch.CaptionModes.Values(), ", ") + "."
	qualities := " Quality presets: " + strings.Join(stitch.ExportQualities.Values(), ", ") + "."
	formats := " Video formats: " + strings.Join(stitch.ExportFormats.Values(), ", ") + "."
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_export", Description: "Queue an immutable export of an owned Stitch project at an explicit revision. Quality preview renders 480p with a fast encoder for timing, effects, and censor checks. Requires mcp:write; this edits no document. " + exportCensorDescription + " Lower number renders first: 1 = top of the queue, 900 = bottom." + formats + qualities + captionModes}, stitchExportMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_preview", Description: "Render and return an immediate bounded MP4 preview for an owned Stitch project revision. The range is at most 4 seconds and output is low resolution. No render job or output file is created. The result includes video bytes an agent cannot play; stitch_audio_preview returns a signed WAV URL for the same mix. Uses the project's saved censor setting or creation default unless explicitly overridden. " + stitchRenderHydration + " Requires mcp:write." + captionModes}, stitchPreviewMCP(dbc))
	registerStitchAudioTools(srv, dbc)
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_frame", Description: "Render and return one PNG frame immediately at an explicit timestamp for an owned Stitch revision. Returns image content and canvas metadata; it does not create a render job or output file. Uses the project's saved censor setting or creation default unless explicitly overridden. Accepted fields: project_id, revision, operation_key, frame_time_us, format, quality, caption_mode, word_highlight, censor. Do not pass scope; start_us/end_us are rejected. Frames render one instant; use stitch_preview for a range. " + stitchRenderHydration + " Requires mcp:write." + qualities + captionModes}, stitchFrameMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "preview_caption_frame", Description: "Render one caption preview PNG for an owned Stitch project revision and return a signed asset_url. Uses the direct CPU frame renderer and bounded private cache; creates no render job. Requires mcp:write."}, previewCaptionFrameMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_render_status", Description: "Read status for an owned Stitch render job. A ready frame returns canvas width, height, and segment layout; its PNG is included as image content when it fits the 4.5 MiB inline limit. If the image is missing or too large, the status includes an error and still provides asset_url. The signed asset_url expires within one hour; prepend the public base URL to fetch it, or use an authenticated MCP token for an accessible render. Requires mcp:read."}, stitchRenderStatusMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_export_download", Description: "Get an absolute signed download URL for an accessible ready Stitch frame, preview, or export. Expires in one hour; supports HEAD and Range. Requires mcp:read."}, getExportDownloadMCP(dbc))
	registerYouTubePublishTool(srv, dbc)
	registerStitchBatchTools(srv, dbc)
}

func previewCaptionFrameMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *captionFramePreviewArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *captionFramePreviewArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil || in.Revision == nil || *in.Revision < 0 || in.TimeUS == nil || *in.TimeUS < 0 {
			return nil, nil, fmt.Errorf("project_id, revision, and time_us are required")
		}
		projectID, err := uuid.Parse(strings.TrimSpace(in.ProjectID))
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		token := tokenFrom(ctx)
		if token == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		out, cacheID, err := renderCaptionSample(ctx, dbc, token.UserID, projectID, in)
		if err != nil {
			return nil, nil, err
		}
		link, err := SignStitchFrameURL(cacheID, time.Now())
		if err != nil {
			return nil, nil, err
		}
		out["asset_url"] = link
		return jsonResult(out)
	}
}
func renderCaptionSample(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, projectID uuid.UUID, in *captionFramePreviewArgs) (map[string]any, string, error) {
	project := pgtype.UUID{Bytes: projectID, Valid: true}
	options := stitch.RenderOptions{Format: "png", Quality: "high", CaptionMode: "burn", Scope: "range", FrameTimeUS: *in.TimeUS, StartUS: *in.TimeUS, EndUS: *in.TimeUS + 1}
	snapshot, err := stitch.NewStore(dbc).FrameSnapshot(ctx, owner, project, *in.Revision, options)
	if err != nil {
		return nil, "", err
	}
	fingerprint, err := stitch.CaptionFrameSourceFingerprint(ctx, dbc, snapshot)
	if err != nil {
		return nil, "", err
	}
	cacheID, cached := stitch.CaptionFramePreviewCacheIDWithFingerprint(owner.String(), projectID.String(), fingerprint, *in.Revision, snapshot, *in.TimeUS)
	if !cached {
		exportsDir := strings.TrimSpace(os.Getenv("EXPORTS_DIR"))
		if exportsDir == "" {
			exportsDir = "/exports"
		}
		png, err := encode.RenderCanonicalFrame(ctx, dbc.Queries(ctx), exportsDir, storage.MediaRoot(), snapshot, *in.TimeUS)
		if err != nil {
			return nil, "", err
		}
		if len(png) == 0 || !bytes.HasPrefix(png, pngSignature) {
			return nil, "", fmt.Errorf("renderer returned an invalid PNG")
		}
		cacheID, err = stitch.CacheCaptionFramePreviewForViewerWithFingerprint(owner.String(), projectID.String(), fingerprint, *in.Revision, snapshot, *in.TimeUS, png)
		if err != nil {
			return nil, "", err
		}
	}
	return map[string]any{"project_id": projectID.String(), "revision": *in.Revision, "time_us": *in.TimeUS, "mime": "image/png", "cache_ttl_seconds": int64(time.Hour.Seconds())}, cacheID, nil
}

func stitchPreviewMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchPreviewArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *stitchPreviewArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil {
			return nil, nil, fmt.Errorf("preview arguments are required")
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in.Revision == nil || *in.Revision < 0 || in.StartUS < 0 || in.EndUS <= in.StartUS || in.EndUS-in.StartUS > 4_000_000 {
			return nil, nil, fmt.Errorf("project_id, revision, and a preview range of at most 4 seconds are required")
		}
		if in.FrameTimeUS != nil && (*in.FrameTimeUS < in.StartUS || *in.FrameTimeUS >= in.EndUS) {
			return nil, nil, fmt.Errorf("preview frame_time_us must be inside [start_us, end_us)")
		}
		projectID, err := uuid.Parse(in.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		owner := tokenFrom(ctx).UserID
		project := pgtype.UUID{Bytes: projectID, Valid: true}
		store := stitch.NewStore(dbc)
		if _, err = store.Enable(ctx, owner, project); err != nil {
			return nil, nil, err
		}
		frameTime := in.StartUS + (in.EndUS-in.StartUS)/2
		if in.FrameTimeUS != nil {
			frameTime = *in.FrameTimeUS
		}
		current, getErr := store.Get(ctx, owner, project)
		if getErr != nil {
			return nil, nil, getErr
		}
		captions := stitch.ResolveCaptionMode(in.CaptionMode, current.Document.Settings.CaptionMode)
		options := stitch.ProxyRenderOptions(frameTime, captions, false, in.Censor.options(censorBaseForDocument(current.Document, censor.FromRuntime(ctx))))
		if in.WordHighlight != nil {
			options.WordHighlight, options.WordHighlightSet = *in.WordHighlight, true
		}
		snapshot, err := store.FrameSnapshot(ctx, owner, project, *in.Revision, options)
		if err != nil {
			return nil, nil, err
		}
		exports := strings.TrimSpace(os.Getenv("EXPORTS_DIR"))
		if exports == "" {
			exports = "/exports"
		}
		data, err := encode.RenderCanonicalProxy(ctx, dbc.Queries(ctx), exports, storage.MediaRoot(), snapshot, frameTime, in.EndUS-in.StartUS)
		if err != nil {
			return nil, nil, fmt.Errorf("project %s proxy render failed: %w", projectID, err)
		}
		w, h := encode.CanonicalProxyDimensions(snapshot.Document.Width, snapshot.Document.Height)
		meta := map[string]any{"project_id": projectID.String(), "revision": *in.Revision, "kind": "proxy", "mime": "video/mp4", "size_bytes": len(data), "frame_time_us": frameTime, "duration_us": in.EndUS - in.StartUS, "width": w, "height": h}
		b, _ := json.Marshal(meta)
		return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: string(b)}, &mcpsdk.EmbeddedResource{Resource: &mcpsdk.ResourceContents{URI: fmt.Sprintf("stitch://proxy/%s/%d", projectID.String(), *in.Revision), MIMEType: "video/mp4", Blob: data}}}}, nil, nil
	}
}

func stitchFrameMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchFrameArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *stitchFrameArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil {
			return nil, nil, fmt.Errorf("frame arguments are required")
		}
		if in.StartUS != nil || in.EndUS != nil {
			return nil, nil, fmt.Errorf("stitch_frame renders one instant; use stitch_preview for a range")
		}
		legacyFormat := in.Format == "mp4" || in.Format == "webm"
		if in.Format != "" && in.Format != "png" && !legacyFormat {
			return nil, nil, fmt.Errorf("format must be png")
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in.Revision == nil || *in.Revision < 0 || strings.TrimSpace(in.OperationKey) == "" || len(in.OperationKey) > 200 || in.FrameTimeUS == nil || *in.FrameTimeUS < 0 {
			return nil, nil, fmt.Errorf("project_id, revision, bounded operation_key, and frame_time_us are required")
		}
		projectID, err := uuid.Parse(in.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		owner := tokenFrom(ctx).UserID
		project := pgtype.UUID{Bytes: projectID, Valid: true}
		store := stitch.NewStore(dbc)
		if _, err := store.Enable(ctx, owner, project); err != nil {
			return nil, nil, err
		}
		current, err := store.Get(ctx, owner, project)
		if err != nil {
			return nil, nil, err
		}
		options := stitch.ResolveRenderOptions(stitch.RenderOptions{Format: "png", Quality: in.Quality, CaptionMode: in.CaptionMode, FrameTimeUS: *in.FrameTimeUS, Censor: in.Censor.options(censorBaseForDocument(current.Document, censor.FromRuntime(ctx)))}, current.Document)
		if in.WordHighlight != nil {
			options.WordHighlight, options.WordHighlightSet = *in.WordHighlight, true
		}
		snapshot, err := store.FrameSnapshot(ctx, owner, project, *in.Revision, options)
		if err != nil {
			return nil, nil, err
		}
		exportsDir := strings.TrimSpace(os.Getenv("EXPORTS_DIR"))
		if exportsDir == "" {
			exportsDir = "/exports"
		}
		png, err := encode.RenderCanonicalFrame(ctx, dbc.Queries(ctx), exportsDir, storage.MediaRoot(), snapshot, *in.FrameTimeUS)
		if err != nil {
			return nil, nil, err
		}
		return stitchFrameDirectResult(projectID, *in.Revision, *in.FrameTimeUS, snapshot, png, legacyFormat)
	}
}

func stitchFrameDirectResult(project uuid.UUID, revision, frameTimeUS int64, snapshot stitch.RenderSnapshot, png []byte, legacyFormat bool) (*mcpsdk.CallToolResult, any, error) {
	if len(png) > stitchFrameRawBudget {
		return nil, nil, fmt.Errorf("%s", stitchFrameTooLarge)
	}
	if len(png) == 0 || !bytes.HasPrefix(png, pngSignature) {
		return nil, nil, fmt.Errorf("renderer returned an invalid PNG")
	}
	snapshotJSON, _ := json.Marshal(snapshot)
	metaJob := stitch.RenderJob{Kind: "frame", Status: "ready", MIME: "image/png", Document: snapshotJSON, Options: snapshot.Options}
	width, height, layout := stitchFrameCanvas(metaJob)
	payload := map[string]any{
		"project_id": project.String(), "revision": revision, "kind": "frame", "status": "ready",
		"mime": "image/png", "size_bytes": len(png), "frame_time_us": frameTimeUS,
		"options": snapshot.Options,
	}
	if width > 0 {
		payload["width"] = width
	}
	if height > 0 {
		payload["height"] = height
	}
	if layout != nil {
		payload["layout"] = layout
	}
	if legacyFormat {
		payload["warning"] = "format is ignored for stitch_frame; frames are always PNG"
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{
		&mcpsdk.TextContent{Text: string(b)},
		&mcpsdk.ImageContent{MIMEType: "image/png", Data: png},
	}}, nil, nil
}

func valueOrZero(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

func stitchExportMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchExportArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *stitchExportArgs) (*mcpsdk.CallToolResult, any, error) {
		a := &stitchRenderArgs{}
		if in != nil {
			a.ProjectID, a.Revision, a.OperationKey = in.ProjectID, in.Revision, in.OperationKey
			a.RenderOptions = applyStitchCensorArg(in.options(), in.Censor)
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil || a.Revision == nil || *a.Revision < 0 || strings.TrimSpace(a.OperationKey) == "" || len(a.OperationKey) > 200 {
			return nil, nil, fmt.Errorf("project_id, revision, and bounded operation_key are required")
		}
		project, err := uuid.Parse(a.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		owner := tokenFrom(ctx).UserID
		pid := pgtype.UUID{Bytes: project, Valid: true}
		store := stitch.NewStore(dbc)
		if _, err = store.Enable(ctx, owner, pid); err != nil {
			return nil, nil, err
		}
		job, err := store.QueueExport(ctx, owner, pid, *a.Revision, a.OperationKey, a.RenderOptions)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(mcpRenderJobResponse(job))
	}
}

func stitchRenderStatusMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchRenderStatusArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchRenderStatusArgs) (*mcpsdk.CallToolResult, any, error) {
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if a == nil {
			return nil, nil, fmt.Errorf("project_id and job_id are required")
		}
		project, err := uuid.Parse(a.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		jobID, err := uuid.Parse(a.JobID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid job_id")
		}
		job, err := stitch.NewStore(dbc).GetRenderJob(ctx, tokenFrom(ctx).UserID, pgtype.UUID{Bytes: jobID, Valid: true})
		if err != nil {
			return nil, nil, err
		}
		if job.ProjectID.Bytes != project || !job.ProjectID.Valid {
			return nil, nil, fmt.Errorf("render job does not belong to project")
		}
		censorResult, err := stitchJobCensorResult(ctx, dbc, job.ID)
		if err != nil {
			return nil, nil, err
		}
		res, _, err := stitchRenderStatusResult(job, stitchFrameRawBudget)
		if err != nil {
			return nil, nil, err
		}
		if err := attachStitchCensorResult(res, censorResult); err != nil {
			return nil, nil, err
		}
		return res, nil, nil
	}
}

// stitchJobCensorResult reads stitch_jobs.censor_result. A missing column is ignored.
func stitchJobCensorResult(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) (json.RawMessage, error) {
	if dbc == nil || dbc.Pool == nil || !id.Valid {
		return nil, nil
	}
	var raw []byte
	err := func() error {
		v, err := sqlcQueries(dbc).StitchEditorRenderStitchJobCensorResultArgs(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v); err != nil {
			return err
		}
		return nil
	}()
	return censorResultPayload(raw, err)
}

func censorResultPayload(raw []byte, err error) (json.RawMessage, error) {
	if err != nil {
		if db.IsUndefinedColumnErr(err) || errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if json.Valid(trimmed) {
		return json.RawMessage(append([]byte(nil), trimmed...)), nil
	}
	encoded, err := json.Marshal(string(trimmed))
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

func attachStitchCensorResult(res *mcpsdk.CallToolResult, raw json.RawMessage) error {
	if res == nil || len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil
	}
	for _, item := range res.Content {
		text, ok := item.(*mcpsdk.TextContent)
		if !ok || text == nil {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(text.Text), &payload); err != nil {
			return err
		}
		payload["censor_result"] = json.RawMessage(bytes.TrimSpace(raw))
		body, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return err
		}
		text.Text = string(body)
		return nil
	}
	return nil
}

// stitchRenderStatusResult is the status payload. A ready frame PNG is inlined when it fits.
// Its asset_url is signed for at most an hour. The stream handler also accepts the MCP bearer token.
// Preview and export URLs are signed capabilities too; bearer fetches require project/source access.
// A ready preview or export at or under 8 MiB is attached the same way, using the job MIME.
func stitchRenderStatusResult(job stitch.RenderJob, budget int) (*mcpsdk.CallToolResult, any, error) {
	payload := mcpRenderJobResponse(job)
	var png []byte
	var media mcpsdk.Content
	if job.Kind == "frame" && job.Status == "ready" && job.MIME == "image/png" {
		w, h, layout := stitchFrameCanvas(job)
		if w > 0 {
			payload["width"] = w
		}
		if h > 0 {
			payload["height"] = h
		}
		if layout != nil {
			payload["layout"] = layout
		}
		var reason string
		png, reason = readStitchFramePNG(job.FilePath, budget)
		if reason != "" {
			if existing, _ := payload["error"].(string); existing != "" {
				payload["image_error"] = reason
			} else {
				payload["error"] = reason
			}
		}
	} else if (job.Kind == "preview" || job.Kind == "export") && job.Status == "ready" {
		media = attachStitchReadyMedia(payload, job)
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	content := []mcpsdk.Content{&mcpsdk.TextContent{Text: string(raw)}}
	if len(png) > 0 {
		content = append(content, &mcpsdk.ImageContent{MIMEType: "image/png", Data: png})
	}
	if media != nil {
		content = append(content, media)
	}
	return &mcpsdk.CallToolResult{Content: content}, nil, nil
}

type stitchFrameSeg struct {
	StartUS    int64                `json:"start_us"`
	DurationUS int64                `json:"duration_us"`
	Layout     *stitch.TeaserLayout `json:"layout"`
}

// stitchFrameCanvas reads canvas pixels and the segment layout that contains the frame.
// Dimensions are omitted when the snapshot does not store them.
func stitchFrameCanvas(job stitch.RenderJob) (int, int, any) {
	if len(job.Document) == 0 {
		return 0, 0, nil
	}
	var snap struct {
		Document struct {
			Width    int              `json:"width"`
			Height   int              `json:"height"`
			Segments []stitchFrameSeg `json:"segments"`
		} `json:"document"`
		Resolved []stitchFrameSeg `json:"resolved"`
		Options  struct {
			FrameTimeUS int64 `json:"frame_time_us"`
		} `json:"options"`
	}
	if err := json.Unmarshal(job.Document, &snap); err != nil {
		return 0, 0, nil
	}
	if snap.Document.Width <= 0 && snap.Document.Height <= 0 && len(snap.Resolved) == 0 && len(snap.Document.Segments) == 0 {
		var bare struct {
			Width    int              `json:"width"`
			Height   int              `json:"height"`
			Segments []stitchFrameSeg `json:"segments"`
		}
		if json.Unmarshal(job.Document, &bare) == nil {
			snap.Document.Width = bare.Width
			snap.Document.Height = bare.Height
			snap.Document.Segments = bare.Segments
		}
	}
	w, h := snap.Document.Width, snap.Document.Height
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	frame := job.Options.FrameTimeUS
	if frame == 0 && snap.Options.FrameTimeUS != 0 {
		frame = snap.Options.FrameTimeUS
	}
	segs := snap.Resolved
	if len(segs) == 0 {
		segs = snap.Document.Segments
	}
	var layout any
	for _, s := range segs {
		if s.DurationUS <= 0 || frame < s.StartUS || frame >= s.StartUS+s.DurationUS {
			continue
		}
		if s.Layout != nil && (s.Layout.Mode != "" || len(s.Layout.Crops) > 0) {
			layout = s.Layout
		}
		break
	}
	return w, h, layout
}

func readStitchFramePNG(path string, budget int) ([]byte, string) {
	if budget <= 0 {
		budget = stitchFrameRawBudget
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, stitchFrameMissing
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 {
		return nil, stitchFrameMissing
	}
	if st.Size() > int64(budget) {
		return nil, stitchFrameTooLarge
	}
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return nil, stitchFrameMissing
	}
	if len(b) > budget {
		return nil, stitchFrameTooLarge
	}
	if !bytes.HasPrefix(b, pngSignature) {
		return nil, stitchFrameMissing
	}
	return b, ""
}

// readStitchReadyMedia stats the preview or export and reads it only when it fits.
// A missing file returns no size and no error so the status call still succeeds.
func readStitchReadyMedia(path string) (int64, []byte, string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return -1, nil, ""
	}
	f, err := os.Open(path)
	if err != nil {
		return -1, nil, ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return -1, nil, ""
	}
	if st.Size() > stitchMediaByteBudget {
		return st.Size(), nil, stitchMediaTooLarge
	}
	if st.Size() == 0 {
		return 0, nil, ""
	}
	b, err := io.ReadAll(io.LimitReader(f, stitchMediaByteBudget+1))
	if err != nil {
		return -1, nil, ""
	}
	if int64(len(b)) > stitchMediaByteBudget {
		return int64(len(b)), nil, stitchMediaTooLarge
	}
	return int64(len(b)), b, ""
}

func attachStitchReadyMedia(payload map[string]any, job stitch.RenderJob) mcpsdk.Content {
	size, data, reason := readStitchReadyMedia(job.FilePath)
	if size >= 0 {
		payload["size_bytes"] = size
	}
	if reason != "" {
		if _, ok := payload["error"]; !ok {
			payload["error"] = reason
		}
	}
	if len(data) == 0 {
		return nil
	}
	return &mcpsdk.EmbeddedResource{Resource: &mcpsdk.ResourceContents{
		URI:      "stitch://" + job.Kind + "/" + uuid.UUID(job.ID.Bytes).String(),
		MIMEType: job.MIME,
		Blob:     data,
	}}
}
