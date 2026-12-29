package templates

// PersonVoiceEnrollOption is a current manually mapped speaker eligible for preview.
type PersonVoiceEnrollOption struct {
	VideoID, Title, Speaker, SourceFingerprint, TurnHash, SelectionKey string
	Eligibility                                                        string
	SpeechSeconds, DurationSeconds, RangeStartSeconds, RangeEndSeconds float64
	CanWrite                                                           bool
}

// PersonVoiceSample is a playable representative span from stored speaker turns.
type PersonVoiceSample struct {
	VideoID, Title, Speaker, AudioURL string
	Start, End                        float64
}

// PersonVoicePanelView contains tenant-scoped enrollment and reel data.
type PersonVoicePanelView struct {
	PersonID, SelectedSelection, RangeStartInput, RangeEndInput       string
	Options                                                           []PersonVoiceEnrollOption
	Samples                                                           []PersonVoiceSample
	PreviewVideoID, PreviewSpeaker, PreviewEligibility, PreviewStatus string
	PreviewSamples                                                    int
	PreviewStartSeconds, PreviewEndSeconds                            float64
	PreviewSpeechSeconds                                              float64
	PreviewReady                                                      bool
	PreviewAlreadySaved                                               bool
	Notice, Error                                                     string
}

// PersonVoiceReview is one candidate with playable stored-turn spans.
type PersonVoiceReview struct {
	VideoID, VideoTitle, Speaker, PersonID, PersonName, RowID string
	SourceFingerprint, TurnHash                               string
	Score, Margin, SpeechSeconds                              float64
	CanWrite                                                  bool
	RunnerUpName                                              string
	RunnerUpScore                                             *float64
	Snippets                                                  []PersonVoiceSample
}

// PersonReviewPanelView contains bounded review candidates for one person.
type PersonReviewPanelView struct {
	PersonID         string
	Items            []PersonVoiceReview
	AssignablePeople []PersonDirectory
	NextOffset       int
	Offset           int
	PendingCount     int
	Notice, Error    string
}
