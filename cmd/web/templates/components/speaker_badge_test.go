package components

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestSpeakerBadgesShowDisplayNameAloneAndKeepOptionalIdentityLinks(t *testing.T) {
	var out bytes.Buffer
	if err := SpeakerBadges([]SpeakerBadge{{Speaker: "SPEAKER_00", DisplayName: "Host", CreatorURL: "/creators/1", WikiURL: "/wiki/people/host"}}).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"Host", `href="/creators/1"`, `href="/wiki/people/host"`} {
		if !strings.Contains(html, want) {
			t.Errorf("speaker identity badge missing %q", want)
		}
	}
	if strings.Contains(html, "SPEAKER_00") {
		t.Fatalf("named speaker badge exposed the raw diarization key: %s", html)
	}
}

func TestSpeakerBadgeUnlinkRendersOnlyWhenActionIsSet(t *testing.T) {
	var plain bytes.Buffer
	if err := SpeakerBadges([]SpeakerBadge{{Speaker: "speaker_2", DisplayName: "Sam"}}).Render(context.Background(), &plain); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain.String(), "Unlink") {
		t.Fatalf("read-only chip rendered Unlink: %s", plain.String())
	}
	var linked bytes.Buffer
	action := `@post('/api/videos/video-3/speaker-identities/unlink?render=1', {payload: {speaker_label: "speaker_2"}})`
	if err := SpeakerBadges([]SpeakerBadge{{Speaker: "speaker_2", DisplayName: "Sam", UnlinkAction: action}}).Render(context.Background(), &linked); err != nil {
		t.Fatal(err)
	}
	html := linked.String()
	for _, want := range []string{`aria-label="Unlink Sam"`, "speaker-identities/unlink", "speaker_label", ">Unlink</button>"} {
		if !strings.Contains(html, want) {
			t.Fatalf("linked chip missing %q: %s", want, html)
		}
	}
}

func TestGroupSpeakerBadgesKeepsUnlinkAction(t *testing.T) {
	got := GroupSpeakerBadges([]SpeakerBadge{
		{Speaker: "speaker_2", DisplayName: "Sam", PersonID: "p", WikiURL: "/wiki/sam"},
		{Speaker: "speaker_2", DisplayName: "Sam", PersonID: "p", UnlinkAction: "unlink-sam"},
	})
	if len(got) != 1 || got[0].UnlinkAction != "unlink-sam" || got[0].WikiURL != "/wiki/sam" {
		t.Fatalf("%+v", got)
	}
}

func TestSpeakerBadgesFallbackToRawLabelForBlankDisplayName(t *testing.T) {
	for _, displayName := range []string{"", " \t\n "} {
		var out bytes.Buffer
		if err := SpeakerBadges([]SpeakerBadge{{Speaker: "SPEAKER_02", DisplayName: displayName}}).Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "SPEAKER_02") {
			t.Errorf("blank display name %q did not fall back to the raw label: %s", displayName, out.String())
		}
	}
}

func TestTranscriptCueShowsPrimaryNotTheOtherSpeakerAlone(t *testing.T) {
	var out bytes.Buffer
	cue := TranscriptCue{
		Start: 0, End: 3, Text: "line",
		PrimarySpeaker: "A", AlsoSpeaking: []string{"B"},
		Speakers: []SpeakerBadge{
			{Speaker: "A", DisplayName: "Avery"},
			{Speaker: "B", DisplayName: "Morgan"},
		},
	}
	if err := TranscriptCueRow(cue).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, "Avery") || !strings.Contains(html, `aria-label="Primary speaker"`) {
		t.Fatalf("primary name missing: %s", html)
	}
	if !strings.Contains(html, `aria-label="Also speaking"`) || !strings.Contains(html, "+ Morgan") {
		t.Fatalf("also speaking missing: %s", html)
	}
	primary := html
	if i := strings.Index(html, `aria-label="Also speaking"`); i >= 0 {
		primary = html[:i]
	}
	if strings.Contains(primary, "Morgan") {
		t.Fatalf("second speaker rendered as the primary: %s", html)
	}
}

func TestTranscriptCueCanRenderMappedSpeaker(t *testing.T) {
	var out bytes.Buffer
	cue := TranscriptCue{Start: 2, End: 3, Text: "Hello", Speakers: []SpeakerBadge{{Speaker: "SPEAKER_01", DisplayName: "Guest"}}}
	if err := TranscriptCueRow(cue).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, "Guest") || strings.Contains(html, "SPEAKER_01") {
		t.Fatalf("mapped speaker was not attached to the transcript cue: %s", html)
	}
	if !strings.Contains(html, "border-left:4px solid #") {
		t.Fatalf("transcript row has no speaker color: %s", html)
	}
}

func TestSpeakerBadgesSamePersonIDCollapseToOne(t *testing.T) {
	got := GroupSpeakerBadges([]SpeakerBadge{
		{Speaker: "speaker_3", DisplayName: "Devan Costa", PersonID: "person-1"},
		{Speaker: "speaker_4", DisplayName: "Devan C.", PersonID: "person-1", WikiURL: "/wiki/creator/devan-costa"},
	})
	if len(got) != 1 {
		t.Fatalf("same person stayed split: %+v", got)
	}
	if got[0].PersonID != "person-1" || got[0].WikiURL != "/wiki/creator/devan-costa" || strings.TrimSpace(got[0].DisplayName) == "" {
		t.Fatalf("kept chip %+v", got[0])
	}
}

