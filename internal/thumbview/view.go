// Package thumbview defines data passed from thumbnail handlers to templates.
package thumbview

// Editor contains server-rendered thumbnail editor state.
type Editor struct {
	ProjectID, ThumbnailID                                                                        string
	Name, SizePreset, Layout, StyleKey                                                            string
	Rev, Width, Height                                                                            int
	ScrubberMax                                                                                   float64
	ReadOnly, SafeZoneOn, AutoNudge                                                               bool
	CreateURL, AddLayerURL, StyleURL, LayoutURL, SafeZoneURL, RepairURL, RenderURL, SetProjectURL string
	RefreshURL                                                                                    string
	SuggestURL, HistoryURL, UndoURL, RedoURL, RetryURL, ImportURL                                 string
	Layers                                                                                        []Layer
	Styles                                                                                        []Style
	Suggestions                                                                                   []Suggestion
	Previews                                                                                      []Preview
	Assets                                                                                        []Asset
	History                                                                                       []History
	RetryRequests                                                                                 []Retry
	Errors                                                                                        []string
	RetryStatus, RetryNote                                                                        string
	ImportMessage                                                                                 string
	// PinnedCoverURL is the JPEG publish keeps when the open spec is the template placeholder.
	PinnedCoverURL string
	// PinnedCoverStub is true when Render must not replace that JPEG.
	PinnedCoverStub bool
	GenerateURL     string
	JobStreamURL    string
	Library         []LibraryTile
	ImageJob        ImageJob
}

// LibraryTile is one reusable plate or clipart version.
type LibraryTile struct {
	VersionID, Title, Kind, URL, ModelID, Seed string
}

// ImageJob is the plate or clipart job shown beside the canvas.
// Step and Steps are the scheduler count. There is no percent.
type ImageJob struct {
	ID, Status, Error, CancelURL string
	Step, Steps                  int
}

// Layer is a resolved layer in output-pixel coordinates.
type Layer struct {
	Index                                              int
	Type, VideoID, FrameURL, Role, PlaceAnchor, Anchor string
	Time                                               float64
	X, Y, Width, Height                                float64
	XYX, XYY                                           float64
	FaceX, FaceY, FaceWidth, FaceHeight                float64
	CropX, CropY, CropX1, CropY1                       float64
	FontSize, MaxWidth                                 int
	Text, ColorKey, Color, BorderColor                 string
	Mask, Pop                                          string
	HeadScale, BodyScale                               float64
	Selected, Editable, Visible, Locked                bool
	Provenance, LibraryVersionID, ImageURL, ModelID    string
	Seed                                               string
	Words                                              []Word
}

// Word describes a word and its style key in a text layer.
type Word struct{ Text, ColorKey string }

// Style is a selectable named style preset.
type Style struct {
	Key, Label, Detail       string
	Fill, Fill2, Accent, Box string
	Selected                 bool
}

// Suggestion is a frame candidate returned by the server.
type Suggestion struct {
	Time                 float64
	VideoID              string
	Tag, Score, FrameURL string
}

// Preview is a server-rendered preview at one output size.
type Preview struct {
	Size, Label, URL, SafeStatus string
	Width, Height, Bytes         int
}

// Asset is a rendered project thumbnail asset.
type Asset struct {
	ID, RenderID, Name, URL, Status string
	Width, Height, Bytes            int
	IsProjectThumbnail, CanSet      bool
	RetryStatus                     string
}

// History is one undoable edit entry.
type History struct {
	Rev                       int
	At, Author, Kind, Summary string
}

type Retry struct {
	ID, Status, Resolution, Note, NewTargetID string
	TargetAuthorKind, TargetAuthorID          string
	RequestedAt                               string
}
