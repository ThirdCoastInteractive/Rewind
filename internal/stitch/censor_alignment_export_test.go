package stitch

import (
	"context"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestKeepsFinishedCensorExport(t *testing.T) {
	if !KeepsFinishedCensorExport(CensorTimingKeepsExport) {
		t.Fatal("timing repair must keep the finished file")
	}
	if KeepsFinishedCensorExport("superseded; pending derived file cleanup") {
		t.Fatal("ordinary supersession remains eligible for file cleanup")
	}
}

func TestExportCensorAlignerIsPlaybackCache(t *testing.T) {
	if censorExportAligner() != playbackCensorAligner() {
		t.Fatal("export censor alignment uses a separate client")
	}
}

func TestAlignExportCensorCuesSkipsWithoutDatabase(t *testing.T) {
	store := &Store{}
	if err := store.AlignExportCensorCues(context.Background(), Document{}, RenderOptions{}); err != nil {
		t.Fatal(err)
	}
	enabled := RenderOptions{Censor: &censor.Options{Enabled: true}}
	if err := store.AlignExportCensorCues(context.Background(), Document{}, enabled); err != nil {
		t.Fatal(err)
	}
}
