package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	htmlnode "golang.org/x/net/html"

	"thirdcoast.systems/rewind/cmd/web/templates/components"
)

func renderAudioAnalysis(t *testing.T, view AudioAnalysisView) string {
	t.Helper()
	var out bytes.Buffer
	if err := WatchAudioAnalysis(view).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestAudioIdentityEditorAndMappedBadges(t *testing.T) {
	html := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-3", SpeakerStatus: "succeeded", SpeakerCount: 1, TurnCount: 1,
		SpeakerLabels: []string{"SPEAKER_00"}, IdentitySpeaker: "SPEAKER_00", IdentityDisplayName: "Host",
		IdentityPersonID: "person-1", IdentityCreatorID: "person-1", IdentityWikiTree: "people", IdentityWikiSlug: "host",
		IdentityWikiSelection: audioIdentityWikiSelection("people", "host"), CanEdit: true,
		SourceFingerprint: "fingerprint", TurnHash: "turn-hash",
		PersonOptions:  []AudioPersonOption{{ID: "person-1", Name: "Host account"}},
		CreatorOptions: []AudioCreatorOption{{ID: "person-1", Name: "Host account"}},
		WikiOptions:    []AudioWikiOption{{Tree: "people", Slug: "host", Title: "Host"}},
		Identities:     map[string]components.SpeakerBadge{"SPEAKER_00": {Speaker: "SPEAKER_00", DisplayName: "Host", CreatorURL: "/creators/creator-1", WikiURL: "/wiki/people/host"}},
		SpeakerTurns:   []AudioSpeakerTurn{{Start: 3, End: 4, Speaker: "SPEAKER_00", Identity: components.SpeakerBadge{Speaker: "SPEAKER_00", DisplayName: "Host", CreatorURL: "/creators/creator-1", WikiURL: "/wiki/people/host"}}},
	})
	for _, want := range []string{"Host account", "Host", "More identity options", `data-signals__ifmissing="{audioSection: 'speakers', identityEditorOpen: false, identityDetailsOpen: false}"`, "data-show=\"$identityEditorOpen\"", "Rename", "Save", "Discard", `href="/creators/creator-1"`, `href="/wiki/people/host"`, "person_id: $identityPersonID", "person_color: $identityPersonColor", "turn_hash: $identityTurnHash", "source_fingerprint: $identitySourceFingerprint", "speaker-identities/unlink", `aria-label="Unlink Host"`} {
		if !strings.Contains(html, want) {
			t.Errorf("identity UI missing %q", want)
		}
	}
	doc, err := htmlnode.Parse(strings.NewReader(html))
	if err != nil {
		t.Fatal(err)
	}
	var unlinkAction string
	var walk func(*htmlnode.Node)
	walk = func(node *htmlnode.Node) {
		if node.Type == htmlnode.ElementNode && node.Data == "button" && htmlNodeAttr(node, "aria-label") == "Unlink Host" {
			unlinkAction = htmlNodeAttr(node, "data-on:click")
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	if !strings.Contains(unlinkAction, "/api/videos/video-3/speaker-identities/unlink") || !strings.Contains(unlinkAction, `speaker_label: "SPEAKER_00"`) {
		t.Fatalf("unlink action = %q", unlinkAction)
	}
}

func TestAudioSpeakerVisibilityControlsRespectPermissions(t *testing.T) {
	view := AudioAnalysisView{
		VideoID: "video-visibility", SpeakerStatus: "succeeded", SpeakerCount: 1, TurnCount: 1,
		SpeakerLabels: []string{"speaker_1"}, HiddenSpeakers: []string{"speaker_3"},
		CanManageSpeakerVisibility: true, VisibilitySourceFingerprint: "source-fingerprint",
		VisibilityTurnHash: "turn-hash",
	}
	html := renderAudioAnalysis(t, view)
	for _, want := range []string{
		`aria-label="Hide speaker_1 from summary and timeline"`, "Show hidden (1)", ">Restore</button>",
		"speaker-visibility?render=1", "source-fingerprint", "turn-hash", "$speakerVisibilitySaving",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("visibility UI missing %q", want)
		}
	}

	view.CanManageSpeakerVisibility = false
	readOnlyHTML := renderAudioAnalysis(t, view)
	for _, forbidden := range []string{"Hide speaker_1 from summary and timeline", "Show hidden (1)", ">Restore</button>"} {
		if strings.Contains(readOnlyHTML, forbidden) {
			t.Errorf("read-only visibility UI contains %q", forbidden)
		}
	}
}

func TestAudioSpeakerChipUnlinkOnlyWhenLinked(t *testing.T) {
	plain := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-3", SpeakerStatus: "succeeded", SpeakerCount: 1, TurnCount: 1,
		SpeakerLabels: []string{"SPEAKER_02"}, CanEdit: true,
		Identities: map[string]components.SpeakerBadge{"SPEAKER_02": {Speaker: "SPEAKER_02", DisplayName: "SPEAKER_02"}},
	})
	if strings.Contains(plain, "speaker-identities/unlink") || strings.Contains(plain, "Unlink") {
		t.Fatalf("unassigned chip rendered Unlink: %s", plain)
	}
}

