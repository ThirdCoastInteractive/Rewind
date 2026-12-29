package ingest

import (
	"context"
	"testing"

	xtlang "golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
)

func parseTestLang(t *testing.T, raw string) xtlang.Tag {
	t.Helper()
	tag, err := xtlang.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

func TestCaptionImportStatus(t *testing.T) {
	enabled, source := CaptionImportStatus("1", true, true)
	if enabled || source != "env" {
		t.Fatalf("env override: enabled=%v source=%s", enabled, source)
	}
	enabled, source = CaptionImportStatus("", false, true)
	if enabled || source != "default" {
		t.Fatalf("default: enabled=%v source=%s", enabled, source)
	}
	enabled, source = CaptionImportStatus("", true, true)
	if !enabled || source != "setting" {
		t.Fatalf("setting on: enabled=%v source=%s", enabled, source)
	}
	enabled, source = CaptionImportStatus("", true, false)
	if enabled || source != "setting" {
		t.Fatalf("setting off: enabled=%v source=%s", enabled, source)
	}
	enabled, source = CaptionImportStatus("0", true, true)
	if !enabled || source != "setting" {
		t.Fatalf("other env: enabled=%v source=%s", enabled, source)
	}
}

func TestCaptionImportEnabledUsesBoolAndEnv(t *testing.T) {
	if runtimecfg.Defaults()[CatchupCaptionImportKey] != false {
		t.Fatal("ingest.catchup_caption_import default is not false")
	}
	if captionImportEnabled(context.Background()) {
		t.Fatal("unset snapshot imported captions")
	}
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{CatchupCaptionImportKey: true})
	if !captionImportEnabled(ctx) {
		t.Fatal("setting true was ignored")
	}
	t.Setenv(DisableCatchupCaptionImportEnv, "1")
	if captionImportEnabled(ctx) {
		t.Fatal("env override did not force import off")
	}
}

func TestCatchupSkipsSidecarUpsertWhenImportDisabled(t *testing.T) {
	// A dirty sidecar plus a stored primary must not reach the sidecar upsert.
	if catchupImportsCaptionSidecar(false, true) {
		t.Fatal("disabled import with a primary row would upsert the sidecar")
	}
	if catchupImportsCaptionSidecar(false, false) {
		t.Fatal("disabled import with no primary row would upsert the sidecar")
	}
	if catchupImportsCaptionSidecar(true, true) {
		t.Fatal("primary row would still import from disk")
	}
	if !catchupImportsCaptionSidecar(true, false) {
		t.Fatal("import on and no primary row should read the sidecar")
	}
}

func TestSidecarTranscriptSourceAndAutoTrack(t *testing.T) {
	speech := []captions.Cue{{Start: 0, End: 2, Text: "hello"}}
	if sidecarTranscriptSource("video.captions.en.vtt", speech) != transcription.SourceYTManual {
		t.Fatal("manual english")
	}
	if sidecarTranscriptSource("video.en.auto.vtt", speech) != transcription.SourceYTAuto {
		t.Fatal("auto filename")
	}
	if sidecarTranscriptSource("video.captions.es.vtt", speech) != transcription.SourceYTAuto {
		t.Fatal("non-english filename follows subtitleKindFromFilename")
	}
	slivers := []captions.Cue{
		{Start: 0, End: 0.01, Text: "a"},
		{Start: 1, End: 1.01, Text: "b"},
		{Start: 2, End: 4, Text: "c"},
	}
	if sidecarTranscriptSource("video.captions.en.vtt", slivers) != transcription.SourceYTAuto {
		t.Fatal("sliver file")
	}
	got := autoTrackLanguage(parseTestLang(t, "en")).String()
	if got != "en-x-ytauto" {
		t.Fatalf("en auto track %q", got)
	}
	if autoTrackLanguage(parseTestLang(t, "und")).String() != "en-x-ytauto" {
		t.Fatal("und auto track")
	}
	if autoTrackLanguage(parseTestLang(t, "es")).String() != "es-x-ytauto" {
		t.Fatal("es auto track")
	}
	if autoTrackLanguage(parseTestLang(t, "en-x-ytauto")).String() != "en-x-ytauto" {
		t.Fatal("already auto")
	}
}
