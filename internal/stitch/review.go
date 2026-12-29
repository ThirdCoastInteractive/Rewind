package stitch

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// ReviewWorking is a project that is not in the review queue.
	ReviewWorking = ""
	// ReviewReady is a project marked ready for a person to review.
	ReviewReady = "review"
	// ReviewUpload is a project marked ready to upload at one saved revision.
	// A newer revision is working, and the project leaves the review queue.
	ReviewUpload = "upload"
	// ReviewDropped is a project a person rejected from review.
	// It is archived, leaves the queue, and is not a request to fix anything.
	ReviewDropped = "dropped"
	// ReviewDropNote is stored when a person drops a project.
	ReviewDropNote = "Dropped. Don't fix."
	// MaxReviewNoteRunes is the longest note that can send a project back to working.
	MaxReviewNoteRunes = 4000
	// MaxReviewMarks is how many markers and sections one project keeps.
	MaxReviewMarks = 40
	// MaxReviewMarkRunes is the longest label on one marker or section.
	MaxReviewMarkRunes = 80
	// ReviewMarker is one moment on the project timeline.
	ReviewMarker = "marker"
	// ReviewSection is a stretch of the project timeline.
	ReviewSection = "section"
)

const maxReviewUS int64 = 7 * 24 * 60 * 60 * 1_000_000

// ReviewAction is a review-gallery transition.
type ReviewAction string

const (
	// ActionMarkReview marks a project ready for human review.
	ActionMarkReview ReviewAction = "review"
	// ActionMarkUpload marks a reviewed project ready to upload.
	ActionMarkUpload ReviewAction = "upload"
	// ActionClearReview returns a project that is waiting for review to working.
	ActionClearReview ReviewAction = "clear"
	// ActionReturnReview sends an approved project back to the review queue.
	// The snapshot Reason is required. A scheduled or published project is refused.
	ActionReturnReview ReviewAction = "return"
	// ActionClearApproval sends an approved project back to working.
	// The snapshot Reason is required. A scheduled or published project is refused.
	ActionClearApproval ReviewAction = "clear_approval"
	// ActionDrop archives a project that is waiting for review.
	// The project leaves the queue and is not returned for a fix.
	ActionDrop ReviewAction = "drop"
)

var (
	// ErrReviewArchived is returned when a review mark targets an archived project.
	ErrReviewArchived = errors.New("this project is archived")
	// ErrReviewUploaded is returned when the project already has a YouTube upload.
	ErrReviewUploaded = errors.New("this project is already uploaded")
	// ErrReviewNotUploaded is returned when unlock targets a project that has no YouTube upload.
	ErrReviewNotUploaded = errors.New("this project is not uploaded")
	// ErrReviewNotReady is returned when the project is not waiting for that mark.
	ErrReviewNotReady = errors.New("this project is not ready for review")
	// ErrReviewApproved is returned when a later mark would undo ready-for-upload.
	ErrReviewApproved = errors.New("this project is already ready for upload")
	// ErrReviewScheduled is returned when a calendar item still schedules the project.
	ErrReviewScheduled = errors.New("this project is scheduled")
	// ErrReviewConflict is returned when the stored status changed before the write.
	ErrReviewConflict = errors.New("this project changed")
	// ErrReviewNote is returned when a review note is empty or longer than MaxReviewNoteRunes.
	ErrReviewNote = errors.New("write a note")
	// ErrReviewMark is returned when a marker or section is not a valid moment.
	ErrReviewMark = errors.New("invalid review moment")
	// ErrReviewMarkLabel is returned when a marker or section has no name.
	ErrReviewMarkLabel = errors.New("unnamed review moment")
	// ErrReviewMarkRange is returned when a section does not cover a later out point.
	ErrReviewMarkRange = errors.New("invalid review section")
	// ErrReviewMarkLimit is returned when the project already has MaxReviewMarks moments.
	ErrReviewMarkLimit = errors.New("too many review moments")
	// ErrReviewNeedsThumbnail is returned when review or upload is marked with no rendered cover selected.
	ErrReviewNeedsThumbnail = errors.New("choose a rendered thumbnail first")
	// ErrReviewDropped is returned when a later mark targets a dropped project.
	ErrReviewDropped = errors.New("this project was dropped")
)

