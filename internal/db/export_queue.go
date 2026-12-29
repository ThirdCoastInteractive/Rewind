package db

// The queue scanners handle nullable project IDs and aggregate JSON directly
// with pgx. Use the sqlc statements so the projections stay in sync.
const (
	ExportLiveWindowSQL = liveWindow
	ExportSnapshotSQL   = snapshot2
)
