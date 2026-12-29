package calendar

import "time"

// Actor is a human session or an agent id.
// String is human:<name> or agent:<id>.
type Actor struct {
	Kind string
	ID   string
}

// Human returns the signed-in person. An empty name is henry.
func Human(username string) Actor {
	if username == "" {
		username = "henry"
	}
	return Actor{Kind: "human", ID: username}
}

// Agent returns an agent actor.
func Agent(id string) Actor {
	return Actor{Kind: "agent", ID: id}
}

// String returns the activity actor label.
func (a Actor) String() string {
	id := a.ID
	if id == "" {
		id = "henry"
	}
	if a.Kind == "agent" {
		return "agent:" + id
	}
	return "human:" + id
}

// IsAgent reports an agent write.
func (a Actor) IsAgent() bool { return a.Kind == "agent" }

// Channel is a YouTube destination, not an archive source channel.
type Channel struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	YouTubeChannelID string `json:"youtube_channel_id"`
	TZ               string `json:"tz"`
}

// Item is one planned, scheduled, or published upload.
type Item struct {
	ID                string          `json:"id"`
	ProjectID         string          `json:"project_id,omitempty"`
	Kind              string          `json:"kind"`
	Show              string          `json:"show,omitempty"`
	ShowID            string          `json:"show_id,omitempty"`
	Title             string          `json:"title"`
	ThumbnailURL      string          `json:"thumbnail_url,omitempty"`
	YouTubeVideoID    string          `json:"youtube_video_id,omitempty"`
	Status            string          `json:"status"`
	PublishAt         string          `json:"publish_at,omitempty"`
	Locked            bool            `json:"locked"`
	DuplicateOf       string          `json:"duplicate_of,omitempty"`
	FootageOverlap    *FootageOverlap `json:"footage_overlap,omitempty"`
	HumanLocked       bool            `json:"human_locked"`
	LockedBy          string          `json:"locked_by,omitempty"`
	LockReason        string          `json:"lock_reason,omitempty"`
	LastMovedBy       string          `json:"last_moved_by,omitempty"`
	HumanPinned       bool            `json:"human_pinned"`
	Version           int32           `json:"version"`
	OpenFlagID        string          `json:"open_flag_id,omitempty"`
	OpenFeedbackCount int             `json:"open_feedback_count"`
	PublishError      string          `json:"publish_error,omitempty"`
	PublishBlocked    bool            `json:"publish_blocked,omitempty"`
	ParentTitle       string          `json:"parent_title,omitempty"`
	ParentYouTubeID   string          `json:"parent_youtube_id,omitempty"`
	RelatedStudioHref string          `json:"related_studio_href,omitempty"`
	// State is the schedule answer. A planned slot is not an upload.
	State         string `json:"state,omitempty"`
	AllowedAction string `json:"allowed_action,omitempty"`
	Retryable     *bool  `json:"retryable,omitempty"`
	Unchanged     bool   `json:"unchanged,omitempty"`
	publishAt     time.Time
}

// AirEvent is a show's overnight air window.
type AirEvent struct {
	Show        string `json:"show"`
	Start       string `json:"start"`
	EndEarliest string `json:"end_earliest"`
	EndLatest   string `json:"end_latest"`
}

// OpenSlot is a free cadence time or an open series occurrence.
type OpenSlot struct {
	Kind         string `json:"kind"`
	Start        string `json:"start"`
	PriorityHint string `json:"priority_hint,omitempty"`
	SeriesID     string `json:"series_id,omitempty"`
	OccurrenceID string `json:"occurrence_id,omitempty"`
	at           time.Time
}

// SlotLock reserves a window agents cannot fill.
type SlotLock struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	Start     string `json:"start"`
	End       string `json:"end"`
	Kind      string `json:"kind,omitempty"`
	Reason    string `json:"reason,omitempty"`
	CreatedBy string `json:"created_by,omitempty"`
	start     time.Time
	end       time.Time
}

