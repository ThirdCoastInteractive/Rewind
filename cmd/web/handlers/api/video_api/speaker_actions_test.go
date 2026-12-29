package video_api

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

func TestRegisterSpeakerActions(t *testing.T) {
	RegisterSpeakerActions(nil, nil, nil)
	e := echo.New()
	RegisterSpeakerActions(e.Group("/api"), nil, nil)
	got := map[string]bool{}
	for _, route := range e.Routes() {
		got[route.Method+" "+route.Path] = true
	}
	for _, want := range []string{
		"POST /api/videos/:id/speakers/merge",
		"POST /api/videos/:id/speakers/rediarize",
	} {
		if !got[want] {
			t.Errorf("missing route %s in %v", want, got)
		}
	}
}

func TestSpeakerMergePlanMovesPersonAndClearsFrom(t *testing.T) {
	person := testSpeakerUUID(t, "33333333-3333-3333-3333-333333333333")
	creator := testSpeakerUUID(t, "44444444-4444-4444-4444-444444444444")
	kept := testSpeakerUUID(t, "55555555-5555-5555-5555-555555555555")
	plan := planVideoSpeakerMerge("speaker_3", "speaker_4", map[string]speakerActionTag{
		"speaker_3": {DisplayName: "Devan Costa", PersonID: person, WikiTree: "creator", WikiSlug: "from-wiki"},
		"speaker_4": {DisplayName: "Devan Costa", CreatorID: creator, WikiTree: "creator", WikiSlug: "devan"},
	})
	if !plan.PersonMoved || len(plan.Saves) != 2 {
		t.Fatalf("plan %+v", plan)
	}
	if plan.Saves[0].Speaker != "speaker_4" || plan.Saves[0].DisplayName != "Devan Costa" || plan.Saves[0].PersonID != person {
		t.Fatalf("into save %+v", plan.Saves[0])
	}
	if plan.Saves[0].CreatorID != creator || plan.Saves[0].WikiTree != "creator" || plan.Saves[0].WikiSlug != "devan" {
		t.Fatalf("into links were not kept %+v", plan.Saves[0])
	}
	if plan.Saves[1].Speaker != "speaker_3" || plan.Saves[1].DisplayName != "" || plan.Saves[1].PersonID.Valid || plan.Saves[1].CreatorID.Valid || plan.Saves[1].WikiSlug != "" {
		t.Fatalf("from label was not cleared %+v", plan.Saves[1])
	}
	for _, save := range plan.Saves {
		var zero speakeridentity.SaveInput
		if save.VideoID != zero.VideoID {
			t.Fatal("plan stored a video id")
		}
	}
	stays := planVideoSpeakerMerge("speaker_3", "speaker_4", map[string]speakerActionTag{
		"speaker_3": {PersonID: person},
		"speaker_4": {PersonID: kept, DisplayName: "Host"},
	})
	if stays.PersonMoved || len(stays.Saves) != 1 || stays.Saves[0].Speaker != "speaker_3" || stays.Saves[0].PersonID.Valid {
		t.Fatalf("into person should stay %+v", stays)
	}
}

func TestCanonicalVideoSpeakerUsesStoredLabel(t *testing.T) {
	turns := []analysistimeline.Turn{
		{Start: 0, End: 1, Speaker: "speaker_3"},
		{Start: 1, End: 2, Speaker: "SPEAKER_UNKNOWN"},
	}
	got, ok := canonicalVideoSpeaker(turns, " Speaker_3 ")
	if !ok || got != "speaker_3" {
		t.Fatalf("canonical = %q %v", got, ok)
	}
	got, ok = canonicalVideoSpeaker(turns, "anonymous")
	if !ok || got != "SPEAKER_UNKNOWN" {
		t.Fatalf("anonymous canonical = %q %v", got, ok)
	}
	if _, ok = canonicalVideoSpeaker(turns, "speaker_9"); ok {
		t.Fatal("unknown speaker matched")
	}
	if _, ok = canonicalVideoSpeaker(turns, " "); ok {
		t.Fatal("blank speaker matched")
	}
}

func TestSpeakerMergeLineAndConfirm(t *testing.T) {
	line := speakerMergeLine(false, "speaker_3", "speaker_4", false, "")
	if line != "Merge speaker_3 into speaker_4. speaker_4 stays. The speaker_3 name is cleared. Turns stay." {
		t.Fatal(line)
	}
	moved := speakerMergeLine(false, "Devan Costa (speaker_3)", "Host (speaker_4)", true, "Devan Costa")
	if !strings.Contains(moved, "Devan Costa moves onto Host (speaker_4).") || strings.Contains(moved, "Turns are deleted") {
		t.Fatal(moved)
	}
	done := speakerMergeLine(true, "speaker_3", "speaker_4", true, "")
	if !strings.HasPrefix(done, "Merged ") || !strings.Contains(done, "The linked person moved onto speaker_4.") {
		t.Fatal(done)
	}
	if !speakerMergeConfirmed("1") || !speakerMergeConfirmed(" 1 ") || speakerMergeConfirmed("true") || speakerMergeConfirmed("yes") || speakerMergeConfirmed("") {
		t.Fatal("confirm accepts more than the second post")
	}
}

