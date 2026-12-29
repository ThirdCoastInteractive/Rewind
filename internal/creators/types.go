// Package creators provides the transactional creator and channel grouping domain.
package creators

// Channel is a channel row with statistics derived only from video channel UUID membership.
type Channel struct {
	ID                   string
	CreatorID            string
	Name                 string
	Platform             string
	Handle               string
	URL                  string
	UpdatedAt            string
	Groupable            bool
	VideoCount           int64
	TotalDurationSeconds int64
	TotalSizeBytes       int64
}

// Entry is a standalone channel or a creator group in a paged listing.
type Entry struct {
	Kind, ID, Name, UpdatedAt                        string
	Channels                                         []Channel
	VideoCount, TotalDurationSeconds, TotalSizeBytes int64
}

// ListOptions controls creator listing filters and pagination.
type ListOptions struct {
	Query, Kind, Sort string
	Page              int
	// PageSize is the page length. Zero keeps 50. Values above 50 clamp to 50.
	PageSize int
}

// Page contains visible entries and the snapshots needed by selection controls.
type Page struct {
	Entries, Groups    []Entry
	Channels           []Channel
	Total, Page, Pages int
	Options            ListOptions
}

// Selection identifies a channel version that the user selected.
type Selection struct{ ID, CreatorID, UpdatedAt string }

// CombineInput describes a group creation or membership change.
type CombineInput struct {
	Channels                                []Selection
	CreatorID, Name, Notes, TargetUpdatedAt string
}

// Preview shows the selected channels and resulting group members.
type Preview struct {
	Selected, Result      []Channel
	TargetName, CreatorID string
}

// ResetReport describes the durable one-time reset backup.
type ResetReport struct {
	BackupID                        string
	Channels, Creators, Suggestions int64
	AlreadyApplied                  bool
}