func TestSpeakerChipDifferentPeopleStayTwo(t *testing.T) {
	got := GroupSpeakerBadges([]SpeakerBadge{
		{Speaker: "speaker_3", DisplayName: "Devan Costa", PersonID: "person-1"},
		{Speaker: "speaker_4", DisplayName: "Devan Costa", PersonID: "person-2", WikiURL: "/wiki/creator/other"},
	})
	if len(got) != 2 {
		t.Fatalf("different people collapsed: %+v", got)
	}
	if got[0].PersonID == got[1].PersonID {
		t.Fatalf("person ids merged: %+v", got)
	}
}

func TestSpeakerBadgesDevanCostaWikiIsOneChip(t *testing.T) {
	var out bytes.Buffer
	cue := TranscriptCue{
		Start: 1, End: 2, Text: "hello",
		Speakers: []SpeakerBadge{
			{Speaker: "speaker_3", DisplayName: "Devan Costa"},
			{Speaker: "speaker_4", DisplayName: "Devan Costa", WikiURL: "/wiki/creator/devan-costa"},
		},
	}
	if err := TranscriptCueRow(cue).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if strings.Count(html, "Devan Costa") != 1 {
		t.Fatalf("name shown more than once: %s", html)
	}
	if !strings.Contains(html, `href="/wiki/creator/devan-costa"`) || strings.Count(html, ">Wiki</a>") != 1 {
		t.Fatalf("wiki chip missing: %s", html)
	}
	if strings.Count(html, "px-1.5 py-0.5") != 1 {
		t.Fatalf("expected one chip: %s", html)
	}
}

func TestGroupSpeakerBadgesKeepsSiblingColor(t *testing.T) {
	got := GroupSpeakerBadges([]SpeakerBadge{
		{Speaker: "speaker_0", DisplayName: "Avery", PersonID: "p1", WikiURL: "/wiki/creator/avery", Color: ""},
		{Speaker: "speaker_1", DisplayName: "Avery", PersonID: "p1", Color: "#aabbcc"},
	})
	if len(got) != 1 || got[0].Color != "#aabbcc" || got[0].WikiURL != "/wiki/creator/avery" {
		t.Fatalf("%+v", got)
	}
}

func TestSpeakerBadgesPaintStoredPersonColor(t *testing.T) {
	var buf bytes.Buffer
	if err := SpeakerBadges([]SpeakerBadge{{DisplayName: "Avery", Speaker: "speaker_0", Color: "#aabbcc"}}).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{"color:#aabbcc", "background:#aabbcc", "border-left:4px solid #aabbcc"} {
		if !strings.Contains(html, want) {
			t.Errorf("stored color missing %q: %s", want, html)
		}
	}
	var unsafe bytes.Buffer
	if err := SpeakerBadges([]SpeakerBadge{{DisplayName: "Avery", Speaker: "speaker_0", Color: "not-a-color"}}).Render(context.Background(), &unsafe); err != nil {
		t.Fatal(err)
	}
	unsafeHTML := unsafe.String()
	for _, banned := range []string{"color:#aabbcc", "background:#aabbcc", "border-left:4px solid #aabbcc"} {
		if strings.Contains(unsafeHTML, banned) {
			t.Errorf("unsafe color painted %q: %s", banned, unsafeHTML)
		}
	}
}

func TestSpeakerBadgeAlsoSpeakingSamePersonOmitted(t *testing.T) {
	cue := TranscriptCue{
		Start: 1, End: 2, Text: "hello",
		PrimarySpeaker: "speaker_3",
		AlsoSpeaking:   []string{"speaker_4", "speaker_5"},
		Speakers: []SpeakerBadge{
			{Speaker: "speaker_3", DisplayName: "Devan Costa", PersonID: "person-1"},
			{Speaker: "speaker_4", DisplayName: "Devan Costa", PersonID: "person-1", WikiURL: "/wiki/creator/devan-costa"},
			{Speaker: "speaker_5", DisplayName: "Morgan", PersonID: "person-2"},
		},
	}
	if label := TranscriptAlsoSpeakingLabel(cue); label != "+ Morgan" {
		t.Fatalf("also speaking %q", label)
	}
	badge, ok := transcriptPrimaryBadge(cue)
	if !ok || badge.WikiURL != "/wiki/creator/devan-costa" || badge.PersonID != "person-1" {
		t.Fatalf("primary chip %+v ok=%v", badge, ok)
	}
	var out bytes.Buffer
	if err := TranscriptCueRow(cue).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if strings.Count(html, "Devan Costa") != 1 || !strings.Contains(html, ">Wiki</a>") || !strings.Contains(html, "+ Morgan") {
		t.Fatalf("cue chips: %s", html)
	}
}

func TestTranscriptListHidesMappedNamesWhenAttributionIsStale(t *testing.T) {
	var out bytes.Buffer
	cues := []TranscriptCue{{Start: 2, End: 3, Text: "Hello", Speakers: []SpeakerBadge{{Speaker: "SPEAKER_01", DisplayName: "Guest"}}}}
	if err := TranscriptList(cues, "stale").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Guest") || strings.Contains(out.String(), "SPEAKER_01") {
		t.Fatalf("stale speaker identity appeared in transcript: %s", out.String())
	}
	if !strings.Contains(out.String(), "Speaker attribution is stale; linked identities are hidden.") {
		t.Fatalf("stale attribution notice was omitted: %s", out.String())
	}
}
