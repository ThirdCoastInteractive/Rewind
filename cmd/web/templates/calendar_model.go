package templates

import "strconv"

// CalendarDropScript reads a plain-text drag payload and posts the slot form.
// Locked cards never set that payload, so a drop from one does not request anything.
const CalendarDropScript = `const raw=evt.dataTransfer.getData('text/plain')||'';const parts=raw.split(':');const force=document.getElementById('calendar-force');if(el.elements.force){el.elements.force.value=force&&force.checked?'true':'false';}if(parts[0]==='project'){el.elements.project_id.value=parts[1]||'';el.elements.item_id.value='';el.elements.version.value='';el.action=el.dataset.fill||'/calendar/assign';}else if(parts[0]==='item'){el.elements.item_id.value=parts[1]||'';el.elements.project_id.value='';el.elements.version.value=parts[2]||'';el.action='/calendar/reschedule';}else{return;}@post(el.action,{contentType:'form',selector:'#'+el.id,retry:'never'})`

// CalendarDragOver allows a drop without sending a request.
const CalendarDragOver = `evt.dataTransfer.dropEffect='move'`

// CalendarDragStart builds the dragstart expression for a planned card or an approved project.
func CalendarDragStart(payload string) string {
	return "evt.dataTransfer.setData('text/plain'," + strconv.Quote(payload) + ");evt.dataTransfer.effectAllowed='move'"
}

// CalendarChoice is one publish channel in the switcher.
type CalendarChoice struct {
	ID, Name string
}

// CalendarScreen is the channel calendar for one day, week, or month.
type CalendarScreen struct {
	Notice, Quota, View, Date, DateLabel    string
	ScheduleSummary                        string
	ChannelID, ChannelName                  string
	Channels                                []CalendarChoice
	DayURL, WeekURL, MonthURL               string
	PrevURL, NextURL, TodayURL, SeriesURL   string
	EventsInit                              string
	SideLoadID, SideLoadAction, SideFullURL string
	Days                                    []CalendarDay
	Needs                                   []CalendarNeed
	Queue                                   []CalendarQueueItem
	Threads                                 []CalendarThread
	Flags                                   []CalendarFlagRow
	Activity                                []CalendarActivityRow
}

// CalendarDay is one Chicago date column.
// Weekday and DayNum are the time-grid header. Bands are air windows behind that column.
// More is how many events the month cell hides behind its day link.
type CalendarDay struct {
	Key, Heading, Air, Start, End string
	Weekday, DayNum, DayURL       string
	Clip, Blank, IsToday          bool
	More                          int
	Hours                         []CalendarHour
	Bands                         []CalendarBand
	Blocks                        []CalendarBlock
}

// MoreText is the month overflow label. It is empty when the cell shows every event.
func (day CalendarDay) MoreText() string {
	if day.More < 1 {
		return ""
	}
	if day.More == 1 {
		return "1 more"
	}
	return strconv.Itoa(day.More) + " more"
}

// CalendarBand is a show air window painted behind one day column.
// Style is a top and height percentage for the 24-hour column.
type CalendarBand struct {
	Label, Style string
}

// CalendarHour is one hour drop band in a day column.
// Style is a top and height percentage. Hour is 0 through 23.
type CalendarHour struct {
	Hour                              int
	Label, AirLabel, Lock, Start, End string
	Style                             string
	Air                               bool
	Blocks                            []CalendarBlock
}

// CalendarBlock is a project card or an open ghost.
// Style is the time-grid box: top, height, left, and width percentages.
type CalendarBlock struct {
	ID, FormID, Title, Kind, Show, Status, When, Thumbnail, Series string
	ProjectID, ItemID, OccurrenceID, PublishAt, Version            string
	Hint, DragStart, FillAction, Style, MoreHref                   string
	DraggableAttr                                                  string
	Planned, Draggable, Locked, HumanLocked, MovedByHenry          bool
	OpenFlag, CanMutate, Ghost, Urgent                             bool
	LockReason, ResolvedFlag                                       string
	Comments                                                       int
	DuplicateHref, DuplicateLabel, DuplicateClass                  string
	ParentTitle, RelatedStudioHref                                 string
	PublishError                                                   string
	PublishBlocked                                                 bool
}

// CalendarNeed is one series summary line.
type CalendarNeed struct {
	Summary, Href string
}

// CalendarQueueItem is an approved project with no slot.
type CalendarQueueItem struct {
	ProjectID, Title, Kind, Show, Duration, DragStart string
	DuplicateHref, DuplicateLabel, DuplicateClass     string
	ParentTitle                                       string
}

// CalendarThread is one feedback thread.
type CalendarThread struct {
	ID, TargetType, TargetRef, Target, Author, Body, When, Status string
	Replies                                                       []CalendarReply
}

// CalendarReply is one note under a feedback thread.
type CalendarReply struct {
	Author, Body, When string
}

// CalendarFlagRow is one "needs to move" flag.
type CalendarFlagRow struct {
	ID, Title, When, Reason, Window, Status, Who, Note string
}

// CalendarActivityRow is one calendar activity line.
type CalendarActivityRow struct {
	When, Actor, Kind, Action, Target, Note, Before, After string
}

// SeriesScreen is the series manager and the proposed inbox.
type SeriesScreen struct {
	Notice, ChannelID, ChannelName, Date, SelectedID string
	Channels                                         []CalendarChoice
	CalendarURL                                      string
	Needs                                            []CalendarNeed
	Proposed, Rows                                   []SeriesRow
	Selected                                         *SeriesDetail
}

// SeriesRow is one series in the manager list.
type SeriesRow struct {
	ID, Name, Status, Format, Source, RRule, Filter string
	TitleTemplate, DescriptionTemplate, Preview     string
	Playlist, Tags, Thumb, EndType, EndRef          string
	Lead                                            int
	Version                                         string
	Locked                                          bool
	LockReason, Next, OpenCount                     string
	Censor                                          bool
}

// SeriesDetail is one series plus its materialized occurrences.
type SeriesDetail struct {
	SeriesRow
	Occurrences []SeriesOccurrence
}

// SeriesOccurrence is one dated slot of a series.
type SeriesOccurrence struct {
	ID, When, State, ProjectID, ItemID, Version, Local string
	Pinned, Locked, Overridden                         bool
}

// LeadText is the lead-time field. An unset series uses 24 hours.
func (row SeriesRow) LeadText() string {
	if row.Lead <= 0 {
		return "24"
	}
	return strconv.Itoa(row.Lead)
}