func TestAudioIdentityNamesKeepRawKeysForSelectionAndActions(t *testing.T) {
	const speakerKey = "SPEAKER_00"
	html := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-speaker-name", SpeakerStatus: "succeeded", SpeakerCount: 1, TurnCount: 1,
		SpeakerLabels: []string{speakerKey}, SelectedSpeaker: speakerKey, IdentitySpeaker: speakerKey,
		IdentityDisplayName: "  Host  ", CanEdit: true,
		Identities: map[string]components.SpeakerBadge{speakerKey: {Speaker: speakerKey, DisplayName: "  Host  "}},
	})

	for _, want := range []string{`aria-label="Rename Host"`, `>Rename Host</p>`, `placeholder="Host"`} {
		if !strings.Contains(html, want) {
			t.Errorf("speaker name UI missing %q", want)
		}
	}
	if strings.Contains(html, "Rename SPEAKER_00") || strings.Contains(html, `placeholder="SPEAKER_00"`) {
		t.Fatalf("mapped speaker name was not used in identity controls: %s", html)
	}

	doc, err := htmlnode.Parse(strings.NewReader(html))
	if err != nil {
		t.Fatal(err)
	}
	var optionValue, renameAction, signals string
	var walk func(*htmlnode.Node)
	walk = func(node *htmlnode.Node) {
		if node.Type == htmlnode.ElementNode {
			switch node.Data {
			case "option":
				if htmlNodeText(node) == "Host" {
					optionValue = htmlNodeAttr(node, "value")
				}
			case "button":
				if htmlNodeAttr(node, "aria-label") == "Rename Host" {
					renameAction = htmlNodeAttr(node, "data-on:click")
				}
			case "div":
				if htmlNodeAttr(node, "id") == "video-audio-analysis" {
					signals = htmlNodeAttr(node, "data-signals")
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	if optionValue != speakerKey {
		t.Errorf("filter option value = %q, want raw speaker key %q", optionValue, speakerKey)
	}
	if !strings.Contains(renameAction, "if (!$identityDirty)") || !strings.Contains(renameAction, `$identitySpeaker = "`+speakerKey+`"`) {
		t.Errorf("rename action did not preserve raw speaker key: %q", renameAction)
	}
	if !strings.Contains(signals, `"identitySpeaker":"`+speakerKey+`"`) {
		t.Errorf("identity signal did not preserve raw speaker key: %q", signals)
	}
}

func htmlNodeText(node *htmlnode.Node) string {
	var text strings.Builder
	var walk func(*htmlnode.Node)
	walk = func(current *htmlnode.Node) {
		if current.Type == htmlnode.TextNode {
			text.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return strings.TrimSpace(text.String())
}

func TestAudioSpeakerLabelUsesRawKeyWhenIdentityNameIsBlank(t *testing.T) {
	view := AudioAnalysisView{Identities: map[string]components.SpeakerBadge{
		"SPEAKER_00": {Speaker: "SPEAKER_00", DisplayName: " \t "},
	}}
	if got := view.speakerLabel("SPEAKER_00"); got != "SPEAKER_00" {
		t.Fatalf("blank mapped display name resolved to %q, want raw speaker key", got)
	}
}

func TestVoiceReferenceControlsAreOptInAndRespectIdentityDraft(t *testing.T) {
	html := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-voice", SpeakerStatus: "succeeded", SpeakerCount: 1, TurnCount: 1,
		SpeakerLabels: []string{"SPEAKER_00"}, IdentitySpeaker: "SPEAKER_00", IdentityPersonID: "person-1", IdentityCreatorID: "person-1",
		CanEdit: true, CanEnrollVoiceProfile: true, SourceFingerprint: "source", TurnHash: "turns",
		VoiceProfiles: map[string]AudioVoiceProfile{},
	})
	for _, want := range []string{"More identity options", "Do not enroll", "Public figure", "Has consented", "Use as voice reference", "$voiceEligibility === ''", "$voiceEligibilityDirty = true", "at least 12 seconds of clean speech", "Match voices", `role="alert" data-show="$voiceProfileError != ''" data-text="$voiceProfileError"`} {
		if !strings.Contains(html, want) {
			t.Errorf("voice reference UI missing %q", want)
		}
	}
	if strings.Contains(html, "data-on:change=\"$identityDirty = true\""+" data-bind=\"voiceEligibility\"") {
		t.Fatal("changing voice eligibility incorrectly marks the saved identity draft dirty")
	}
	if !strings.Contains(audioIdentityOpen("video-voice", "SPEAKER_00"), "if (!$identityDirty)") {
		t.Fatal("opening another speaker can discard an unsaved identity draft")
	}
}

func TestVoiceMatchBadgeDescribesCosineAsSimilarity(t *testing.T) {
	badge := components.SpeakerBadge{Speaker: "SPEAKER_01", DisplayName: "Host", IsVoiceMatch: true, MatchScore: 0.87}
	html := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-match", SpeakerStatus: "succeeded", SpeakerCount: 1, TurnCount: 1,
		SpeakerLabels: []string{"SPEAKER_01"}, SpeakerTurns: []AudioSpeakerTurn{{Start: 1, End: 3, Speaker: "SPEAKER_01", Identity: badge}},
		Identities: map[string]components.SpeakerBadge{"SPEAKER_01": badge},
	})
	for _, want := range []string{"Voice match · cosine 0.87", "Cosine similarity 0.87", "not a probability"} {
		if !strings.Contains(html, want) {
			t.Errorf("voice match badge missing %q", want)
		}
	}
}

func TestAudioSectionSignalIsPersistentAndSeparateFromServerSignals(t *testing.T) {
	html := renderAudioAnalysis(t, AudioAnalysisView{VideoID: "video-tabs", SpeakerStatus: "missing", AudioStatus: "missing"})
	for _, want := range []string{"$audioSection = 'speakers'", "$audioSection = 'events'", "data-show=\"$audioSection === 'speakers'\"", "data-show=\"$audioSection === 'events'\"", "Sound events (0)"} {
		if !strings.Contains(html, want) {
			t.Errorf("audio section controls missing %q", want)
		}
	}
	serverSignals := audioAnalysisSignals(AudioAnalysisView{VideoID: "video-tabs"})
	if strings.Contains(serverSignals, "audioSection") || strings.Contains(serverSignals, "identityEditorOpen") {
		t.Fatalf("persistent local section/editor state is mixed into resettable server signals: %s", serverSignals)
	}
	if !strings.Contains(serverSignals, "identityPersonColor") {
		t.Fatalf("server signals missing identityPersonColor: %s", serverSignals)
	}
	open := audioIdentityOpen("video-tabs", `SPEAKER_"00`)
	if !strings.Contains(open, "$identitySpeaker = \"SPEAKER_\\\"00\"") || !strings.Contains(open, "$audioSpeaker = \"SPEAKER_\\\"00\"") || !strings.Contains(open, "page=1") || !strings.Contains(open, "if (!$identityDirty)") {
		t.Fatalf("rename action is unsafe or does not filter to that speaker: %s", open)
	}
	if !strings.Contains(audioIdentitySave("video-tabs"), "person_color: $identityPersonColor") {
		t.Fatal("identity save payload missing person_color")
	}
}

func TestAudioIdentityPersonChangeLoadsWikiForSelectedPerson(t *testing.T) {
	got := audioIdentityPersonChange("video/person change")
	for _, want := range []string{"$identityDirty = true", "identityWikiSelection", "opt.dataset.wikiSlug", "dataset.wikiTree", "dataset.color", "speaker-identity-wiki-options", "$identityPersonColor = color", "person_id="} {
		if !strings.Contains(got, want) {
			t.Errorf("person change missing %q: %s", want, got)
		}
	}
}

func TestAudioAnalysisRefreshSkipsHiddenAndIdlePages(t *testing.T) {
	refresh := audioAnalysisRefresh("video-hidden")
	hidden := strings.Index(refresh, "!document.hidden")
	get := strings.Index(refresh, "@get(")
	if hidden < 0 || get < 0 || hidden > get {
		t.Fatalf("hidden document can still request a refresh: %s", refresh)
	}
	if !strings.Contains(refresh, "$videoPanelTab == 'audio'") || !strings.Contains(refresh, "$identityDirty") || !strings.Contains(refresh, "$voiceEligibilityDirty") {
		t.Fatalf("refresh is not limited to a visible audio tab with a clean draft: %s", refresh)
	}
	watch := audioVoiceMatch("video-hidden")
	watchHidden := strings.Index(watch, "document.hidden")
	watchGet := strings.Index(watch, "@get(")
	if watchHidden < 0 || watchGet < 0 || watchHidden > watchGet || !strings.Contains(watch, "20000") || !strings.Contains(watch, "/voice-match?render=1") {
		t.Fatalf("voice watch can request a refresh while hidden or faster than 20s: %s", watch)
	}
	idle := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-hidden", SpeakerStatus: "succeeded", AudioStatus: "succeeded", CanEdit: true,
		SpeakerLabels: []string{"SPEAKER_00"}, TurnCount: 1, IdentitySpeaker: "SPEAKER_00",
	})
	if strings.Contains(idle, "data-on-interval") || strings.Contains(idle, "data-audio-live") {
		t.Fatal("finished audio page kept polling")
	}
	if !strings.Contains(idle, `data-video-id="video-hidden"`) {
		t.Fatal("audio panel lost its video id")
	}
	for _, status := range []string{"missing", "stale", "failed", "invalid", "unverified", "succeeded"} {
		html := renderAudioAnalysis(t, AudioAnalysisView{VideoID: "video-idle", SpeakerStatus: status, AudioStatus: status})
		if strings.Contains(html, "data-on-interval") {
			t.Fatalf("status %s kept polling", status)
		}
	}
	live := renderAudioAnalysis(t, AudioAnalysisView{VideoID: "video-live", SpeakerStatus: "processing", AudioStatus: "queued"})
	if !strings.Contains(live, "data-on-interval__duration.20s") || strings.Contains(live, "duration.15s") || !strings.Contains(live, "!document.hidden") {
		t.Fatal("in-flight diarize page is not on a 20s visible-only refresh")
	}
	pending := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-voice", SpeakerStatus: "succeeded", AudioStatus: "succeeded",
		VoiceProfiles: map[string]AudioVoiceProfile{"SPEAKER_00": {PendingReferences: 1}},
	})
	if !strings.Contains(pending, "data-on-interval__duration.20s") || !strings.Contains(pending, `data-audio-live="1"`) {
		t.Fatal("pending voice reference did not keep a slow refresh")
	}
	if !audioAnalysisShouldPoll(AudioAnalysisView{MatchQueued: true, SpeakerStatus: "succeeded", AudioStatus: "succeeded"}) {
		t.Fatal("a queued voice match was treated as settled")
	}
	if audioAnalysisShouldPoll(AudioAnalysisView{SpeakerStatus: "paused", AudioStatus: "paused"}) {
		t.Fatal("a paused job kept the audio panel polling")
	}
}

