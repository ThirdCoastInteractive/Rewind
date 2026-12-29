package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/search"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestPlanEndClampsWithinOneSecond(t *testing.T) {
	dur := int32(100)
	end, err := clampPlanSegmentEnd(10, 100, &dur)
	if err != nil || end != 100 {
		t.Fatalf("equal duration end=%v err=%v", end, err)
	}
	end, err = clampPlanSegmentEnd(10, 100.5, &dur)
	if err != nil || end != 100 {
		t.Fatalf("half second past end=%v err=%v", end, err)
	}
	end, err = clampPlanSegmentEnd(10, 101, &dur)
	if err != nil || end != 100 {
		t.Fatalf("one second past end=%v err=%v", end, err)
	}
	if _, err = clampPlanSegmentEnd(10, 101.2, &dur); err == nil {
		t.Fatal("more than one second past should fail")
	}
	if _, err = clampPlanSegmentEnd(-0.1, 5, &dur); err == nil {
		t.Fatal("negative start should fail")
	}
	if _, err = clampPlanSegmentEnd(100, 100.4, &dur); err == nil {
		t.Fatal("clamp must not leave end <= start")
	}
	if _, err = clampPlanSegmentEnd(1, 1, nil); err == nil {
		t.Fatal("zero length should fail")
	}
	end, err = clampPlanSegmentEnd(1, 80, nil)
	if err != nil || end != 80 {
		t.Fatalf("unknown duration end=%v err=%v", end, err)
	}
}

func TestPhraseMatchIsSubstringNotTokens(t *testing.T) {
	text := "I love call of duty"
	if !cueTextHasPhrase(text, "Call Of Duty") {
		t.Fatal("phrase match is case-insensitive")
	}
	if cueTextHasPhrase(text, "call duty") {
		t.Fatal("phrase match must not accept words out of order")
	}
	if !search.Compile("call duty").Match(text) {
		t.Fatal("premise: token search matches the same words out of order")
	}
	if !cueTextHasPhrase("well, I think so", "well, I") {
		t.Fatal("punctuation stays part of the substring")
	}
	if cueTextHasPhrase(text, "   ") {
		t.Fatal("empty phrase does not match")
	}
	if !cueMatchesPhrase("Adam Sellers in the hot tub", nil, [][]string{{"adam", "callen"}, {"hot tub"}}) {
		t.Fatal("phrase groups are ALL of ANY substrings")
	}
	if cueMatchesPhrase("Adam Sellers left", nil, [][]string{{"adam"}, {"hot tub"}}) {
		t.Fatal("missing phrase group must fail")
	}
}

func TestPhraseSpeakerKeepsLabelOrName(t *testing.T) {
	cueMatchesSpeaker := func(c captions.Cue, state speakeridentity.State, want string) bool {
		_, keep := speakerSearchCues([]captions.Cue{c}, state, want)
		return len(keep) == 1 && keep[0]
	}
	state := speakeridentity.State{
		Turns: []analysistimeline.Turn{
			{Start: 0, End: 10, Speaker: "speaker_0"},
			{Start: 10, End: 20, Speaker: "speaker_1"},
		},
		Identities: map[string]speakeridentity.Identity{
			"speaker_0": {Speaker: "speaker_0", DisplayName: "Avery"},
			"speaker_1": {Speaker: "speaker_1", CreatorName: "Ben"},
		},
	}
	inside := captions.Cue{Start: 2, End: 4, Text: "hello"}
	if !cueMatchesSpeaker(inside, state, "") {
		t.Fatal("empty speaker is not a filter")
	}
	if !cueMatchesSpeaker(inside, state, "speaker_0") {
		t.Fatal("single speaker should match")
	}
	if !cueMatchesSpeaker(inside, state, "avery") {
		t.Fatal("stored display name should match")
	}
	if cueMatchesSpeaker(inside, state, "Ben") {
		t.Fatal("a different turn's person should not match")
	}
	ben := captions.Cue{Start: 12, End: 14, Text: "later"}
	if !cueMatchesSpeaker(ben, state, "ben") {
		t.Fatal("stored person name should match case-insensitively")
	}
	outside := captions.Cue{Start: 22, End: 24, Text: "after"}
	if cueMatchesSpeaker(outside, state, "Avery") {
		t.Fatal("cue outside every turn should not match")
	}
}

