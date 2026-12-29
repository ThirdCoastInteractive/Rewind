package transcription

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/text/language"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestSnapshotCuesKeepsTheSavedText(t *testing.T) {
	raw := []byte(`{"lang":"en","text":"he fucking left","cues":[{"start":1,"end":2,"text":"he fucking left","words":[{"text":"he","start":1,"end":1.2}]}]}`)
	saved, err := decodeTranscriptSnapshot(raw)
	if err != nil || saved.Text != "he fucking left" || language.Tag(saved.Lang).String() != "en" {
		t.Fatalf("saved=%+v err=%v", saved, err)
	}
	if !strings.Contains(string(saved.Cues), "fucking") {
		t.Fatalf("cues %s", saved.Cues)
	}
	filled, err := decodeTranscriptSnapshot([]byte(`{"lang":"en","text":"","cues":[{"start":1,"end":2,"text":"hello there"}]}`))
	if err != nil || filled.Text != captions.PlainText([]captions.Cue{{Text: "hello there"}}) {
		t.Fatalf("filled %+v err=%v", filled, err)
	}
}

func TestSnapshotRejectsUnreadableCues(t *testing.T) {
	for _, raw := range []string{`{}`, `{"lang":"fr"}`, `{"lang":"fr","cues":null}`, `{"lang":"fr","cues":"null"}`, `{"lang":"fr","cues":{}}`} {
		if _, err := decodeTranscriptSnapshot([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	saved, err := decodeTranscriptSnapshot([]byte(`{"lang":"fr","cues":"[]","raw":"original"}`))
	if err != nil || string(saved.Cues) != "[]" || saved.Raw != "original" {
		t.Fatalf("saved=%+v err=%v", saved, err)
	}
}

func TestRestoreConfirmationRequiresPreview(t *testing.T) {
	for _, p := range []TranscriptRestore{{}, {ExpectedHash: snapshotPrefix + strings.Repeat("a", 64)}, {JobID: pgtype.UUID{Valid: true}, ExpectedHash: "old"}} {
		if _, err := p.Confirm(context.Background(), nil, pgtype.UUID{}); !errors.Is(err, ErrTranscriptChanged) {
			t.Fatalf("unguarded confirmation %v", err)
		}
	}
}