func TestAudioIdentityDraftBlocksRefreshAndPaging(t *testing.T) {
	refresh := audioAnalysisRefresh("video-4")
	filter := audioAnalysisFilter("video-4")
	page := audioAnalysisPage("video-4", 2)
	switchSpeaker := audioIdentitySelect("video-4")
	for name, expression := range map[string]string{"refresh": refresh, "filter": filter, "page": page} {
		if !strings.Contains(expression, "$identityDirty") || !strings.Contains(expression, "$voiceEligibilityDirty") {
			t.Errorf("%s action can overwrite an unsaved identity draft: %s", name, expression)
		}
	}
	if !strings.Contains(switchSpeaker, "$identityDirty = false") || !strings.Contains(switchSpeaker, "$voiceEligibilityDirty = false") || !strings.Contains(switchSpeaker, "identity_switch=1") {
		t.Fatalf("discard/speaker switch does not reload saved identity explicitly: %s", switchSpeaker)
	}
	open := audioIdentityOpen("video-4", "SPEAKER_01")
	if !strings.Contains(open, "$voiceEligibilityDirty = false") {
		t.Fatalf("opening another speaker does not discard the transient eligibility selection: %s", open)
	}
	if !strings.Contains(renderAudioAnalysis(t, AudioAnalysisView{VideoID: "video-4", SpeakerStatus: "succeeded", TurnCount: 1, SpeakerLabels: []string{"SPEAKER_01"}, IdentitySpeaker: "SPEAKER_01", CanEdit: true}), "$voiceEligibilityDirty = false") {
		t.Fatal("closing the identity editor does not clear the transient eligibility selection")
	}
}