// ReviewMark is a marker or section a reviewer left for an agent.
// StartUS and EndUS are project time in microseconds. A marker leaves EndUS at 0.
type ReviewMark struct {
	Kind    string `json:"kind"`
	StartUS int64  `json:"start_us"`
	EndUS   int64  `json:"end_us,omitempty"`
	Label   string `json:"label"`
}

// ReviewSnapshot is the review state needed to choose the next status.
// Reason is required for ActionReturnReview and ActionClearApproval.
// Scheduled refuses those returns.
type ReviewSnapshot struct {
	Status    string
	Archived  bool
	Uploaded  bool
	Scheduled bool
	CanMark   bool
	Reason    string
}

// NextReviewStatus reports the status to store. changed is false when the
// project is already in the requested state. Uploaded and archived projects
// are refused. Marking review requires CanMark. A ready-for-upload project
// stays approved until its saved revision changes, ActionReturnReview sends
// it back to the queue, or ActionClearApproval returns it to working. Both
// returns need a reason. A scheduled or published project cannot be sent back
// or dropped. SendBackFromApproved releases a planned hold before that check.
// ActionDrop archives a project that is waiting for review. A dropped project
// stays dropped. A newer revision is working, so it can be marked for review again.
func NextReviewStatus(s ReviewSnapshot, action ReviewAction) (status string, changed bool, err error) {
	if s.Archived {
		return "", false, ErrReviewArchived
	}
	if s.Uploaded {
		return "", false, ErrReviewUploaded
	}
	if s.Status == ReviewDropped {
		return "", false, ErrReviewDropped
	}
	switch action {
	case ActionMarkReview:
		if !s.CanMark {
			return "", false, ErrNotFound
		}
		switch s.Status {
		case ReviewReady:
			return ReviewReady, false, nil
		case ReviewUpload:
			return "", false, ErrReviewApproved
		case ReviewWorking:
			return ReviewReady, true, nil
		default:
			return "", false, ErrReviewNotReady
		}
	case ActionMarkUpload:
		switch s.Status {
		case ReviewUpload:
			return ReviewUpload, false, nil
		case ReviewReady:
			return ReviewUpload, true, nil
		default:
			return "", false, ErrReviewNotReady
		}
	case ActionClearReview:
		if s.Status != ReviewReady {
			return "", false, ErrReviewNotReady
		}
		return ReviewWorking, true, nil
	case ActionReturnReview:
		if s.Scheduled {
			return "", false, ErrReviewScheduled
		}
		if s.Status != ReviewUpload {
			return "", false, ErrReviewNotReady
		}
		if _, err := NormalizeReviewNote(s.Reason); err != nil {
			return "", false, err
		}
		return ReviewReady, true, nil
	case ActionClearApproval:
		if s.Scheduled {
			return "", false, ErrReviewScheduled
		}
		if s.Status != ReviewUpload {
			return "", false, ErrReviewNotReady
		}
		if _, err := NormalizeReviewNote(s.Reason); err != nil {
			return "", false, err
		}
		return ReviewWorking, true, nil
	case ActionDrop:
		if s.Scheduled {
			return "", false, ErrReviewScheduled
		}
		if s.Status != ReviewReady {
			return "", false, ErrReviewNotReady
		}
		return ReviewDropped, true, nil
	default:
		return "", false, ErrReviewNotReady
	}
}

// UnlockUploadedStatus reports whether an uploaded project returns to working.
// changed is false when it is already working. The YouTube id, upload rows,
// review note, and calendar slot stay. Archived, dropped, and projects that
// are not uploaded are refused. A scheduled or published slot does not block this.
// NextReviewStatus still refuses every uploaded project.
func UnlockUploadedStatus(s ReviewSnapshot) (changed bool, err error) {
	if s.Archived {
		return false, ErrReviewArchived
	}
	if s.Status == ReviewDropped {
		return false, ErrReviewDropped
	}
	if !s.Uploaded {
		return false, ErrReviewNotUploaded
	}
	switch s.Status {
	case ReviewWorking:
		return false, nil
	case ReviewReady, ReviewUpload:
		return true, nil
	default:
		return false, ErrReviewNotReady
	}
}

