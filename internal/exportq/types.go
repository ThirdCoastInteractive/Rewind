package exportq

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var (
	ErrForbidden   = errors.New("forbidden")
	ErrNotFound    = errors.New("export job not found")
	ErrInvalid     = errors.New("invalid export queue request")
	ErrRetryReason = errors.New("retrying a needs_attention export requires a reason of 1 to 4000 characters")
)

// ForbiddenIDsError identifies every selected job that failed mutation authorization.
type ForbiddenIDsError struct{ IDs []string }

func (e *ForbiddenIDsError) Error() string { return "forbidden export job IDs" }
func (e *ForbiddenIDsError) Unwrap() error { return ErrForbidden }

// Actor identifies the user and credential performing a queue operation.
type Actor struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Admin  bool   `json:"admin"`
}

// AccessFunc decides whether an actor may see a specific job. List invokes it before counting or paging.
type AccessFunc func(context.Context, Actor, string) (bool, error)

// LogTailFunc returns the most recent user-facing log lines for an authorized job.
type LogTailFunc func(context.Context, string, int) ([]string, error)

// ListOptions contains queue filters and a stable opaque keyset cursor.
type ListOptions struct {
	ID            string     `json:"id,omitempty"`
	Lane          string     `json:"lane"`
	Kind          string     `json:"kind"`
	Status        []string   `json:"status"`
	ProjectID     string     `json:"project_id"`
	FolderID      string     `json:"folder_id"`
	Orientation   string     `json:"orientation"`
	CreatedAfter  *time.Time `json:"created_after"`
	CreatedBefore *time.Time `json:"created_before,omitempty"`
	Query         string     `json:"q"`
	PageSize      int        `json:"page_size"`
	Cursor        string     `json:"cursor"`
	AllUsers      bool       `json:"all_users"`
	skipSchedule  bool
	// listingScope applies the owner predicate in SQL. Queue sets it so a
	// status read does not call authorize, which loads each job snapshot.
	listingScope bool
}

// CensorResult is the censor summary stored for one export.
// Nil means the column was null, or the queue read did not load it.
// Stored JSON is enabled, mode, pad_ms, words_flagged, words_aligned,
// failed_words, status, and spans.
type CensorResult struct {
	Enabled      bool            `json:"enabled"`
	Mode         string          `json:"mode"`
	PadMS        float64         `json:"pad_ms"`
	WordsFlagged int             `json:"words_flagged"`
	WordsAligned int             `json:"words_aligned"`
	FailedWords  []FailedWord    `json:"failed_words,omitempty"`
	Status       string          `json:"status"`
	Spans        json.RawMessage `json:"spans,omitempty"`
}

// FailedWord is one censored word the export could not align.
// Stored JSON is a string or an object with text or word.
type FailedWord struct {
	Text string `json:"text"`
}

