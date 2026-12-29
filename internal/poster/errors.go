package poster

import "errors"

// ErrNotFound is a missing project, video, or media file.
var ErrNotFound = errors.New("not found")

var errFontFile = errors.New("font file is missing or unreadable")

var errNilImage = errors.New("nil image")