func TestVoiceEligibilityDraftDisablesFilterAndPagination(t *testing.T) {
	html := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-eligibility", SpeakerStatus: "succeeded", TurnCount: 1,
		SpeakerLabels: []string{"SPEAKER_00"}, IdentitySpeaker: "SPEAKER_00", CanEdit: true,
		Page: 1, PageCount: 2,
	})
	for _, want := range []string{
		`data-attr:disabled="$identityDirty || $voiceEligibilityDirty"`,
		`data-attr:disabled="$identityDirty || $voiceEligibilityDirty || $audioPage <= 1"`,
		`data-attr:disabled="$identityDirty || $voiceEligibilityDirty || $audioPage &gt;= 2"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("eligibility draft controls missing disabled guard %q", want)
		}
	}
}

func TestSpeakerIdentityWikiOptionsPatchesOnlyPicker(t *testing.T) {
	var out bytes.Buffer
	options := []AudioWikiOption{{Tree: "creators", Slug: "studio", Title: "Studio"}, {Tree: "people", Slug: "host", Title: "Host"}}
	if err := SpeakerIdentityWikiOptions(options, "people", "host").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{`id="speaker-identity-wiki-options"`, `data-bind="identityWikiSelection"`, `value="people|host" selected`, "Studio", "Host"} {
		if !strings.Contains(html, want) {
			t.Errorf("wiki option picker missing %q", want)
		}
	}
	if strings.Contains(audioIdentityWikiSearch("video-5"), "video-audio-analysis") || !strings.Contains(audioIdentityWikiSearch("video-5"), "speaker-identity-wiki-options") {
		t.Fatal("wiki search is not isolated to the bounded picker endpoint")
	}
}

func TestSpeakerIdentityWikiPickerHasOneRealSelectedOption(t *testing.T) {
	for _, tc := range []struct {
		name string
		tree string
		slug string
		want string
	}{
		{name: "unmapped default", want: "|"},
		{name: "unmapped after search", want: "|"},
		{name: "mapped page", tree: "people", slug: "host", want: "people|host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			options := []AudioWikiOption{{Tree: "people", Slug: "host", Title: "Host"}, {Tree: "topics", Slug: "styro-pyro-2", Title: "Styro Pyro 2"}}
			if err := SpeakerIdentityWikiOptions(options, tc.tree, tc.slug).Render(context.Background(), &out); err != nil {
				t.Fatal(err)
			}
			selected := selectedOptionValues(t, out.String(), "speaker-identity-wiki-options")
			if len(selected) != 1 || selected[0] != tc.want {
				t.Fatalf("selected options = %v, want [%q]; html=%s", selected, tc.want, out.String())
			}
		})
	}
}

func TestAudioPaginationOmitsFalseDisabledAttribute(t *testing.T) {
	htmlText := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-page", SpeakerStatus: "succeeded", SpeakerLabels: []string{"SPEAKER_00"}, TurnCount: 1,
		IdentitySpeaker: "SPEAKER_00", CanEdit: true, Page: 1, PageCount: 2,
	})
	doc, err := htmlnode.Parse(strings.NewReader(htmlText))
	if err != nil {
		t.Fatal(err)
	}
	var previous, next *htmlnode.Node
	var walk func(*htmlnode.Node)
	walk = func(node *htmlnode.Node) {
		if node.Type == htmlnode.ElementNode && node.Data == "button" {
			var text string
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				if child.Type == htmlnode.TextNode {
					text += child.Data
				}
			}
			switch strings.TrimSpace(text) {
			case "Previous":
				previous = node
			case "Next":
				next = node
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	if previous == nil || next == nil {
		t.Fatalf("pagination buttons missing from HTML")
	}
	if !htmlNodeHasAttr(previous, "disabled") {
		t.Fatal("first page Previous button should be disabled")
	}
	if htmlNodeHasAttr(next, "disabled") {
		t.Fatal("enabled Next button was rendered with a false disabled attribute")
	}
}

func selectedOptionValues(t *testing.T, htmlText, selectID string) []string {
	t.Helper()
	doc, err := htmlnode.Parse(strings.NewReader(htmlText))
	if err != nil {
		t.Fatal(err)
	}
	var selected []string
	var walk func(*htmlnode.Node)
	walk = func(node *htmlnode.Node) {
		if node.Type == htmlnode.ElementNode && node.Data == "select" && htmlNodeAttr(node, "id") == selectID {
			var options func(*htmlnode.Node)
			options = func(child *htmlnode.Node) {
				if child.Type == htmlnode.ElementNode && child.Data == "option" && htmlNodeHasAttr(child, "selected") {
					selected = append(selected, htmlNodeAttr(child, "value"))
				}
				for nested := child.FirstChild; nested != nil; nested = nested.NextSibling {
					options(nested)
				}
			}
			options(node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return selected
}

func htmlNodeHasAttr(node *htmlnode.Node, name string) bool {
	return htmlNodeAttr(node, name) != "\x00"
}

func htmlNodeAttr(node *htmlnode.Node, name string) string {
	for _, attr := range node.Attr {
		if attr.Key == name {
			return attr.Val
		}
	}
	return "\x00"
}

func TestWatchAudioAnalysisRendersTurnsEventsAndPagination(t *testing.T) {
	html := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-1", SpeakerStatus: "succeeded", SpeakerModel: "nemotron-3",
		SpeakerCount: 2, TurnCount: 201, SpeakerLabels: []string{"SPEAKER_00", "SPEAKER_01"},
		SelectedSpeaker: "SPEAKER_01", Page: 2, PageCount: 3,
		SpeakerTurns: []AudioSpeakerTurn{{Start: 12.5, End: 14.25, Speaker: "SPEAKER_01"}},
		AudioStatus:  "succeeded", AudioModel: "f97f0b4962e38b6bbfd2d3e040bddafe", CoverageStart: 0, CoverageEnd: 305,
		Events: []AudioSoundEvent{{Start: 22.25, End: 23.75, Kind: "laughter", ScorePeak: 0.76, ScoreMean: 0.58}},
	})
	for _, want := range []string{
		`id="video-audio-analysis"`, "Speakers", "Sound events", "2 labels · 201 turns",
		"SPEAKER_00", "SPEAKER_01", `value="SPEAKER_01"`, "Page 2 of 3",
		`data-context-seek="12.500"`, `data-context-seek="22.250"`, "Laughter",
		"Peak score 76% · mean 58%", "nemotron-3", "YAMNet", "Sound events (1)", "sticky top-0",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered audio analysis missing %q", want)
		}
	}
	if strings.Contains(html, "max-h-96 overflow-auto") {
		t.Fatal("audio turn or event rows retained a nested scrolling area")
	}
	if strings.Contains(html, "f97f0b4962e38b6bbfd2d3e040bddafe") {
		t.Fatal("audio model digest leaked into the UI")
	}
	if strings.Contains(strings.ToLower(html), "confidence") {
		t.Fatal("raw detector score was mislabeled as confidence")
	}
}

func TestWatchAudioAnalysisSucceededEmptyIsNotMissing(t *testing.T) {
	html := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-2", SpeakerStatus: "succeeded", SpeakerModel: "nemotron-3",
		AudioStatus: "succeeded", AudioModel: "yamnet", CoverageEnd: 90,
	})
	for _, want := range []string{"No speaker turns detected.", "No laughter or applause above detector threshold."} {
		if !strings.Contains(html, want) {
			t.Errorf("missing empty-success copy %q", want)
		}
	}
	if strings.Contains(html, "No speaker analysis results yet") || strings.Contains(html, "No audio event analysis results yet") {
		t.Fatal("successful empty results were rendered as missing")
	}
}

func TestWatchAudioAnalysisMissingStaleAndErrors(t *testing.T) {
	cases := []struct {
		name string
		view AudioAnalysisView
		want []string
	}{
		{name: "missing", view: AudioAnalysisView{SpeakerStatus: "missing", AudioStatus: "missing"}, want: []string{"MISSING", "No speaker analysis results yet.", "No audio event analysis results yet."}},
		{name: "stale", view: AudioAnalysisView{SpeakerStatus: "stale", AudioStatus: "stale"}, want: []string{"STALE", "Stored results do not match the current source or analysis settings."}},
		{name: "load error", view: AudioAnalysisView{SpeakerStatus: "invalid", SpeakerError: "speaker query failed", AudioStatus: "invalid", AudioError: "event query failed"}, want: []string{"INVALID", "speaker query failed", "event query failed"}},
		{name: "unverified", view: AudioAnalysisView{SpeakerStatus: "unverified", AudioStatus: "unverified"}, want: []string{"UNVERIFIED", "source identity could not be verified"}},
		{name: "queued", view: AudioAnalysisView{SpeakerStatus: "queued", AudioStatus: "waiting_model"}, want: []string{"QUEUED", "Queued. It runs on its own.", "WAITING", "Waiting for the analysis model."}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			html := renderAudioAnalysis(t, tc.view)
			for _, want := range tc.want {
				if !strings.Contains(strings.ToLower(html), strings.ToLower(want)) {
					t.Errorf("missing %q", want)
				}
			}
		})
	}
}

func TestBuildAudioLanesSentimentReachesTheEnd(t *testing.T) {
	const duration = 29571.0
	lanes, note := BuildAudioLanes(duration, nil, nil, nil, []AudioSentimentWindow{
		{Start: 0, End: 20, Score: 0.2},
		{Start: duration - 30, End: duration, Score: -0.4},
	})
	if note != "" || len(lanes) != 1 || lanes[0].Label != "Speech sentiment" || len(lanes[0].Segments) != 2 {
		t.Fatalf("lanes %#v note %q", lanes, note)
	}
	last := lanes[0].Segments[1].Style
	if !strings.Contains(last, "left:99.") {
		t.Fatalf("last mark %q", last)
	}
}

func TestBuildAudioLanesUsesStoredIntervals(t *testing.T) {
	lanes, note := BuildAudioLanes(27,
		[]AudioSpeakerTurn{{Start: 6, End: 9, Speaker: "speaker_0"}, {Start: 100, End: 110, Speaker: "speaker_0"}},
		nil,
		[]AudioSoundEvent{{Start: 1, End: 2, Kind: "laughter"}, {Start: 3, End: 4, Kind: "applause"}},
		nil,
	)
	if note != "Sentiment by minute is not stored for this video." {
		t.Fatalf("note %q", note)
	}
	if len(lanes) != 3 || lanes[0].Label != "speaker_0" || lanes[1].Label != "Laughter" || lanes[2].Label != "Applause" {
		t.Fatalf("lanes %#v", lanes)
	}
	if len(lanes[0].Segments) != 1 || !strings.Contains(lanes[0].Segments[0].Style, "left:22.22%") || !strings.Contains(lanes[0].Segments[0].Style, "width:11.11%") {
		t.Fatalf("speaker mark %#v", lanes[0].Segments)
	}
	withScore, scoredNote := BuildAudioLanes(100,
		[]AudioSpeakerTurn{{Start: 0, End: 10, Speaker: "speaker_0"}},
		map[string]string{"speaker_0": "Host"},
		nil,
		[]AudioSentimentWindow{{Start: 0, End: 10, Score: 0.4}, {Start: 10, End: 20, Score: -0.4}},
	)
	if scoredNote != "" || len(withScore) != 2 || withScore[0].Label != "Host" || withScore[1].Label != "Speech sentiment" {
		t.Fatalf("scored %#v note %q", withScore, scoredNote)
	}
	if !strings.Contains(withScore[1].Segments[0].Style, "#3dd68c") || !strings.Contains(withScore[1].Segments[1].Style, "#f07178") {
		t.Fatalf("colors %#v", withScore[1].Segments)
	}
	if !strings.Contains(withScore[0].Segments[0].Style, components.SpeakerSwatch("Host")) {
		t.Fatalf("speaker lane color %#v", withScore[0].Segments)
	}
	colored, _ := BuildAudioLanes(20, []AudioSpeakerTurn{
		{Start: 0, End: 4, Speaker: "raw_a", Identity: components.SpeakerBadge{PersonID: "p1"}, Color: "#ff00aa"},
		{Start: 4, End: 8, Speaker: "raw_b", Identity: components.SpeakerBadge{PersonID: "p1"}},
	}, map[string]string{"raw_a": "Host", "raw_b": "Host"}, nil, nil)
	if len(colored) != 1 || len(colored[0].Segments) != 2 || !strings.Contains(colored[0].Segments[0].Style, "#ff00aa") || !strings.Contains(colored[0].Segments[1].Style, "#ff00aa") {
		t.Fatalf("stored person color %#v", colored)
	}
	if colored[0].Color != "#ff00aa" {
		t.Fatalf("lane color %#v", colored[0])
	}
	if lanes, note := BuildAudioLanes(0, []AudioSpeakerTurn{{Start: 1, End: 2, Speaker: "a"}}, nil, nil, nil); lanes != nil || note != "" {
		t.Fatalf("zero duration %#v %q", lanes, note)
	}
}

func TestAudioLabelStyleUsesOnlySafeHex(t *testing.T) {
	if got := audioLabelStyle("#f5c16c"); got != "color:#f5c16c" {
		t.Fatalf("safe hex %q", got)
	}
	if got := audioLabelStyle("rgba(255,255,255,.7)"); got != "" {
		t.Fatalf("rgba %q", got)
	}
	if got := audioLabelStyle(""); got != "" {
		t.Fatalf("empty %q", got)
	}
}

func TestBuildSpeakerStatsOrdersByTalkTime(t *testing.T) {
	stats := BuildSpeakerStats([]AudioSpeakerTurn{
		{Start: 0, End: 30, Speaker: "speaker_0"},
		{Start: 30, End: 90, Speaker: "speaker_1"},
		{Start: 90, End: 100, Speaker: "speaker_0"},
	}, map[string]string{"speaker_1": "Ben Avery"})
	if len(stats) != 2 || stats[0].Name != "Ben Avery" || stats[0].Talk != "1 min" || stats[0].Width != 100 {
		t.Fatalf("stats %#v", stats)
	}
	if stats[1].Name != "speaker_0" || stats[1].Talk != "0:40" || stats[1].Width != 67 {
		t.Fatalf("second %#v", stats[1])
	}
	if stats[0].Color != components.SpeakerSwatch("Ben Avery") || stats[1].Color != components.SpeakerSwatch("speaker_0") || stats[0].Color == stats[1].Color {
		t.Fatalf("colors %#v %#v", stats[0].Color, stats[1].Color)
	}

	samePerson := BuildSpeakerStats([]AudioSpeakerTurn{
		{Start: 0, End: 15, Speaker: "raw_a", Identity: components.SpeakerBadge{PersonID: "person-1"}},
		{Start: 15, End: 45, Speaker: "raw_b", Identity: components.SpeakerBadge{PersonID: "person-1"}},
		{Start: 45, End: 55, Speaker: "raw_c", Identity: components.SpeakerBadge{PersonID: "person-2"}},
	}, map[string]string{"raw_a": "Andy Warski", "raw_b": "Andrew", "raw_c": "Other"})
	if len(samePerson) != 2 || samePerson[0].Name != "Andy Warski" || samePerson[0].Talk != "0:45" || samePerson[0].Width != 100 {
		t.Fatalf("person collapse %#v", samePerson)
	}
	if samePerson[1].Name != "Other" || samePerson[1].Talk != "0:10" || samePerson[1].Width != 22 {
		t.Fatalf("other person %#v", samePerson[1])
	}

	sameName := BuildSpeakerStats([]AudioSpeakerTurn{
		{Start: 0, End: 10, Speaker: "raw_a"},
		{Start: 10, End: 40, Speaker: "raw_b"},
	}, map[string]string{"raw_a": "Andy Warski", "raw_b": "andy warski"})
	if len(sameName) != 1 || sameName[0].Name != "Andy Warski" || sameName[0].Talk != "0:40" || sameName[0].Width != 100 {
		t.Fatalf("name collapse %#v", sameName)
	}
	if sameName[0].Color != components.SpeakerSwatch("Andy Warski") {
		t.Fatalf("name swatch %#v", sameName[0].Color)
	}

	colored := BuildSpeakerStats([]AudioSpeakerTurn{
		{Start: 0, End: 5, Speaker: "raw_a"},
		{Start: 5, End: 15, Speaker: "raw_b", Color: "#ff00aa"},
	}, map[string]string{"raw_a": "Andy Warski", "raw_b": "Andy Warski"})
	if len(colored) != 1 || colored[0].Color != "#ff00aa" || colored[0].Talk != "0:15" {
		t.Fatalf("stored color %#v", colored)
	}
}

func TestBuildAudioMomentsClustersNearbyLaughter(t *testing.T) {
	moments := BuildAudioMoments([]AudioSoundEvent{
		{Start: 10, End: 11, Kind: "laughter", ScorePeak: 0.7},
		{Start: 12, End: 13, Kind: "laughter", ScorePeak: 0.97},
		{Start: 40, End: 41, Kind: "applause", ScorePeak: 0.8},
		{Start: 50, End: 70, Kind: "music", ScorePeak: 0.9},
	}, []AudioSentimentWindow{{Start: 0, End: 10, Score: 0.4}, {Start: 20, End: 25, Score: -0.6}})
	if len(moments) < 3 || moments[0].Title != "Laughter run" || moments[0].Start != 10 || !strings.Contains(moments[0].Detail, "peak 0.97") {
		t.Fatalf("moments %#v", moments)
	}
	foundMusic := false
	foundLow := false
	for _, moment := range moments {
		if strings.Contains(strings.ToLower(moment.Title), "music") {
			foundMusic = true
		}
		if moment.Title == "Lowest stored speech score" && moment.Start == 20 {
			foundLow = true
		}
	}
	if foundMusic || !foundLow {
		t.Fatalf("music or missing low score %#v", moments)
	}
}

func TestBuildAudioToneUsesWindowDuration(t *testing.T) {
	tone := BuildAudioTone([]AudioSentimentWindow{
		{Start: 0, End: 70, Score: 0.4},
		{Start: 70, End: 90, Score: 0},
		{Start: 90, End: 100, Score: -0.4},
	})
	if !tone.Ready || tone.Label != "Mostly positive" || tone.Positive != 70 || tone.Neutral != 20 || tone.Negative != 10 {
		t.Fatalf("tone %#v", tone)
	}
	if empty := BuildAudioTone(nil); empty.Ready {
		t.Fatal("empty tone looked ready")
	}
}

func TestDeskBarFillUsesShareOfTheTrack(t *testing.T) {
	fill := deskBarFill(CreatorBar{Height: 80, Partial: true})
	if !strings.Contains(fill, "height:80%") || strings.Contains(fill, "flex:0 0 auto") || !strings.Contains(fill, "repeating-linear-gradient") {
		t.Fatal(fill)
	}
	if strings.Contains(deskTrackStyle(CreatorBar{Height: 80}), "flex:0 0 auto") {
		t.Fatal(deskTrackStyle(CreatorBar{Height: 80}))
	}
	if !strings.Contains(deskChartStyle(), "max-width:100%") || !strings.Contains(deskColStyle(), "flex:1 1 0") {
		t.Fatal("chart column can still blow out the page")
	}
	var out bytes.Buffer
	if err := deskChart("Lifetime views on uploads", []CreatorBar{{Label: "Oct", Height: 80, Text: "10", Partial: true}}).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"max-width:100%", "height:80%", "flex:1 1 0", "Oct"} {
		if !strings.Contains(html, want) {
			t.Errorf("chart html missing %q: %s", want, html)
		}
	}
	if strings.Contains(html, "flex:0 0 auto") || strings.Contains(html, "max-width:1.35rem") {
		t.Fatalf("chart still uses the thin-bar track: %s", html)
	}
}

func TestWatchAudioAnalysisRendersDesk(t *testing.T) {
	html := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID:      "video-1",
		Duration:     120,
		SpeakerStats: []AudioSpeakerStat{{Name: "Host", Color: "#60a5fa", Talk: "1 min", Width: 100}},
		EventStats:   []AudioEventStat{{Label: "Laughter", Count: 3, Color: "#f5c16c"}},
		Tone:         AudioTone{Ready: true, Label: "Mostly positive", Positive: 70, Neutral: 20, Negative: 10},
		Moments:      []AudioMoment{{Title: "Laughter run", When: "1:00 to 1:20", Detail: "3 in 20s, peak 0.90", Start: 60, Color: "#f5c16c"}},
		Lanes:        []AudioLane{{Label: "Host", Segments: []AudioLaneMark{{Start: 1, Title: "Host 0:01", Style: "left:1%;width:2%;background:#60a5fa"}}}},
	})
	for _, want := range []string{
		"Talk time", "Names come from voice matches", "Stored laughter and applause",
		"Mostly positive", "Not a per-minute series", "Laughter run", `data-context-seek="60.000"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("desk missing %q", want)
		}
	}
	for _, banned := range []string{"Fetch chat replay", "Add to compilation", "per minute, −1 to +1"} {
		if strings.Contains(html, banned) {
			t.Errorf("desk invented %q", banned)
		}
	}
}

