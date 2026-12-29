package ffmpeg

import (
	"reflect"
	"testing"
)

func TestWithProgressArgsInsertsPipe(t *testing.T) {
	got := withProgressArgs([]string{"-hide_banner", "-y", "-i", "in.mp4", "out.mp4"})
	want := []string{"-hide_banner", "-y", "-progress", "pipe:1", "-nostats", "-i", "in.mp4", "out.mp4"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	again := withProgressArgs(got)
	if !reflect.DeepEqual(again, got) {
		t.Fatal("second insert")
	}
}

func TestWithProgressArgsKeepsLoglevelValue(t *testing.T) {
	got := withProgressArgs([]string{"-hide_banner", "-loglevel", "error", "-y", "-i", "in.mp4", "out.mp4"})
	want := []string{"-hide_banner", "-loglevel", "error", "-y", "-progress", "pipe:1", "-nostats", "-i", "in.mp4", "out.mp4"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}