// ReviewUserMessage is the sentence shown on the Review page for a mark error.
func ReviewUserMessage(err error) string {
	var blocked *reviewBlock
	if errors.As(err, &blocked) {
		return blocked.check.Repair
	}
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNotFound):
		return "Project not found."
	case errors.Is(err, ErrReviewArchived):
		return "This project is archived."
	case errors.Is(err, ErrReviewUploaded):
		return "This project is already uploaded."
	case errors.Is(err, ErrReviewNotUploaded):
		return "This project is not uploaded."
	case errors.Is(err, ErrReviewNotReady):
		return "This project is not ready for review."
	case errors.Is(err, ErrReviewApproved):
		return "This project is already ready for upload."
	case errors.Is(err, ErrReviewScheduled):
		return "This project is scheduled."
	case errors.Is(err, ErrReviewConflict):
		return "This project changed. Look again."
	case errors.Is(err, ErrReviewNote):
		return "Write a note, up to 4000 characters."
	case errors.Is(err, ErrReviewMarkLabel):
		return "Name the moment, up to 80 characters."
	case errors.Is(err, ErrReviewMarkRange):
		return "A section needs a later out point."
	case errors.Is(err, ErrReviewMarkLimit):
		return "This review already has 40 moments."
	case errors.Is(err, ErrReviewNeedsThumbnail):
		return "Choose a rendered thumbnail first."
	case errors.Is(err, ErrReviewDropped):
		return "This project was dropped."
	case errors.Is(err, ErrReviewMark):
		return "That moment is not on this project."
	default:
		return "Could not update the project."
	}
}

// NormalizeReviewNote trims a review note. An empty note, or one over MaxReviewNoteRunes, is refused.
func NormalizeReviewNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if note == "" || utf8.RuneCountInString(note) > MaxReviewNoteRunes {
		return "", ErrReviewNote
	}
	return note, nil
}

// ReviewIssue is one checkbox a reviewer can add to a note.
type ReviewIssue struct {
	Key   string
	Label string
	Note  string
}

// ReviewIssueCatalog returns the review issues in checkbox order.
func ReviewIssueCatalog() []ReviewIssue {
	return []ReviewIssue{
		{Key: "weak_title", Label: "Weak title", Note: "Don't just describe what happens. Bait people into watching."},
		{Key: "timing", Label: "Starts late or ends early", Note: "The clip starts late or ends early."},
		{Key: "crop", Label: "Bad crop or wrong person", Note: "The crop is wrong, or the wrong person is on screen."},
		{Key: "teaser_on_short", Label: "Teaser on a Short", Note: "No teasers on Shorts."},
		{Key: "facts", Label: "Wrong name or facts", Note: "A name or fact is wrong."},
		{Key: "missing_teaser", Label: "Missing intro teaser", Note: "This long-form is missing its intro teaser."},
		{Key: "missing_end_card", Label: "Missing end card", Note: "The end card is missing."},
		{Key: "should_cut", Label: "Should have been cut", Note: "Something in this clip should have been cut out."},
		{Key: "too_mean", Label: "Too mean", Note: "This is too mean. Drop it."},
		{Key: "duplicate", Label: "Duplicate or recut", Note: "This is a duplicate or a recut."},
		{Key: "missing_description", Label: "Missing description", Note: "The description is missing."},
		{Key: "bad_thumbnail", Label: "Bad thumbnail", Note: "Replace the cover."},
	}
}

// ComposeReviewNote joins the notes for known keys, in catalog order, then an optional extra note.
// Unknown and duplicate keys are skipped. An empty result, or one over MaxReviewNoteRunes, is ErrReviewNote.
func ComposeReviewNote(keys []string, extra string) (string, error) {
	chosen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		chosen[key] = struct{}{}
	}
	parts := make([]string, 0, len(chosen))
	for _, issue := range ReviewIssueCatalog() {
		if _, ok := chosen[issue.Key]; !ok {
			continue
		}
		parts = append(parts, issue.Note)
	}
	note := strings.Join(parts, "\n")
	extra = strings.TrimSpace(extra)
	if extra != "" {
		if note != "" {
			note += "\n\n"
		}
		note += extra
	}
	if note == "" || utf8.RuneCountInString(note) > MaxReviewNoteRunes {
		return "", ErrReviewNote
	}
	return note, nil
}