func TestChannelResolveNameHandleAndUploader(t *testing.T) {
	name, handle := channelResolveView("kick", "Kino Casino", "kinocasinogaming", "https://kick.com/kinocasinogaming")
	if name != "Kino Casino" || handle != "@kinocasinogaming" {
		t.Fatalf("kick presentation name=%q handle=%q", name, handle)
	}
	_, bare := channelResolveView("kick", "Kino Casino", "kinocasinogaming", "")
	if bare != "@kinocasinogaming" {
		t.Fatalf("kick identity key handle=%q", bare)
	}

	kick := resolveChannel{ID: "kick-1", Platform: "kick", Name: name, Handle: handle, Uploader: "Kino Casino"}
	got := pickChannel("kinocasinogaming", []resolveChannel{kick}, nil)
	if got.Winner == nil || got.Winner.ID != "kick-1" || len(got.Matches) != 0 {
		t.Fatalf("kick handle should win alone: %+v %+v", got.Winner, got.Matches)
	}

	byName := pickChannel("Kino", []resolveChannel{
		{ID: "name", Name: "Kino", Handle: "@other", Uploader: "Kino", Platform: "youtube"},
		{ID: "handle", Name: "Other", Handle: "@kino", Platform: "kick"},
	}, nil)
	if byName.Winner == nil || byName.Winner.ID != "name" {
		t.Fatalf("exact name wins over handle: %+v", byName.Winner)
	}

	ambiguous := pickChannel("@Shared", []resolveChannel{
		{ID: "b", Name: "Bee", Handle: "@shared", Platform: "kick"},
		{ID: "a", Name: "Aye", Handle: "@Shared", Platform: "youtube"},
	}, nil)
	if ambiguous.Winner != nil || len(ambiguous.Matches) != 2 || ambiguous.Matches[0].ID != "a" {
		t.Fatalf("several exact handles: %+v %+v", ambiguous.Winner, ambiguous.Matches)
	}

	ci := pickChannel("kinocasinogaming", []resolveChannel{
		{ID: "1", Name: "Kino Casino", Handle: "@other", Uploader: "Kino Casino", Platform: "kick"},
	}, []uploaderHit{{
		ChannelID: "1", Uploader: "KinoCasinoGaming", Name: "Kino Casino", Handle: "@other", Platform: "kick",
	}})
	if ci.Winner == nil || ci.Winner.ID != "1" {
		t.Fatalf("case-insensitive uploader: %+v", ci.Winner)
	}

	many := pickChannel("same", nil, []uploaderHit{
		{ChannelID: "2", Uploader: "Same", Name: "Two", Platform: "kick"},
		{ChannelID: "1", Uploader: "same", Name: "One", Platform: "youtube"},
	})
	if many.Winner != nil || len(many.Matches) != 2 {
		t.Fatalf("several uploader channels: %+v", many.Matches)
	}

	bareUpload := pickChannel("Solo", nil, []uploaderHit{{Uploader: "solo"}})
	if bareUpload.Winner == nil || bareUpload.Winner.ID != "" || !bareUpload.Winner.UploaderCI {
		t.Fatalf("bare uploader: %+v", bareUpload.Winner)
	}
}

func TestChannelResolveFuzzyClosest(t *testing.T) {
	closest := pickChannel("casino", []resolveChannel{
		{ID: "1", Name: "Kino Casino", Uploader: "Kino Casino", Platform: "kick"},
		{ID: "2", Name: "Other Show", Uploader: "Other Show", Platform: "youtube"},
	}, nil)
	if closest.Winner == nil || closest.Winner.ID != "1" {
		t.Fatalf("closest ILIKE name: %+v", closest.Winner)
	}

	tied := pickChannel("alpha", []resolveChannel{
		{ID: "b", Name: "Alpha Night", Platform: "kick"},
		{ID: "a", Name: "Alpha Night", Platform: "youtube"},
	}, nil)
	if tied.Winner != nil || len(tied.Matches) != 2 {
		t.Fatalf("tied closest names: %+v %+v", tied.Winner, tied.Matches)
	}

	none := pickChannel("qqqqqqqq", []resolveChannel{{ID: "1", Name: "zzzzzzzz", Uploader: "zzzzzzzz"}}, nil)
	if none.Winner != nil || len(none.Matches) != 0 {
		t.Fatalf("no channel: %+v %+v", none.Winner, none.Matches)
	}
}

