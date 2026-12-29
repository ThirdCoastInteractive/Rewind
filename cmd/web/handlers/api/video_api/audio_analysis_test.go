package video_api

import (
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

func TestSentimentSampleKeepsTheEndOfALongEpisode(t *testing.T) {
	const total = 1427
	const cap = 500
	kept := 0
	first, last := 0, 0
	for n := 1; n <= total; n++ {
		if !keepSentimentSample(n, total, cap) {
			continue
		}
		if kept == 0 {
			first = n
		}
		last = n
		kept++
	}
	if first != 1 || last != total {
		t.Fatalf("sample ends at %d..%d, want 1..%d", first, last, total)
	}
	if kept > cap+1 {
		t.Fatalf("kept %d windows, cap %d", kept, cap)
	}
	all := 0
	for n := 1; n <= 1427; n++ {
		if keepSentimentSample(n, 1427, speechSentimentCap) {
			all++
		}
	}
	if all != 1427 {
		t.Fatalf("under the cap kept %d of 1427", all)
	}
}

func TestAnalysisStatusWithJob(t *testing.T) {
	jobs := []analysisJobState{
		{Kind: "diarize", Status: "failed", LastError: "sidecar down"},
		{Kind: "diarize", Status: "queued"},
		{Kind: "audio_events", Status: "waiting_model"},
	}
	status, detail := analysisStatusWithJob("missing", "", "diarize", jobs)
	if status != "queued" || detail != "" {
		t.Fatalf("queued diarize = %s %q", status, detail)
	}
	status, detail = analysisStatusWithJob("missing", "", "audio_events", jobs)
	if status != "waiting_model" {
		t.Fatalf("audio status = %s", status)
	}
	status, detail = analysisStatusWithJob("succeeded", "", "diarize", jobs)
	if status != "succeeded" {
		t.Fatalf("succeeded was replaced: %s", status)
	}
	status, detail = analysisStatusWithJob("invalid", "speaker query failed", "diarize", jobs)
	if status != "invalid" || detail != "speaker query failed" {
		t.Fatalf("load error was replaced: %s %q", status, detail)
	}
	status, detail = analysisStatusWithJob("stale", "", "diarize", []analysisJobState{{Kind: "diarize", Status: "failed"}})
	if status != "failed" || detail != "The last attempt failed." {
		t.Fatalf("failed diarize = %s %q", status, detail)
	}
}

func TestDecodeAudioSpeakerTurnsValidatesAndNormalizes(t *testing.T) {
	duration := int32(3)
	turns, err := decodeAudioSpeakerTurns([]byte(`[{"start":0,"end":1,"speaker":""},{"start":1,"end":2,"speaker":"speaker_1"}]`), &duration)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 || turns[0].Speaker != "anonymous" || turns[1].Speaker != "speaker_1" {
		t.Fatalf("decoded turns = %#v", turns)
	}
	for _, raw := range [][]byte{[]byte(`null`), []byte(`{"start":0}`), []byte(`[{"start":2,"end":1,"speaker":"speaker_1"}]`)} {
		if _, err := decodeAudioSpeakerTurns(raw, &duration); err == nil {
			t.Errorf("invalid turn payload was accepted: %s", raw)
		}
	}
	quarter := int32(28505)
	clamped, err := decodeAudioSpeakerTurns([]byte(`[{"start":28488.86,"end":28505.19,"speaker":"speaker_3"}]`), &quarter)
	if err != nil {
		t.Fatal(err)
	}
	if len(clamped) != 1 || clamped[0].End != 28505 || clamped[0].Speaker != "speaker_3" {
		t.Fatalf("clamped turn = %#v", clamped)
	}
	over, err := decodeAudioSpeakerTurns([]byte(`[{"start":0,"end":4,"speaker":"speaker_1"}]`), &duration)
	if err != nil {
		t.Fatal(err)
	}
	if len(over) != 1 || over[0].End != 3 {
		t.Fatalf("overhanging turn = %#v", over)
	}
	if _, err := decodeAudioSpeakerTurns([]byte(`[{"start":28506,"end":28507,"speaker":"speaker_1"}]`), &quarter); err == nil || !strings.Contains(err.Error(), "outside this video") {
		t.Fatal(err)
	}
}

func TestAudioSpeakerLabelsAndPagination(t *testing.T) {
	turns := make([]templates.AudioSpeakerTurn, 0, 205)
	for i := 0; i < 205; i++ {
		speaker := "speaker_1"
		if i%2 == 0 {
			speaker = ""
		}
		turns = append(turns, templates.AudioSpeakerTurn{Start: float64(i), End: float64(i + 1), Speaker: speaker})
	}
	labels := audioSpeakerLabels(turns)
	if len(labels) != 2 || labels[0] != "anonymous" || labels[1] != "speaker_1" {
		t.Fatalf("speaker labels = %#v", labels)
	}
	first, page, pageCount := pageAudioSpeakerTurns(turns, "", 1)
	if len(first) != 100 || page != 1 || pageCount != 3 {
		t.Fatalf("page one: rows=%d page=%d pageCount=%d", len(first), page, pageCount)
	}
	last, page, pageCount := pageAudioSpeakerTurns(turns, "", 99)
	if len(last) != 5 || page != 3 || pageCount != 3 {
		t.Fatalf("clamped last page: rows=%d page=%d pageCount=%d", len(last), page, pageCount)
	}
	anonymous, page, pageCount := pageAudioSpeakerTurns(turns, "ANONYMOUS", 1)
	if len(anonymous) != 100 || page != 1 || pageCount != 2 {
		t.Fatalf("anonymous page: rows=%d page=%d pageCount=%d", len(anonymous), page, pageCount)
	}
	for _, row := range anonymous {
		if row.Speaker != "anonymous" {
			t.Fatalf("non-anonymous turn included: %#v", row)
		}
	}
}

func TestFilterHiddenAudioSpeakerTurns(t *testing.T) {
	turns := []templates.AudioSpeakerTurn{
		{Start: 0, End: 1, Speaker: "speaker_1"},
		{Start: 1, End: 2, Speaker: "SPEAKER_3"},
		{Start: 2, End: 3, Speaker: "speaker_9"},
	}
	visible := filterHiddenAudioSpeakerTurns(turns, map[string]struct{}{"speaker_3": {}})
	if len(visible) != 2 || visible[0].Speaker != "speaker_1" || visible[1].Speaker != "speaker_9" {
		t.Fatalf("visible turns = %#v", visible)
	}
}

func TestAudioSpeakerVisibilityChoiceUsesCurrentLabels(t *testing.T) {
	if got, ok := audioSpeakerVisibilityChoice(" SPEAKER_3 ", []string{"speaker_1", "speaker_3"}); !ok || got != "speaker_3" {
		t.Fatalf("matched label = %q, %t", got, ok)
	}
	if _, ok := audioSpeakerVisibilityChoice("speaker_3", []string{"speaker_1"}); ok {
		t.Fatal("speaker absent from the current analysis was accepted")
	}
}

func TestAudioSpeakerVisibilityScopeIsBoundToDiarization(t *testing.T) {
	if !audioSpeakerVisibilityScopeMatches("source-a", "turns-a", "source-a", "turns-a") {
		t.Fatal("current diarization scope was rejected")
	}
	for _, tc := range []struct{ source, turns string }{{"source-b", "turns-a"}, {"source-a", "turns-b"}, {"", "turns-a"}} {
		if audioSpeakerVisibilityScopeMatches(tc.source, tc.turns, "source-a", "turns-a") {
			t.Errorf("stale scope %q/%q was accepted", tc.source, tc.turns)
		}
	}
}

func TestResetHiddenAudioSpeakerFilter(t *testing.T) {
	hidden := map[string]struct{}{"speaker_3": {}}
	if got := resetHiddenAudioSpeakerFilter("SPEAKER_3", hidden); got != "" {
		t.Fatalf("hidden filter = %q; want all speakers", got)
	}
	if got := resetHiddenAudioSpeakerFilter("speaker_1", hidden); got != "speaker_1" {
		t.Fatalf("visible filter = %q", got)
	}
}

func TestRequestedAudioSpeakerDefaultsToAllAndValidatesSelection(t *testing.T) {
	labels := []string{"anonymous", "speaker_0", "speaker_1"}
	selected, err := requestedAudioSpeaker("", labels)
	if err != nil || selected != "" {
		t.Fatalf("empty speaker selection = %q, %v; want all speakers", selected, err)
	}
	all, _, _ := pageAudioSpeakerTurns([]templates.AudioSpeakerTurn{
		{Start: 0, End: 1, Speaker: "speaker_0"},
		{Start: 1, End: 2, Speaker: "speaker_1"},
	}, selected, 1)
	if len(all) != 2 || all[0].Speaker != "speaker_0" || all[1].Speaker != "speaker_1" {
		t.Fatalf("default selection omitted named speakers: %#v", all)
	}
	selected, err = requestedAudioSpeaker(" anonymous ", labels)
	if err != nil || selected != "anonymous" {
		t.Fatalf("anonymous selection = %q, %v", selected, err)
	}
	if _, err := requestedAudioSpeaker("speaker_9", labels); err == nil {
		t.Fatal("unknown speaker selection was accepted")
	}
}

func TestAudioAnalysisPageAndFreshnessStates(t *testing.T) {
	for raw, want := range map[string]int{"": 1, "2": 2, "01": 1} {
		got, err := requestedAudioPage(raw)
		if err != nil || got != want {
			t.Errorf("requestedAudioPage(%q) = %d, %v; want %d", raw, got, err, want)
		}
	}
	for _, raw := range []string{"0", "-1", "x"} {
		if _, err := requestedAudioPage(raw); err == nil {
			t.Errorf("invalid page %q was accepted", raw)
		}
	}
	for _, tc := range []struct {
		source, current string
		status          string
	}{
		{"", "current", "unverified"},
		{"old", "", "unverified"},
		{"old", "current", "stale"},
		{"current", "current", "succeeded"},
	} {
		got, _ := analysisFreshness(tc.source, tc.current)
		if got != tc.status {
			t.Errorf("analysisFreshness(%q, %q) = %q, want %q", tc.source, tc.current, got, tc.status)
		}
	}
}

func TestSpeakerIdentityPeopleQueryKeepsNamedPeopleBeforeLimit(t *testing.T) {
	query := mustNamedQuery(t, "SpeakerIdentityPeople")
	order := strings.Index(query, "ORDER BY (p.name IS NULL OR btrim(p.name) = '') ASC")
	limit := strings.Index(query, "LIMIT 200")
	if order < 0 || limit < 0 || order > limit {
		t.Fatalf("speaker identity picker must sort named people before the 200-row cap: %s", query)
	}
}

func mustNamedQuery(t *testing.T, name string) string {
	t.Helper()
	sql, err := db.NamedQuery(name)
	if err != nil {
		t.Fatal(err)
	}
	return sql
}