// ReviewClock formats a project time as m:ss, or h:mm:ss once it reaches an hour.
func ReviewClock(us int64) string {
	if us < 0 {
		us = 0
	}
	total := int(us / 1_000_000)
	hours := total / 3600
	minutes := (total % 3600) / 60
	secs := total % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, secs)
	}
	return fmt.Sprintf("%d:%02d", minutes, secs)
}

// ReviewSpanClock formats a section as its in point and out point.
func ReviewSpanClock(startUS, endUS int64) string {
	return ReviewClock(startUS) + "–" + ReviewClock(endUS)
}

// ReviewMarks decodes stored review moments. Invalid JSON is an empty list.
func ReviewMarks(raw []byte) []ReviewMark {
	if len(raw) == 0 || string(raw) == "null" {
		return []ReviewMark{}
	}
	var marks []ReviewMark
	if err := json.Unmarshal(raw, &marks); err != nil || marks == nil {
		return []ReviewMark{}
	}
	out := make([]ReviewMark, 0, len(marks))
	for _, mark := range marks {
		clean, err := normalizeReviewMark(mark)
		if err != nil {
			continue
		}
		out = append(out, clean)
	}
	return out
}

// AddReviewMark appends one marker or section. The project stays within MaxReviewMarks.
func AddReviewMark(marks []ReviewMark, mark ReviewMark) ([]ReviewMark, error) {
	clean, err := normalizeReviewMark(mark)
	if err != nil {
		return nil, err
	}
	if len(marks) >= MaxReviewMarks {
		return nil, ErrReviewMarkLimit
	}
	out := append([]ReviewMark{}, marks...)
	return append(out, clean), nil
}

// RemoveReviewMark drops the moment at index.
func RemoveReviewMark(marks []ReviewMark, index int) ([]ReviewMark, error) {
	if index < 0 || index >= len(marks) {
		return nil, ErrReviewMark
	}
	out := append([]ReviewMark{}, marks[:index]...)
	return append(out, marks[index+1:]...), nil
}

// MarshalReviewMarks encodes moments for stitch_projects.review_marks.
func MarshalReviewMarks(marks []ReviewMark) ([]byte, error) {
	if marks == nil {
		marks = []ReviewMark{}
	}
	return json.Marshal(marks)
}

func normalizeReviewMark(mark ReviewMark) (ReviewMark, error) {
	mark.Kind = strings.TrimSpace(mark.Kind)
	mark.Label = strings.Join(strings.Fields(mark.Label), " ")
	if mark.Kind != ReviewMarker && mark.Kind != ReviewSection {
		return ReviewMark{}, ErrReviewMark
	}
	if mark.Label == "" || utf8.RuneCountInString(mark.Label) > MaxReviewMarkRunes {
		return ReviewMark{}, ErrReviewMarkLabel
	}
	if mark.StartUS < 0 || mark.StartUS > maxReviewUS || mark.EndUS < 0 || mark.EndUS > maxReviewUS {
		return ReviewMark{}, ErrReviewMark
	}
	if mark.Kind == ReviewMarker {
		mark.EndUS = 0
		return mark, nil
	}
	if mark.EndUS < mark.StartUS {
		mark.StartUS, mark.EndUS = mark.EndUS, mark.StartUS
	}
	if mark.EndUS <= mark.StartUS {
		return ReviewMark{}, ErrReviewMarkRange
	}
	return mark, nil
}

// ReviewChapters decodes stored YouTube chapter JSON. Invalid JSON is an empty list.
func ReviewChapters(raw []byte) []YouTubeChapter {
	chapters, err := decodeYouTubeChapters(raw)
	if err != nil || chapters == nil {
		return []YouTubeChapter{}
	}
	return chapters
}
