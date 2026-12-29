package templates

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

type PersonShow struct {
	CreatorID string
	Name      string
	Role      string
}
type PersonAlias struct {
	Name      string
	Offensive bool
}
type PersonDirectory struct {
	ID                      string
	Name                    string
	PortraitURL             string
	PortraitAvailable       bool
	Hidden                  bool
	Aliases                 []string
	AliasDetails            []PersonAlias
	WikiSlug                string
	CreatorID               string
	CreatorName             string
	Shows                   []PersonShow
	HasVoice                bool
	VoiceEnabled            bool
	Usable                  int64
	Pending                 int64
	Stale                   int64
	Appearances             int64
	AppearanceVideoIDs      []string
	Manual                  int64
	Matched                 int64
	ReviewCount             int64
	EditNotice, EditName    string
	EditNameSet             bool
	AliasNotice, AliasInput string
	AliasOffensive          bool
}
type PeopleHub struct {
	Finder               AppearanceFinder
	People               []PersonDirectory
	MergeOptions         []PersonDirectory
	FacePeople           []PersonDirectory
	FacePeopleLimited    bool
	FaceFilterPersonID   string
	FaceFilterPersonName string
	UnassignedFaces      []UnassignedFaceReview
	MoreUnassignedFaces  bool
	FacePage             int
	Search               string
	Page                 int
	More                 bool
	Filter               string
	DirectoryPortraits   bool
	BatchMerge           PersonBatchMergeView
}

// UnassignedFaceReview is an already-indexed observation awaiting a person’s decision.
type UnassignedFaceReview struct {
	ID, VideoID, VideoTitle, PreviewURL string
	Timestamp, Score                    float64
	PreviewAvailable                    bool
	CanAssign                           bool
}

func facePickerPlaceholder(message string) string {
	if strings.TrimSpace(message) == "" {
		return "Choose a named person"
	}
	return message
}

type PersonVoiceReference struct {
	ID, VideoID, Title, Speaker, Eligibility, State string
	Enabled                                         bool
	SpeechSeconds, Start                            float64
}
type PersonSpeaker struct {
	Speaker       string  `json:"speaker"`
	Kind          string  `json:"kind"`
	Score         float64 `json:"score"`
	Start         float64 `json:"start"`
	ObservationID string  `json:"observation_id"`
	Assignment    string  `json:"assignment"`
	Starts        []float64
	TalkSeconds   float64
}
type PersonVideo struct {
	ID, Title       string
	DurationSeconds *int32
	Speakers        []PersonSpeaker
}
type PersonMergeCandidate struct {
	Person   PersonDirectory
	Distance float64
}
type PersonMergeCandidateGroup struct {
	Model      string
	Candidates []PersonMergeCandidate
}

type PersonHub struct {
	ShowOptions                                       []AppearanceShow
	ShowLinkError, ShowLinkNotice                     string
	MergeTarget, MergeSearch, MergeError, MergeNotice string
	MergeOpen                                         bool
	ManagementLoaded                                  bool
	MergeOptions                                      []PersonDirectory
	PossibleMatches                                   []PersonMergeCandidateGroup
	MergeOptionsLimited                               bool
	MergeResult                                       *PersonMergeSummary
	Finder                                            AppearanceFinder
	Person                                            PersonDirectory
	VoicePanel                                        PersonVoicePanelView
	ReviewPanel                                       PersonReviewPanelView
	References                                        []PersonVoiceReference
	Videos                                            []PersonVideo
	Page, RefPage                                     int
	More, RefMore                                     bool
	EvidenceFilter                                    string
}

// PersonMergeSummary presents the exact effects planned or completed by a person merge.
type PersonMergeSummary struct {
	TargetID, TargetName                                                                       string
	DryRun                                                                                     bool
	Aliases, Shows, Identities, FaceAssignments, VoiceReferences, WikiPages                    int64
	ProfileConflicts, ReferenceConflicts, MatchConflicts, ProposalConflicts, CampaignConflicts int64
}

func personVoiceStatus(p PersonDirectory) string {
	if !p.HasVoice {
		return "Not enrolled"
	}
	if !p.VoiceEnabled {
		return "Matching off"
	}
	return "Matching on"
}

func personDisplayName(p PersonDirectory) string {
	if strings.TrimSpace(p.Name) == "" {
		return "Unnamed person"
	}
	return p.Name
}

func personMergeURL(id string) string {
	return "/people/" + url.PathEscape(id) + "?merge_open=1#person-merge"
}
func personProfileURL(p PersonDirectory, anchor string) string {
	path := "/people/" + url.PathEscape(p.ID)
	if p.Hidden {
		path += "?hidden=1"
	}
	if anchor != "" {
		path += "#" + url.PathEscape(anchor)
	}
	return path
}

func personDirectoryURL(p PersonDirectory) string {
	if p.Hidden {
		return "/people?filter=hidden"
	}
	return "/people"
}

func hasNamedPeople(people []PersonDirectory) bool {
	for _, person := range people {
		if strings.TrimSpace(person.Name) != "" {
			return true
		}
	}
	return false
}
func hasUnnamedPeople(people []PersonDirectory) bool {
	for _, person := range people {
		if strings.TrimSpace(person.Name) == "" {
			return true
		}
	}
	return false
}
func personInitials(name string) string {
	parts := strings.Fields(strings.TrimSpace(name))
	if len(parts) == 0 {
		return "?"
	}
	first := []rune(parts[0])
	if len(parts) == 1 {
		if len(first) > 1 {
			return strings.ToUpper(string(first[:2]))
		}
		return strings.ToUpper(string(first))
	}
	last := []rune(parts[len(parts)-1])
	return strings.ToUpper(string(first[0]) + string(last[0]))
}