func (w *FailedWord) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	if data[0] == '"' {
		return json.Unmarshal(data, &w.Text)
	}
	var obj struct {
		Text string `json:"text"`
		Word string `json:"word"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	w.Text = strings.TrimSpace(obj.Text)
	if w.Text == "" {
		w.Text = strings.TrimSpace(obj.Word)
	}
	return nil
}

// Job is a queue row shared by HTTP and MCP adapters.
type Job struct {
	CreatedBy             string        `json:"created_by"`
	ID                    string        `json:"id"`
	Title                 string        `json:"title"`
	Attempts              int           `json:"attempts"`
	ProjectID             *string       `json:"project_id,omitempty"`
	ProjectTitle          string        `json:"project_title,omitempty"`
	Kind                  string        `json:"kind"`
	Status                string        `json:"status"`
	State                 string        `json:"state,omitempty"`
	Priority              int           `json:"priority"`
	Position              int           `json:"position,omitempty"`
	HoldReason            string        `json:"hold_reason,omitempty"`
	DependsOn             string        `json:"depends_on,omitempty"`
	BlockedReason         string        `json:"blocked_reason,omitempty"`
	WaitReason            string        `json:"wait_reason,omitempty"`
	QueuePos              *float64      `json:"queue_pos,omitempty"`
	Short                 bool          `json:"-"`
	Stage                 string        `json:"stage,omitempty"`
	Progress              float64       `json:"progress"`
	ETASecs               *float64      `json:"eta_seconds,omitempty"`
	EstimatedStartAt      *time.Time    `json:"estimated_start_at,omitempty"`
	EstimatedStartSeconds *float64      `json:"estimated_start_seconds,omitempty"`
	Speed                 *float64      `json:"speed,omitempty"`
	StartedAt             *time.Time    `json:"started_at,omitempty"`
	LastProgressAt        *time.Time    `json:"last_progress_at,omitempty"`
	CreatedAt             time.Time     `json:"created_at"`
	FinishedAt            *time.Time    `json:"finished_at,omitempty"`
	Orientation           string        `json:"orientation,omitempty"`
	DurationSeconds       *float64      `json:"duration_seconds,omitempty"`
	SizeBytes             int64         `json:"size_bytes"`
	LoudnessLUFS          *float64      `json:"loudness_lufs,omitempty"`
	PosterURL             string        `json:"poster_url,omitempty"`
	AssetURL              string        `json:"asset_url,omitempty"`
	Error                 string        `json:"error,omitempty"`
	Author                Author        `json:"author"`
	CensorResult          *CensorResult `json:"censor_result,omitempty"`
}

// Author describes the human or bot that performed an action.
type Author struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// Totals maps lane to status counts.
type Totals map[string]map[string]int64

// QueueCount counts processing and queued jobs in a lane.
func (t Totals) QueueCount(lane string) int64 {
	return t[lane]["processing"] + t[lane]["queued"]
}

// HistoryCount counts completed, failed, and cancelled jobs in a lane.
func (t Totals) HistoryCount(lane string) int64 {
	return t[lane]["ready"] + t[lane]["error"] + t[lane]["cancelled"]
}

// ListResult contains one page and counts computed over all accessible matching jobs.
type ListResult struct {
	Jobs       []Job  `json:"jobs"`
	NextCursor string `json:"next_cursor,omitempty"`
	Totals     Totals `json:"totals"`
}

// QueueState describes worker settings and counts by render lane.
type QueueState struct {
	Paused              bool                  `json:"paused"`
	Concurrency         int                   `json:"concurrency"`
	MemoryLimitBytes    int64                 `json:"memory_limit_bytes"`
	Lanes               map[string]LaneCounts `json:"lanes"`
	ProcessingIDs       []string              `json:"processing_ids"`
	ProcessingExportIDs []string              `json:"-"`
	RecentActions       []Event               `json:"recent_actions,omitempty"`
	OldestQueuedAt      *time.Time            `json:"oldest_queued_at,omitempty"`
}

// LaneCounts reports queued and processing jobs.
type LaneCounts struct {
	Queued      int64 `json:"queued"`
	Processing  int64 `json:"processing"`
	Concurrency int   `json:"concurrency,omitempty"`
}

// DetailResult adds the job timeline and log tail.
type DetailResult struct {
	Job        Job       `json:"job"`
	Stage      string    `json:"stage"`
	Progress   float64   `json:"progress"`
	ETASeconds *float64  `json:"eta_seconds"`
	Speed      *float64  `json:"speed"`
	Timeline   []Event   `json:"timeline"`
	LogTail    []string  `json:"log_tail"`
	PosterURL  string    `json:"poster_url,omitempty"`
	AssetURL   string    `json:"asset_url,omitempty"`
	Hold       *HoldView `json:"hold,omitempty"`
}

// HoldView is the recheck of one queued export parked for word timing.
// Release is true only when the same row can be claimed again.
type HoldView struct {
	Reason              string    `json:"reason,omitempty"`
	DependsOn           string    `json:"depends_on,omitempty"`
	ProjectRevision     int64     `json:"project_revision,omitempty"`
	CurrentRevision     int64     `json:"current_revision,omitempty"`
	RevisionMatch       bool      `json:"revision_match"`
	ReviewStatus        string    `json:"review_status,omitempty"`
	UploadReadyRevision *int64    `json:"upload_ready_revision,omitempty"`
	Approved            bool      `json:"approved"`
	Leased              bool      `json:"leased"`
	Gaps                []HoldGap `json:"gaps,omitempty"`
	Release             bool      `json:"release"`
	Block               string    `json:"block,omitempty"`
}

// HoldGap is one flagged occurrence in the frozen used range with no valid word time.
type HoldGap struct {
	VideoID    string  `json:"video_id,omitempty"`
	CueStart   float64 `json:"cue_start"`
	CueEnd     float64 `json:"cue_end"`
	Token      string  `json:"token"`
	Occurrence int     `json:"occurrence"`
	Reason     string  `json:"reason,omitempty"`
}

// Event is one immutable queue timeline entry.
type Event struct {
	ID     int64     `json:"id"`
	JobID  *string   `json:"job_id,omitempty"`
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Detail string    `json:"detail,omitempty"`
	Before any       `json:"before,omitempty"`
	After  any       `json:"after,omitempty"`
	Author Author    `json:"author"`
}

// IDsRequest selects a set of jobs for an atomic operation.
type IDsRequest struct {
	IDs    []string `json:"ids"`
	Kind   string   `json:"kind,omitempty"`
	DryRun bool     `json:"dry_run,omitempty"`
	Reason string   `json:"reason,omitempty"`
}

// Selector contains the legacy filter arguments accepted by queue tools.
type Selector struct {
	ProjectID         string     `json:"project_id,omitempty"`
	FolderID          string     `json:"folder_id,omitempty"`
	Orientation       string     `json:"orientation,omitempty"`
	CreatedBefore     *time.Time `json:"before,omitempty"`
	JobID             string     `json:"job_id,omitempty"`
	All               bool       `json:"all,omitempty"`
	IncludeProcessing bool       `json:"include_processing,omitempty"`
	Kind              string     `json:"kind,omitempty"`
	Limit             int        `json:"limit,omitempty"`
}

// SelectResult returns authorized IDs matching a legacy queue selector.
type SelectResult struct {
	IDs []string `json:"ids"`
}

// PriorityRequest sets a priority tier or precise priority.
type PriorityRequest struct {
	IDs      []string `json:"ids"`
	Tier     string   `json:"tier,omitempty"`
	Priority *int     `json:"priority,omitempty"`
	DryRun   bool     `json:"dry_run,omitempty"`
}

// ReorderRequest moves a job or applies an ordered visible run.
type ReorderRequest struct {
	ID       string   `json:"id,omitempty"`
	IDs      []string `json:"ids,omitempty"`
	BeforeID string   `json:"before_id,omitempty"`
	AfterID  string   `json:"after_id,omitempty"`
	ToTop    bool     `json:"to_top,omitempty"`
	ToBottom bool     `json:"to_bottom,omitempty"`
	DryRun   bool     `json:"dry_run,omitempty"`
}

// WorkerRequest updates pause state or concurrency.
type WorkerRequest struct {
	Paused           *bool  `json:"paused,omitempty"`
	Concurrency      *int   `json:"concurrency,omitempty"`
	Step             *int   `json:"step,omitempty"`
	MemoryLimitBytes *int64 `json:"memory_limit_bytes,omitempty"`
	Reason           string `json:"reason,omitempty"`
	DryRun           bool   `json:"dry_run,omitempty"`
}