func TestTranscriptWordsKeepSpeakerAndTimes(t *testing.T) {
	spoken := []speakerTranscriptCue{
		{Start: 1, End: 2, Text: "hello there", SpeakerID: "speaker_0", Person: "Avery"},
		{Start: 3, End: 4, Text: "no words", SpeakerID: "speaker_1", Person: ""},
	}
	src := []transcriptCueIn{
		{Start: 0, End: 0.5, Text: "dropped", Words: []transcriptWord{{Text: "dropped", Start: 0, End: 0.5}}},
		{Start: 1, End: 2, Text: "hello there", Words: []transcriptWord{{Text: "hello", Start: 1, End: 1.4}, {Text: "there", Start: 1.4, End: 2}}},
		{Start: 3, End: 4, Text: "no words"},
	}
	out := transcriptCuesForResponse(spoken, src)
	if len(out) != 2 {
		t.Fatalf("cues %d", len(out))
	}
	if out[0].SpeakerID != "speaker_0" || out[0].Person != "Avery" || len(out[0].Words) != 2 || out[0].Words[0].Text != "hello" || out[0].Words[1].End != 2 {
		t.Fatalf("first cue %+v", out[0])
	}
	raw, err := json.Marshal(out[1])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"words"`) || !strings.Contains(string(raw), `"speaker_id"`) || !strings.Contains(string(raw), `"person"`) {
		t.Fatalf("wordless cue json %s", raw)
	}
	var decoded []transcriptCueIn
	if err = json.Unmarshal([]byte(`[{"start":1,"end":2,"text":"hi","words":[{"text":"hi","start":1,"end":2}]}]`), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 1 || len(decoded[0].Words) != 1 || decoded[0].Words[0].Start != 1 {
		t.Fatalf("unmarshal %+v", decoded)
	}
}

func TestSearchDateFormatAndInclusiveRange(t *testing.T) {
	stored := pgtype.Date{Time: time.Date(2024, 3, 5, 15, 0, 0, 0, time.FixedZone("X", 3600)), Valid: true}
	if formatUploadDate(stored) != "2024-03-05" {
		t.Fatalf("format %v", formatUploadDate(stored))
	}
	if formatUploadDate(pgtype.Date{}) != nil {
		t.Fatal("missing upload date should be null")
	}
	from, to, err := parseUploadDateBounds("", "")
	if err != nil || from.Valid || to.Valid || publishedDateType(from, to) != nil {
		t.Fatalf("empty bounds from=%v to=%v type=%v err=%v", from, to, publishedDateType(from, to), err)
	}
	from, to, err = parseUploadDateBounds("2024-03-05", "2024-03-05")
	if err != nil || publishedDateType(from, to) == nil || *publishedDateType(from, to) != "published" {
		t.Fatalf("bounds err=%v type=%v", err, publishedDateType(from, to))
	}
	if !uploadDateAllowed(stored, from, to) {
		t.Fatal("same day is inclusive")
	}
	before := pgtype.Date{Time: time.Date(2024, 3, 4, 0, 0, 0, 0, time.UTC), Valid: true}
	after := pgtype.Date{Time: time.Date(2024, 3, 6, 0, 0, 0, 0, time.UTC), Valid: true}
	if uploadDateAllowed(before, from, to) || uploadDateAllowed(after, from, to) {
		t.Fatal("range should exclude neighboring days")
	}
	if uploadDateAllowed(pgtype.Date{}, from, to) {
		t.Fatal("missing upload date is outside a set range")
	}
	if !uploadDateAllowed(pgtype.Date{}, pgtype.Date{}, pgtype.Date{}) {
		t.Fatal("missing upload date stays when no range is set")
	}
	if _, _, err = parseUploadDateBounds("20240102", ""); err == nil || !strings.Contains(err.Error(), "date_from") {
		t.Fatalf("bad date_from: %v", err)
	}
	if _, _, err = parseUploadDateBounds("2024-01-02", "March 2"); err == nil || !strings.Contains(err.Error(), "date_to") {
		t.Fatalf("bad date_to: %v", err)
	}
}