// View is the calendar for one range.
type View struct {
	Items       []Item       `json:"items"`
	AirEvents   []AirEvent   `json:"air_events"`
	OpenSlots   []OpenSlot   `json:"open_slots"`
	SlotLocks   []SlotLock   `json:"slot_locks"`
	Occurrences []Occurrence `json:"occurrences"`
}

// Quota is the Chicago upload window that resets at 02:00.
type Quota struct {
	UploadsToday int     `json:"uploads_today"`
	LimitHitAt   *string `json:"limit_hit_at"`
	ResetsAt     string  `json:"resets_at"`
	CanUpload    bool    `json:"can_upload"`
}

// FootageOverlap is the posted project that shares the most source time with
// the project being checked. Blocks is set only when that share is more than
// half of the checked project. A smaller share of at least 90 seconds is a
// warning and does not block assignment.
type FootageOverlap struct {
	ProjectID  string  `json:"project_id"`
	VideoID    string  `json:"video_id,omitempty"`
	VideoTitle string  `json:"video_title,omitempty"`
	OverlapUS  int64   `json:"-"`
	OverlapS   float64 `json:"overlap_seconds"`
	Fraction   float64 `json:"fraction"`
	Blocks     bool    `json:"blocks"`
}

// Unscheduled is an approved project with no slot.
type Unscheduled struct {
	ProjectID      string          `json:"project_id"`
	Kind           string          `json:"kind"`
	Show           string          `json:"show,omitempty"`
	Title          string          `json:"title"`
	DurationS      float64         `json:"duration_s"`
	DuplicateOf    string          `json:"duplicate_of,omitempty"`
	FootageOverlap *FootageOverlap `json:"footage_overlap,omitempty"`
	ParentTitle    string          `json:"parent_title,omitempty"`
}

// CadenceRule is one short window or long fixed-time rule.
type CadenceRule struct {
	ID             string   `json:"id,omitempty"`
	Kind           string   `json:"kind"`
	DaysOfWeek     []int    `json:"days_of_week,omitempty"`
	StartTime      string   `json:"start_time,omitempty"`
	EndTime        string   `json:"end_time,omitempty"`
	IntervalMin    int      `json:"interval_min,omitempty"`
	IntervalMaxMin int      `json:"interval_max_min,omitempty"`
	FixedTimes     []string `json:"fixed_times,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
}

// Flag is a "needs to move" mark.
type Flag struct {
	ID             string `json:"id"`
	CalendarItemID string `json:"calendar_item_id,omitempty"`
	OccurrenceID   string `json:"occurrence_id,omitempty"`
	SeriesID       string `json:"series_id,omitempty"`
	ItemTitle      string `json:"item_title,omitempty"`
	PublishAt      string `json:"publish_at,omitempty"`
	Reason         string `json:"reason,omitempty"`
	TargetFrom     string `json:"target_from,omitempty"`
	TargetTo       string `json:"target_to,omitempty"`
	Status         string `json:"status"`
	CreatedBy      string `json:"created_by,omitempty"`
	ClaimedBy      string `json:"claimed_by,omitempty"`
	ResolutionNote string `json:"resolution_note,omitempty"`
	targetFrom     time.Time
	targetTo       time.Time
}

// FlagResult is a resolved flag and the item it moved.
type FlagResult struct {
	Flag         Flag  `json:"flag"`
	CalendarItem *Item `json:"calendar_item,omitempty"`
}

// Feedback is one comment or reply.
type Feedback struct {
	ID         string     `json:"id"`
	TargetType string     `json:"target_type"`
	TargetRef  string     `json:"target_ref"`
	Author     string     `json:"author"`
	Body       string     `json:"body"`
	Status     string     `json:"status"`
	CreatedAt  string     `json:"created_at"`
	ParentID   string     `json:"parent_id,omitempty"`
	Replies    []Feedback `json:"replies,omitempty"`
}

// ActivityEntry is one append-only calendar write.
type ActivityEntry struct {
	TS         string `json:"ts"`
	Actor      string `json:"actor"`
	Action     string `json:"action"`
	TargetType string `json:"target_type"`
	TargetRef  string `json:"target_ref"`
	Before     any    `json:"before"`
	After      any    `json:"after"`
	Note       string `json:"note,omitempty"`
}

// FeedEvent is one collab notification.
type FeedEvent struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Actor      string `json:"actor"`
	TS         string `json:"ts"`
	TargetType string `json:"target_type"`
	TargetRef  string `json:"target_ref"`
	Payload    any    `json:"payload"`
}

// Feed is a page of collab events.
type Feed struct {
	Events     []FeedEvent `json:"events"`
	NextCursor string      `json:"next_cursor"`
}

// SeriesTemplates are the defaults applied when an occurrence is filled.
type SeriesTemplates struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	PlaylistID  string   `json:"playlist_id,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// Series is a named repeating slot.
type Series struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Status           string          `json:"status"`
	HumanLocked      bool            `json:"human_locked"`
	RRULE            string          `json:"rrule"`
	Format           string          `json:"format"`
	Source           string          `json:"source"`
	Filter           map[string]any  `json:"filter"`
	Templates        SeriesTemplates `json:"templates"`
	ThumbnailStyle   string          `json:"thumbnail_style,omitempty"`
	EndScreen        map[string]any  `json:"end_screen,omitempty"`
	LeadTimeH        int             `json:"lead_time_h"`
	NextOccurrenceAt string          `json:"next_occurrence_at,omitempty"`
	OpenCount7d      int             `json:"open_count_7d"`
	Version          int32           `json:"version"`
	Censor           bool            `json:"censor"`
	ChannelID        string          `json:"channel_id,omitempty"`
}

