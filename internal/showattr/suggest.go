package showattr

import "strings"

type Show struct {
	CreatorID              string
	Name                   string
	HostPersonalCreatorIDs []string
}

type Upload struct {
	Title               string
	PublishingCreatorID string
}

type Mate struct {
	PublishingCreatorID string
}

type Suggestion struct {
	ShowCreatorID string
	ShowName      string
	Reason        string
}

func Suggest(upload Upload, mates []Mate, shows []Show) (Suggestion, bool) {
	var mirrors []Show
	var titles []Show
	for _, show := range shows {
		if show.CreatorID == "" || show.CreatorID == upload.PublishingCreatorID {
			continue
		}
		if mirrorMatch(upload, mates, show) {
			mirrors = append(mirrors, show)
			continue
		}
		if titleMatch(upload, show) {
			titles = append(titles, show)
		}
	}
	if len(mirrors) == 1 {
		return suggestion(mirrors[0], "mirror"), true
	}
	if len(mirrors) == 0 && len(titles) == 1 {
		return suggestion(titles[0], "title"), true
	}
	return Suggestion{}, false
}

func suggestion(show Show, reason string) Suggestion {
	return Suggestion{
		ShowCreatorID: show.CreatorID,
		ShowName:      show.Name,
		Reason:        reason,
	}
}

func mirrorMatch(upload Upload, mates []Mate, show Show) bool {
	if upload.PublishingCreatorID == "" || upload.PublishingCreatorID == show.CreatorID {
		return false
	}
	if !hosts(show, upload.PublishingCreatorID) {
		return false
	}
	for _, mate := range mates {
		if mate.PublishingCreatorID != "" && mate.PublishingCreatorID == show.CreatorID {
			return true
		}
	}
	return false
}

func hosts(show Show, id string) bool {
	if id == "" {
		return false
	}
	for _, host := range show.HostPersonalCreatorIDs {
		if host != "" && host == id {
			return true
		}
	}
	return false
}

func titleMatch(upload Upload, show Show) bool {
	name := strings.TrimSpace(show.Name)
	if name == "" {
		return false
	}
	return strings.Contains(strings.ToLower(upload.Title), strings.ToLower(name))
}