func TestParseSpeakerCap(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		{in: "", want: 20},
		{in: "0", want: 20},
		{in: " 4 ", want: 4},
		{in: "1", want: 1},
		{in: "20", want: 20},
		{in: "30", want: 20},
		{in: "-4", want: 1},
		{in: "19", want: 19},
	} {
		got, err := parseSpeakerCap(tc.in)
		if err != nil || got != tc.want || got != clampSpeakerCap(got) {
			t.Fatalf("cap %q = %d err=%v", tc.in, got, err)
		}
	}
	if _, err := parseSpeakerCap("1.5"); err == nil || !strings.Contains(err.Error(), "1 to 20") {
		t.Fatal(err)
	}
	if clampSpeakerCap(0) != diarize.MaxSpeakers || diarize.MaxSpeakers != 20 {
		t.Fatalf("default cap %d", diarize.MaxSpeakers)
	}
}

func TestSpeakerLabelFragmentPostsLabelsWithoutTurns(t *testing.T) {
	view := templates.AudioAnalysisView{
		VideoID: "video-1", CanEdit: true, CanManageSpeakerVisibility: true,
		SpeakerLabels: []string{"speaker_3", "speaker_4"}, SelectedSpeaker: "speaker_3", Page: 2, IdentitySpeaker: "speaker_4",
		VisibilitySourceFingerprint: "source", VisibilityTurnHash: "turns",
		Identities: map[string]components.SpeakerBadge{
			"speaker_3": {Speaker: "speaker_3", DisplayName: "Devan Costa"},
		},
		SpeakerTurns: []templates.AudioSpeakerTurn{{Start: 1, End: 2, Speaker: "speaker_3", Text: "unique-turn-text"}},
	}
	action := speakerLabelAction{
		From: "speaker_3", Into: "speaker_4", MaxSpeakers: "8",
		Preview: "Merge speaker_3 into speaker_4. speaker_4 stays. The speaker_3 name is cleared. Turns stay.",
	}
	var buf bytes.Buffer
	if err := audioSpeakerLabelsFragment(view, action).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		`id="audio-speaker-labels"`,
		"Merge into…",
		"Run speakers again",
		"Match voices",
		"Rename",
		"Hide",
		"Filter turns",
		`id="audio-speaker-merge"`,
		`id="audio-speaker-rediarize"`,
		`id="audio-speaker-merge-confirm"`,
		`id="audio-speaker-merge-preview"`,
		`name="confirm" value="1"`,
		`name="from" value="speaker_3"`,
		`name="into" value="speaker_4"`,
		`/api/videos/video-1/speakers/merge`,
		`/api/videos/video-1/speakers/rediarize`,
		`filterSignals:{include:/^$/}`,
		`contentType:&#39;form&#39;`,
		`selector:&#39;#audio-speaker-merge&#39;`,
		`selector:&#39;#audio-speaker-rediarize&#39;`,
		`selector:&#39;#audio-speaker-merge-confirm&#39;`,
		`min="1"`,
		`max="20"`,
		`value="8"`,
		"Devan Costa",
		action.Preview,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("fragment missing %q", want)
		}
	}
	for _, banned := range []string{"window.confirm", "unique-turn-text", "Speaker turn pages"} {
		if strings.Contains(html, banned) {
			t.Errorf("fragment included %q", banned)
		}
	}
}

func TestAudioSpeakerLabelTemplatePostsBesideMatchVoices(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "..", "templates", "audio_analysis.templ"))
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	for _, want := range []string{
		`id="audio-speaker-labels"`,
		"Merge into…",
		"Run speakers again",
		"Match voices",
		`id="audio-speaker-merge"`,
		`id="audio-speaker-rediarize"`,
		"/speakers/merge",
		"/speakers/rediarize",
		`name="from"`,
		`name="into"`,
		`name="max_speakers"`,
		`min="1"`,
		`max="20"`,
		`filterSignals:{include:/^$/}`,
		`contentType:'form'`,
		`selector:'#audio-speaker-merge'`,
		`selector:'#audio-speaker-rediarize'`,
		"Rename",
		"Hide",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("template missing %q", want)
		}
	}
	if strings.Contains(html, "window.confirm") {
		t.Fatal("template asks the browser to confirm")
	}
	merge := strings.Index(html, "Merge into…")
	match := strings.Index(html, ">Match voices</button>")
	again := strings.Index(html, "Run speakers again")
	if match < 0 || merge < match || again < merge {
		t.Fatalf("controls are not beside Match voices: match=%d merge=%d again=%d", match, merge, again)
	}
}

func testSpeakerUUID(t *testing.T, raw string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(raw); err != nil {
		t.Fatal(err)
	}
	return id
}
