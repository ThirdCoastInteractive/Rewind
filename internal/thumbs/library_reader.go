package thumbs

import (
	"context"
	"errors"
	"image"

	"thirdcoast.systems/rewind/internal/library"
)

// libraryReader adapts the library store to poster.LibraryReader.
type libraryReader struct {
	Store *library.Store
}

// Open reads one immutable library PNG. A missing file stays inside the library.
func (r libraryReader) Open(ctx context.Context, id string) (image.Image, error) {
	if r.Store == nil {
		return nil, errors.New("library image is unavailable")
	}
	img, err := r.Store.OpenVersion(ctx, id)
	if err != nil {
		return nil, errors.New("library image is unavailable")
	}
	return img, nil
}

// maskReader adapts the library store to poster.MaskReader.
type maskReader struct {
	Store *library.Store
}

// Open reads one stored subject-mask PNG.
func (r maskReader) Open(ctx context.Context, id string) (image.Image, error) {
	if r.Store == nil {
		return nil, errors.New("subject mask is unavailable")
	}
	img, err := r.Store.OpenMask(ctx, id)
	if err != nil {
		return nil, errors.New("subject mask is unavailable")
	}
	return img, nil
}

// UseLibrary attaches the shared plate and clipart store.
func (s *Service) UseLibrary(st *library.Store) {
	if s != nil {
		s.library = st
	}
}

// UseSubjectCapturer sets the optional one-shot matte capture. A nil capturer
// leaves renders on the stored PNG.
func (s *Service) UseSubjectCapturer(c SubjectCapturer) {
	if s != nil {
		s.capturer = c
	}
}

// Library is the shared plate and clipart store. It may be nil.
func (s *Service) Library() *library.Store {
	if s == nil {
		return nil
	}
	return s.library
}