// SeriesDetail is a series plus its occurrences.
type SeriesDetail struct {
	Series      Series       `json:"series"`
	Occurrences []Occurrence `json:"occurrences"`
}

// SeriesUpdate is a series edit and how many open rows were regenerated.
type SeriesUpdate struct {
	Series           Series `json:"series"`
	RegeneratedCount int    `json:"regenerated_count"`
}

// Occurrence is one dated slot of a series.
type Occurrence struct {
	ID             string `json:"id"`
	SeriesID       string `json:"series_id,omitempty"`
	ScheduledAt    string `json:"scheduled_at"`
	State          string `json:"state"`
	ProjectID      string `json:"project_id,omitempty"`
	CalendarItemID string `json:"calendar_item_id,omitempty"`
	Overridden     bool   `json:"overridden"`
	HumanPinned    bool   `json:"human_pinned"`
	HumanLocked    bool   `json:"human_locked"`
	OpenFlagID     string `json:"open_flag_id,omitempty"`
	Version        int32  `json:"version"`
	scheduledAt    time.Time
}

// Need is an open series slot the bots should fill or clip toward.
type Need struct {
	SeriesID      string   `json:"series_id"`
	Name          string   `json:"name"`
	Format        string   `json:"format"`
	Filter        any      `json:"filter"`
	OpenCount     int      `json:"open_count"`
	NextDeadline  string   `json:"next_deadline"`
	OccurrenceIDs []string `json:"occurrence_ids"`
	Summary       string   `json:"summary"`
}

// Candidate is an approved project that matches a series filter.
type Candidate struct {
	ProjectID       string          `json:"project_id"`
	Title           string          `json:"title"`
	Show            string          `json:"show,omitempty"`
	DurationS       float64         `json:"duration_s"`
	Score           int             `json:"score"`
	DuplicateOf     string          `json:"duplicate_of,omitempty"`
	FootageOverlap  *FootageOverlap `json:"footage_overlap,omitempty"`
	ParentProjectID string          `json:"parent_project_id,omitempty"`
	ParentTitle     string          `json:"parent_title,omitempty"`
	ParentYouTubeID string          `json:"parent_youtube_id,omitempty"`
}

// FillResult is an occurrence and the calendar item it created.
type FillResult struct {
	Occurrence   Occurrence `json:"occurrence"`
	CalendarItem Item       `json:"calendar_item"`
}

// TimelineBuild is an open timeline-source occurrence inside its lead time.
type TimelineBuild struct {
	OccurrenceID string
	SeriesName   string
	Filter       map[string]any
	Format       string
}
