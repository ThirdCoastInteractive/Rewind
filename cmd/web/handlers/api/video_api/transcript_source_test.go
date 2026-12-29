package video_api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	xtlang "golang.org/x/text/language"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
	utilLanguage "thirdcoast.systems/rewind/pkg/utils/language"
)

func TestTranscriptDatabaseRowWinsOverPartialVTTAndPagesThroughAllCues(t *testing.T) {
	stored := make([]captions.Cue, 1000)
	for i := range stored {
		stored[i] = captions.Cue{Start: float64(i), End: float64(i) + 0.5, Text: fmt.Sprintf("database cue %d", i)}
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	partialVTT := []components.TranscriptCue{{Start: 895, End: 896, Text: "only sidecar cue"}}
	sidecarCalled := false
	cues, err := transcriptCues(&db.VideoTranscript{Cues: raw}, nil, func() []components.TranscriptCue {
		sidecarCalled = true
		return partialVTT
	})
	if err != nil {
		t.Fatal(err)
	}
	if sidecarCalled || len(cues) != 1000 || cues[0].Text != "database cue 0" {
		t.Fatalf("selected %d cues, first=%#v, sidecar=%v", len(cues), cues[0], sidecarCalled)
	}
	var all []components.TranscriptCue
	for offset := 0; offset < len(cues); {
		page := transcriptWindow(cues, nil, offset, 200)
		all = append(all, page.Cues...)
		if page.Cursor <= offset {
			t.Fatalf("pagination stopped at %d of %d cues", offset, len(cues))
		}
		offset = page.Cursor
	}
	if len(all) != 1000 || all[999].Text != "database cue 999" {
		t.Fatalf("pagination returned %d cues, last=%#v", len(all), all[len(all)-1])
	}
}

func TestTranscriptSidecarOnlyWhenDatabaseRowIsMissing(t *testing.T) {
	sidecar := []components.TranscriptCue{{Start: 12, End: 13, Text: "platform subtitle"}}
	called := false
	got, err := transcriptCues(nil, pgx.ErrNoRows, func() []components.TranscriptCue {
		called = true
		return sidecar
	})
	if err != nil || !called || len(got) != 1 || got[0].Text != "platform subtitle" {
		t.Fatalf("missing row sidecar: got=%#v called=%v err=%v", got, called, err)
	}
	called = false
	got, err = transcriptCues(nil, errors.New("database unavailable"), func() []components.TranscriptCue {
		called = true
		return sidecar
	})
	if err == nil || called || got != nil {
		t.Fatalf("database error: got=%#v called=%v err=%v", got, called, err)
	}
}

func TestCaptionsTrackVTTUsesStoredTranscriptAndLanguage(t *testing.T) {
	stored, _ := json.Marshal([]captions.Cue{{Start: 1788, End: 1790, Text: "last database cue"}})
	body, lang, err := storedTranscriptVTT(&db.VideoTranscript{Lang: utilLanguage.Tag(xtlang.Spanish), Cues: stored})
	if err != nil {
		t.Fatal(err)
	}
	if lang != "es" || !strings.Contains(string(body), "last database cue") || !strings.Contains(string(body), "00:29:48.000 --> 00:29:50.000") {
		t.Fatalf("stored transcript VTT lang=%q body=%s", lang, body)
	}
}
