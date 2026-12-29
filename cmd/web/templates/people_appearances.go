package templates

import "fmt"

type AppearanceShow struct{ ID, Name string }
type AppearanceCampaign struct {
	ID, ShowName, PersonID, State, CurrentVideoTitle, LastError, Version string
	AutoNew, Paused                                                      bool
	Selected, Pending, Running, Completed, Failed, Cancelled             int
}
type AppearanceFinder struct {
	PersonID, PersonName, SelectedShowID, ReturnURL, Error string
	Shows                                                  []AppearanceShow
	Campaigns                                              []AppearanceCampaign
	ScanExisting, AutoNew, Previewed                       bool
	MaxVideos, Existing, Eligible                          int
}

func appearanceCampaignLabel(c AppearanceCampaign) string {
	if c.State == "cancelled" {
		return "Stopped"
	}
	if c.Paused {
		return "Paused"
	}
	if c.Running > 0 {
		return "Matching voices"
	}
	if c.Pending > 0 {
		return "Waiting to match"
	}
	if c.AutoNew {
		return "Automatic matching on"
	}
	if c.Failed > 0 {
		return "Finished with errors"
	}
	return "Complete"
}
func appearanceCampaignRefresh(c AppearanceCampaign, returnURL string) string {
	if c.State == "cancelled" || c.Paused || (!c.AutoNew && c.Pending == 0 && c.Running == 0) {
		return ""
	}
	return fmt.Sprintf("if (!document.hidden) @get('/people/appearances/%s/status?version=%s&return_to=' + encodeURIComponent(%q), {filterSignals:{exclude:/.*/}})", c.ID, c.Version, returnURL)
}
func appearanceProgressMax(c AppearanceCampaign) int {
	if c.Selected < 1 {
		return 1
	}
	return c.Selected
}
