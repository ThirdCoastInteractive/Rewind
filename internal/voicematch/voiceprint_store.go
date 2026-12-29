package voicematch

import (
	"context"
	"errors"
)

var (
	// ErrPersonNotFound is an enroll of an id that is not a person.
	ErrPersonNotFound = errors.New("person not found")
	// ErrShowCreator refuses a voice profile for a show creator. Profiles are keyed by person id.
	ErrShowCreator = errors.New("show creator cannot be enrolled")
	// ErrHumanLabel refuses an enroll that would replace a human label on that speaker.
	ErrHumanLabel = errors.New("human label would be replaced")
	// ErrNotFound is an unknown video, person, or speaker on relabel.
	ErrNotFound = errors.New("not found")
	// ErrVideoNotFound is an enroll video id that is not in the archive.
	ErrVideoNotFound = errors.New("video not found")
	// ErrSpeakerNotFound is a speaker label that is not in this video's turns.
	ErrSpeakerNotFound = errors.New("speaker not found")
	// ErrTurnsMissing means this video has no usable diarization to measure.
	ErrTurnsMissing = errors.New("speaker turns are not available")
	// ErrActorRequired means a real enroll has no user to record on the profile.
	ErrActorRequired = errors.New("actor is required")
	// ErrDatabaseUnavailable means the voiceprint store has no database.
	ErrDatabaseUnavailable = errors.New("database unavailable")
)

// Store is the voiceprint catalog. Dry-run requests write nothing.
// One person has one profile, keyed by person id.
type Store interface {
	Enroll(ctx context.Context, in EnrollRequest) (EnrollResult, error)
	List(ctx context.Context, personID string) ([]Voiceprint, error)
	Relabel(ctx context.Context, in RelabelRequest) (RelabelResult, error)
}

var (
	_ Store = (*Memory)(nil)
	_ Store = (*DBStore)(nil)
)