func TestBuildAudioLanesCapsThousandsOfTurns(t *testing.T) {
	turns := make([]AudioSpeakerTurn, 8000)
	for i := range turns {
		start := float64(i) * 3
		turns[i] = AudioSpeakerTurn{Start: start, End: start + 1, Speaker: "speaker_0"}
	}
	lanes, _ := BuildAudioLanes(float64(len(turns))*3, turns, nil, nil, nil)
	if len(lanes) != 1 {
		t.Fatalf("lanes = %d", len(lanes))
	}
	if len(lanes[0].Segments) > maxLaneMarks {
		t.Fatalf("marks = %d, cap %d", len(lanes[0].Segments), maxLaneMarks)
	}
	if len(lanes[0].Segments) < 2 {
		t.Fatalf("binning dropped the lane: %d marks", len(lanes[0].Segments))
	}
}

func TestWatchAudioAnalysisRendersTimeline(t *testing.T) {
	lanes, note := BuildAudioLanes(27, []AudioSpeakerTurn{{Start: 6, End: 9, Speaker: "speaker_0"}}, nil, nil, nil)
	html := renderAudioAnalysis(t, AudioAnalysisView{
		VideoID: "video-1", SpeakerStatus: "succeeded", Duration: 27, Lanes: lanes, SentimentNote: note,
		SpeakerTurns: []AudioSpeakerTurn{{Start: 6, End: 9, Speaker: "speaker_0"}},
	})
	for _, want := range []string{
		"Analysis timeline", "click a mark to seek", "speaker_0",
		`data-context-seek="6.000"`, "Sentiment by minute is not stored",
		`data-analysis-timeline`, `data-analysis-playhead`, `data-duration="27.000"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("timeline missing %q", want)
		}
	}
}

func TestOperationalAudioEvidenceDoesNotExpandReactionDOM(t *testing.T) {
	reactions := []AudioSoundEvent{
		{Start: 22, End: 24, Kind: "laughter", ScorePeak: .9, ScoreMean: .8},
		{Start: 80, End: 83, Kind: "applause", ScorePeak: .8, ScoreMean: .7},
	}
	events := append([]AudioSoundEvent(nil), reactions...)
	for i := 0; i < 12000; i++ {
		start := float64(i) * 2
		events = append(events,
			AudioSoundEvent{Start: start, End: start + 1, Kind: "speech", ScorePeak: .9, ScoreMean: .8},
			AudioSoundEvent{Start: start, End: start + 1, Kind: "music", ScorePeak: .9, ScoreMean: .8},
		)
	}
	render := func(events []AudioSoundEvent) string {
		view := AudioAnalysisView{VideoID: "eight-hour-fixture", AudioStatus: "succeeded", Duration: 28800, CoverageEnd: 28800, Events: events}
		view.Lanes, view.SentimentNote = BuildAudioLanes(view.Duration, nil, nil, events, nil)
		view.EventStats = BuildEventStats(events)
		view.Moments = BuildAudioMoments(events, nil)
		return renderAudioAnalysis(t, view)
	}
	baseline := render(reactions)
	withEvidence := render(events)
	if withEvidence != baseline {
		t.Fatalf("operational intervals expanded/changed reaction UI: %d bytes baseline, %d bytes with 24000 speech/music intervals", len(baseline), len(withEvidence))
	}
	if strings.Count(withEvidence, `title="Seek to sound event"`) != 2 || !strings.Contains(withEvidence, "Sound events (2)") {
		t.Fatal("reaction count or seek actions were lost")
	}
	if len(events) != 24002 || events[2].Kind != "speech" || events[3].Kind != "music" {
		t.Fatal("view filtering changed source evidence")
	}
}

func TestOperationalOnlyAudioEvidenceRendersEmptyReactions(t *testing.T) {
	rendered := renderAudioAnalysis(t, AudioAnalysisView{VideoID: "speech-only", AudioStatus: "succeeded", Events: []AudioSoundEvent{{Start: 0, End: 60, Kind: "speech"}, {Start: 60, End: 90, Kind: "music"}}})
	if !strings.Contains(rendered, "Sound events (0)") || !strings.Contains(rendered, "No laughter or applause above detector threshold.") || strings.Contains(rendered, `title="Seek to sound event"`) {
		t.Fatal("operational evidence was rendered as reaction rows")
	}
}

func TestAudioIdentityPickerLabelsUnnamedPeople(t *testing.T) {
	html := renderAudioAnalysis(t, AudioAnalysisView{
		CanEdit: true, SpeakerStatus: "succeeded", SpeakerCount: 1, TurnCount: 1, SpeakerLabels: []string{"speaker_0"}, IdentitySpeaker: "speaker_0",
		PersonOptions: []AudioPersonOption{
			{ID: "00000000-0000-0000-0000-000000000101", Name: "Ada Example"},
			{ID: "00000000-0000-0000-0000-000000000202", Name: ""},
		},
	})
	for _, want := range []string{"Ada Example", "Unnamed person · 000202"} {
		if !strings.Contains(html, want) {
			t.Errorf("person picker missing %q", want)
		}
	}
	if strings.Index(html, "Ada Example") > strings.Index(html, "Unnamed person · 000202") {
		t.Fatal("named person should render before unnamed person")
	}
}