func personVisibilityAction(p PersonDirectory) string {
	if p.Hidden {
		return "Restore person"
	}
	return "Hide person"
}

func faceActionSignal(faceID string) string {
	return "faceAction" + strings.NewReplacer("-", "", ".", "", ":", "").Replace(faceID)
}
func personEditName(p PersonDirectory) string {
	if p.EditNameSet {
		return p.EditName
	}
	return p.Name
}
func personNumber(n int64) string { return strconv.FormatInt(n, 10) }
func personVideoCount(n int64) string {
	if n == 1 {
		return "1 video"
	}
	return personNumber(n) + " videos"
}
func personOptionLabel(name, id string) string {
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	id = strings.TrimSpace(id)
	if len(id) > 6 {
		id = id[len(id)-6:]
	}
	if id == "" {
		return "Unnamed person"
	}
	return "Unnamed person · " + id
}

func personMergeOptionName(person PersonDirectory) string {
	return personOptionLabel(person.Name, person.ID)
}

func personMergeOptionLabel(person PersonDirectory) string {
	name := strings.TrimSpace(person.Name)
	if name == "" {
		name = "Unnamed person"
	}
	return name + " · " + personVideoCount(person.Appearances)
}
func peoplePageURL(search, filter string, page int) string {
	return "/people?" + url.Values{"q": {search}, "filter": {filter}, "page": {strconv.Itoa(page)}}.Encode()
}
func peopleFinderReturnURL(view PeopleHub) string {
	values := url.Values{
		"q":          {view.Search},
		"filter":     {view.Filter},
		"page":       {strconv.Itoa(max(1, view.Page))},
		"faces_page": {strconv.Itoa(max(1, view.FacePage))},
	}
	if view.FaceFilterPersonID != "" {
		values.Set("face_person", view.FaceFilterPersonID)
	}
	return "/people?" + values.Encode()
}

func peopleFinderFetchAction(returnURL string) string {
	return "@get('/api/people/finder?return_url=" + url.QueryEscape(returnURL) + "')"
}

// PeopleDirectoryDetailsAction loads portraits for the directory page in one request.
func PeopleDirectoryDetailsAction(view PeopleHub) string {
	values := url.Values{
		"q":      {view.Search},
		"filter": {view.Filter},
		"page":   {strconv.Itoa(max(1, view.Page))},
	}
	return "@get('/people/directory-details?" + values.Encode() + "', {filterSignals:{include:/^$/}, retry:'never'})"
}

func peopleFaceReviewAction(personID string, page int) string {
	endpoint := "/api/people/face-review?faces_page=" + strconv.Itoa(max(1, page))
	if personID != "" {
		endpoint += "&face_person=" + url.QueryEscape(personID)
	}
	return "@get('" + endpoint + "')"
}
func peopleFacePageURL(page int) string {
	return peopleFaceFilterPageURL(page, "")
}
func peopleFaceFilterPageURL(page int, personID string) string {
	query := url.Values{"faces_page": {strconv.Itoa(max(1, page))}}
	if strings.TrimSpace(personID) != "" {
		query.Set("face_person", personID)
	}
	return "/people?" + query.Encode() + "#face-review-title"
}
func personFaceReviewURL(id string) string {
	return peopleFaceFilterPageURL(1, id)
}
func personPageURL(id string, page, refs int, filter ...string) string {
	u := url.Values{"page": {strconv.Itoa(page)}, "refs_page": {strconv.Itoa(refs)}}
	if len(filter) > 0 && filter[0] != "" {
		u.Set("evidence", filter[0])
	}
	return "/people/" + url.PathEscape(id) + "?" + u.Encode()
}
func personVideoURL(id string, start float64) string {
	if start < 0 || math.IsNaN(start) || math.IsInf(start, 0) {
		return "/videos/" + id
	}
	return "/videos/" + id + "?t=" + strconv.FormatFloat(start, 'f', 2, 64)
}
func personMergeSearchAction(id string) string {
	return "@get('/people/" + url.PathEscape(id) + "/merge/options')"
}
func personVideoStart(v PersonVideo) float64 {
	if len(v.Speakers) == 0 {
		return -1
	}
	start := v.Speakers[0].Start
	for _, s := range v.Speakers {
		if s.Start >= 0 && (start < 0 || s.Start < start) {
			start = s.Start
		}
	}
	return start
}

func personEvidenceTimes(speaker PersonSpeaker) []float64 {
	if len(speaker.Starts) > 0 {
		return speaker.Starts
	}
	return []float64{speaker.Start}
}
func personEvidencePrimaryTimes(speaker PersonSpeaker) []float64 {
	times := personEvidenceTimes(speaker)
	if len(times) > 1 {
		return times[:1]
	}
	return times
}
func personEvidenceAdditionalTimes(speaker PersonSpeaker) []float64 {
	times := personEvidenceTimes(speaker)
	if len(times) > 1 {
		return times[1:]
	}
	return nil
}
func personTime(t float64) string {
	if t < 0 || math.IsNaN(t) || math.IsInf(t, 0) {
		return "Open video"
	}
	s := int(t)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func personTalkTime(t float64) string {
	if t < 0 || math.IsNaN(t) || math.IsInf(t, 0) {
		return ""
	}
	return personTime(t)
}
