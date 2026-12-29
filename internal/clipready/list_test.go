package clipready

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEventTypes(t *testing.T) {
	accepted := []string{
		"video.created",
		"video.download_failed",
		"job.completed",
		"job.failed",
		"video.ready_for_clipping",
		"stitch.project_created",
		"stitch.project_updated",
		"export.completed",
		"export.failed",
		"live.started",
		"live.ended",
		"youtube.published",
		"youtube.failed",
	}
	consts := []string{
		EventVideoCreated,
		EventDownloadFailed,
		EventJobCompleted,
		EventJobFailed,
		EventReady,
		EventStitchCreated,
		EventStitchUpdated,
		EventExportCompleted,
		EventExportFailed,
		EventLiveStarted,
		EventLiveEnded,
		EventYouTubePublished,
		EventYouTubeFailed,
	}
	if !slices.Equal(consts, accepted) {
		t.Fatalf("constants %v", consts)
	}
	if len(accepted) != 13 {
		t.Fatalf("want 13 types, got %d", len(accepted))
	}
	for _, kind := range accepted {
		t.Run(kind, func(t *testing.T) {
			got, err := eventTypes([]string{" " + kind + " "})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, []string{kind}) {
				t.Fatalf("got %v", got)
			}
		})
	}
	for _, kind := range []string{"nope", "webhook.test"} {
		t.Run(kind, func(t *testing.T) {
			if _, err := eventTypes([]string{kind}); err == nil {
				t.Fatalf("%s accepted", kind)
			}
		})
	}
	if _, err := eventTypes([]string{EventVideoCreated, "webhook.test"}); err == nil {
		t.Fatal("webhook.test mixed with a known type was accepted")
	}
	for _, kind := range []string{
		"stitch.review_submitted",
		"stitch.review_sent_back",
		"stitch.review_approved",
		"stitch.review_dropped",
		"stitch.review_returned",
		"stitch.review_withdrawn",
		"stitch.review_reopened",
		"stitch.review_revised",
		"stitch.review_unlocked",
		"calendar.item_unlocked",
		"feedback.created",
		"series.proposed",
		"occurrence.filled",
		"moment.created",
		"topic.updated",
		"wiki.distill",
	} {
		t.Run(kind, func(t *testing.T) {
			got, err := eventTypes([]string{kind})
			if err != nil || !slices.Equal(got, []string{kind}) {
				t.Fatalf("got %v err %v", got, err)
			}
		})
	}
	for _, kind := range []string{"calendar", "calendar.", "wiki.draft", "moment. created"} {
		t.Run(kind, func(t *testing.T) {
			if _, err := eventTypes([]string{kind}); err == nil {
				t.Fatalf("%s accepted", kind)
			}
		})
	}
	for _, types := range [][]string{nil, {}, {"*"}, {" * "}} {
		got, err := eventTypes(types)
		if err != nil || len(got) != 0 {
			t.Fatalf("every type %v: got %v err %v", types, got, err)
		}
	}
	got, err := eventTypes(accepted)
	if err != nil || !slices.Equal(got, accepted) {
		t.Fatalf("all types: %v %v", got, err)
	}
}

func TestRowsPastPage(t *testing.T) {
	if maxEvents != 100 {
		t.Fatalf("documented max is 100, got %d", maxEvents)
	}
	if keep, more := rowsPastPage(0, maxEvents); keep != 0 || more {
		t.Fatalf("empty page keep=%d more=%v", keep, more)
	}
	if keep, more := rowsPastPage(int(maxEvents), maxEvents); keep != int(maxEvents) || more {
		t.Fatalf("full page keep=%d more=%v", keep, more)
	}
	if keep, more := rowsPastPage(int(maxEvents)+1, maxEvents); keep != int(maxEvents) || !more {
		t.Fatalf("past page keep=%d more=%v", keep, more)
	}
}

func TestShowPredicateUsesEffectiveResolver(t *testing.T) {
	sqlText := string(readTestFile(t, filepath.Join("..", "db", "sql", "queries", "clip_event_queries.sql")))
	show := section(t, sqlText, "sqlc.narg(show_creator_id)::uuid IS NULL", "ORDER BY v.created_at, v.id")
	if !strings.Contains(show, "effective_video_shows evs") || !strings.Contains(show, "evs.show_creator_id=sqlc.narg(show_creator_id)::uuid") {
		t.Fatalf("show predicate must use effective video shows:\n%s", show)
	}
	creator := section(t, sqlText, "sqlc.narg(creator_id)::uuid IS NULL", "sqlc.narg(show_creator_id)")
	if !strings.Contains(creator, "effective_video_shows evs") || !strings.Contains(creator, "evs.show_creator_id=sqlc.narg(creator_id)::uuid") {
		t.Fatalf("creator predicate changed:\n%s", creator)
	}

	genText := string(readTestFile(t, filepath.Join("..", "db", "clip_event_queries.sql_gen.go")))
	start := strings.Index(genText, "const listVideosIngestedSince")
	end := strings.Index(genText, "type ListVideosIngestedSinceParams")
	if start < 0 || end < start {
		t.Fatal("missing generated ListVideosIngestedSince SQL")
	}
	query := genText[start:end]
	genShow := section(t, query, "$4::uuid IS NULL", "ORDER BY v.created_at, v.id")
	if !strings.Contains(genShow, "effective_video_shows evs") || !strings.Contains(genShow, "evs.show_creator_id=$4::uuid") {
		t.Fatalf("generated show predicate:\n%s", genShow)
	}
}

func section(t *testing.T, text, start, end string) string {
	t.Helper()
	i := strings.Index(text, start)
	if i < 0 {
		t.Fatalf("missing %q", start)
	}
	rest := text[i:]
	j := strings.Index(rest, end)
	if j < 0 {
		t.Fatalf("missing %q after %q", end, start)
	}
	return rest[:j]
}

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
