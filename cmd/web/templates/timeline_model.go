package templates

import "strconv"

// TimelineIndex is the people directory and topic list.
type TimelineIndex struct {
	Notice, Query, Status string
	People                []TimelinePerson
	Topics                []TimelineTopic
}

// TimelinePerson is one directory row.
type TimelinePerson struct {
	ID, Name, Aliases, Description, Image, Count, LastSeen string
}

// TimelineTopic is one topic row.
type TimelineTopic struct {
	ID, Title, Summary, Status, Count, First, Last string
}

// TimelineScreen is one person or topic timeline.
type TimelineScreen struct {
	Notice, Title, Summary, Kind, SubjectID string
	From, To, Show, Person, Topic           string
	Base                                    string
	Weeks                                   []string
	Lanes                                   []TimelineLane
	Moments                                 []TimelineMoment
	Cards                                   []string
	Related                                 []TimelineLink
	People                                  []TimelinePerson
	Topics                                  []TimelineTopic
}

// TimelineLane is one show row across the week axis.
type TimelineLane struct {
	Show  string
	Cells [][]TimelineMoment
}

// TimelineMoment is one chip and one stitch candidate.
type TimelineMoment struct {
	ID, EpisodeID, Show, Title, Excerpt, When, People, Topics, PlayURL string
	Order                                                              int
}

// TimelineLink is a related topic.
type TimelineLink struct {
	Href, Label string
}

// OrderText is the stitch order input for this moment.
func (m TimelineMoment) OrderText() string {
	if m.Order <= 0 {
		return "1"
	}
	return strconv.Itoa(m.Order)
}
