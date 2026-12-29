package plugin

// Queue priority: lower numbers are claimed first.
// ClaimMLJob treats priority <= PriorityFresh as the fresh band and claims
// the newest row in that band first. Keep that SQL cutoff equal to PriorityFresh.
// PromoteRecentArchiveJobs only pulls jobs at or above PriorityBackground.
const (
	// PriorityFresh is the front of a kind queue for a video whose file just landed.
	PriorityFresh int32 = 40
	// PriorityReleased is sweep work an operator moved into the active band.
	// It stays above PriorityFresh and below PriorityBackground, so catchup can
	// stay off and a just-landed file still claims first inside the same length lane.
	PriorityReleased int32 = 160
	// PriorityBackground is archive-wide sweep work: comment tone, speech tone,
	// and the other maintenance backfills. It waits behind a fresh file.
	PriorityBackground int32 = 200

	// LaneShortMaxSeconds and LaneMediumMaxSeconds are the ClaimMLJob cutoffs.
	// Unknown length shares the short lane. Anything longer than four hours is long.
	LaneShortMaxSeconds  int32 = 90 * 60
	LaneMediumMaxSeconds int32 = 4 * 60 * 60
)

// DurationLane reports short, medium, or long for a video length in seconds.
// A missing or non-positive length is short so an unscanned file is not stuck
// behind a multi-hour job.
func DurationLane(seconds *int32) string {
	if seconds == nil || *seconds <= 0 || *seconds <= LaneShortMaxSeconds {
		return "short"
	}
	if *seconds <= LaneMediumMaxSeconds {
		return "medium"
	}
	return "long"
}
