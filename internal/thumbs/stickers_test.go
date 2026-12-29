package thumbs

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/poster"
)

type fakeStickers struct {
	calls int
	err   error
}

func (f *fakeStickers) Prepare(context.Context, string, string) error {
	f.calls++
	return f.err
}

func TestAppendSVGStickerValidatesBeforeKeepingTheLayer(t *testing.T) {
	spec := &poster.Spec{Size: []int{1280, 720}, Layers: []poster.Layer{{Type: "bar", Box: []float64{0, 0, 8, 8}}}}
	index, err := AppendSVGSticker(spec, poster.Layer{Type: "svg", SVGSource: "freesvg", SVGID: "75119", Box: []float64{20, 20, 40, 40}})
	if err != nil || index != 1 || len(spec.Layers) != 2 {
		t.Fatalf("index=%d layers=%d err=%v", index, len(spec.Layers), err)
	}
	_, err = AppendSVGSticker(spec, poster.Layer{Type: "svg", SVGSource: "freesvg", SVGID: "nope", Box: []float64{20, 20, 40, 40}})
	if err == nil || len(spec.Layers) != 2 {
		t.Fatalf("invalid append layers=%d err=%v", len(spec.Layers), err)
	}
}

func TestAddSVGStickerDoesNotFetchOrTouchTheDraftOnBadInput(t *testing.T) {
	lib := &fakeStickers{err: errors.New("FreeSVG is not connected. Sign in on the admin clipart page.")}
	svc := NewService(nil, nil, nil)
	svc.UseStickerLibrary(lib)
	actor := Actor{UserID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, Kind: "bot", Name: "test"}
	if _, _, err := svc.AddSVGSticker(context.Background(), Actor{}, pgtype.UUID{}, nil, "freesvg", "75119", []float64{0, 0, 10, 10}, 0); err == nil || lib.calls != 0 {
		t.Fatalf("unauthenticated fetch calls=%d err=%v", lib.calls, err)
	}
	if _, _, err := svc.AddSVGSticker(context.Background(), actor, pgtype.UUID{}, nil, "freesvg", "75119", []float64{0, 0, 10, 10}, 9); err == nil || lib.calls != 0 {
		t.Fatalf("bad rotate fetched calls=%d err=%v", lib.calls, err)
	}
	_, _, err := svc.AddSVGSticker(context.Background(), actor, pgtype.UUID{}, nil, "freesvg", "75119", []float64{0, 0, 10, 10}, 0)
	if err == nil || err.Error() != lib.err.Error() || lib.calls != 1 {
		t.Fatalf("fetch failure calls=%d err=%v", lib.calls, err)
	}
}
