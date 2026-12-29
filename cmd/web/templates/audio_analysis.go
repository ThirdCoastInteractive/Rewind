package templates

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/a-h/templ"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/people"
	"thirdcoast.systems/rewind/pkg/utils/format"
)

// AudioAnalysisView contains the speaker and sound-event evidence for one video.
type AudioAnalysisView struct {
	IngestOpen                  bool
	VideoID                     string
	SpeakerStatus               string
	SpeakerModel                string
	SpeakerError                string
	SpeakerCount                int
	TurnCount                   int
	SpeakerLabels               []string
	HiddenSpeakers              []string
	CanManageSpeakerVisibility  bool
	VisibilityError             string
	VisibilitySourceFingerprint string
	VisibilityTurnHash          string
	HiddenOpen                  bool
	SelectedSpeaker             string
	SpeakerTurns                []AudioSpeakerTurn
	Page                        int
	PageCount                   int
	AudioStatus                 string
	AudioModel                  string
	AudioError                  string
	Events                      []AudioSoundEvent
	CoverageStart               float64
	CoverageEnd                 float64
	SourceFingerprint           string
	TurnHash                    string
	CanEdit                     bool
	CreatorOptions              []AudioCreatorOption
	PersonOptions               []AudioPersonOption
	WikiOptions                 []AudioWikiOption
	IdentitySpeaker             string
	IdentityDisplayName         string
	IdentityCreatorID           string
	IdentityPersonID            string
	IdentityPersonColor         string
	PersonColorSwatches         []people.ColorSwatch
	IdentityWikiTree            string
	IdentityWikiSlug            string
	IdentityWikiSelection       string
	IdentityEligibility         string
	IdentityHasVoiceProfile     bool
	IdentityError               string
	Identities                  map[string]components.SpeakerBadge
	VoiceProfiles               map[string]AudioVoiceProfile
	VoiceProfileError           string
	MatchQueued                 bool
	CanEnrollVoiceProfile       bool
	Duration                    float64
	Lanes                       []AudioLane
	SentimentNote               string
	SpeakerStats                []AudioSpeakerStat
	EventStats                  []AudioEventStat
	Tone                        AudioTone
	Moments                     []AudioMoment
}

// AudioSpeakerStat is talk time for one speaker, measured from stored turns.
type AudioSpeakerStat struct {
	Name  string
	Color string
	Talk  string
	Width int
}

// AudioEventStat is a count of one stored sound-event kind.
type AudioEventStat struct {
	Label string
	Count int
	Color string
}

// AudioTone is the share of stored speech-score time.
// It is empty when this video has no speech-score windows.
type AudioTone struct {
	Ready    bool
	Label    string
	Positive int
	Neutral  int
	Negative int
}

// AudioMoment is a seek target ranked from stored events or speech scores.
type AudioMoment struct {
	Title  string
	When   string
	Detail string
	Start  float64
	Color  string
}

// AudioVoiceProfile summarizes the cross-video reference for one manually mapped speaker.
type AudioVoiceProfile struct {
	CreatorID         string
	PersonID          string
	Eligibility       string
	Enabled           bool
	ReferenceCount    int
	PendingReferences int
	SpeechSeconds     float64
}

func audioEligibilityLabel(value string) string {
	switch strings.TrimSpace(value) {
	case "public_figure":
		return "Public figure"
	case "consented":
		return "Has consented"
	default:
		return "Unknown eligibility"
	}
}

func audioVoiceEnrollLabel(hasProfile bool) string {
	if hasProfile {
		return "Add voice reference"
	}
	return "Use as voice reference"
}

// AudioPersonOption is one existing person that can be linked to a speaker.
type AudioPersonOption struct {
	ID       string
	Name     string
	WikiTree string
	WikiSlug string
	Color    string
}

type AudioCreatorOption = AudioPersonOption

// AudioWikiOption is one existing wiki page that can be linked to a speaker.
type AudioWikiOption struct{ Tree, Slug, Title string }

// AudioSpeakerTurn is one diarized or unattributed interval in a video.
type AudioSpeakerTurn struct {
	Start    float64
	End      float64
	Speaker  string
	Identity components.SpeakerBadge
	Color    string
	Text     string
}

// AudioSoundEvent is one detected laughter or applause interval.
type AudioSoundEvent struct {
	Start     float64
	End       float64
	Kind      string
	ScorePeak float64
	ScoreMean float64
}

// AudioSentimentWindow is one stored speech-score interval, not a per-minute bucket.
type AudioSentimentWindow struct {
	Start float64
	End   float64
	Score float64
}

// AudioLane is one timeline row. Segments use stored start and end times.
// Color is the row's person or event swatch. Sentiment rows leave it empty.
type AudioLane struct {
	Label    string
	Color    string
	Segments []AudioLaneMark
}

// AudioLaneMark is a clickable span on a timeline lane.
type AudioLaneMark struct {
	// Speaker is the raw diarization label at this mark's seek target.
	Speaker string
	Start   float64
	Title   string
	Style   string
}

// maxLaneMarks is the most buttons one timeline row may draw. A long show
// can have tens of thousands of turns, and one button per turn crashes the tab.
const maxLaneMarks = 240

// BuildAudioLanes lays speaker turns, sound events, and stored speech-score
// windows on one duration. It does not invent a per-minute sentiment series.
func BuildAudioLanes(duration float64, turns []AudioSpeakerTurn, names map[string]string, events []AudioSoundEvent, sentiment []AudioSentimentWindow) ([]AudioLane, string) {
	if duration <= 0 {
		return nil, ""
	}
	var lanes []AudioLane
	grouped := map[string][]AudioSpeakerTurn{}
	labels := map[string]string{}
	var order []string
	for _, turn := range turns {
		speaker := strings.TrimSpace(turn.Speaker)
		if speaker == "" {
			speaker = "anonymous"
		}
		key := "speaker:" + speaker
		if personID := strings.TrimSpace(turn.Identity.PersonID); personID != "" {
			key = "person:" + personID
		}
		if _, ok := grouped[key]; !ok {
			order = append(order, key)
			labels[key] = laneSpeakerName(speaker, names)
		}
		grouped[key] = append(grouped[key], turn)
	}
	for _, key := range order {
		lane := AudioLane{Label: labels[key], Color: speakerGroupColor(grouped[key], labels[key])}
		color := lane.Color
		spans := make([]laneSpan, 0, len(grouped[key]))
		for _, turn := range grouped[key] {
			spans = append(spans, laneSpan{Start: turn.Start, End: turn.End, Speaker: turn.Speaker})
		}
		for _, span := range binLaneSpans(duration, spans, maxLaneMarks) {
			title := lane.Label
			if span.Speaker != "" && span.Speaker != title {
				title += " · " + span.Speaker
			}
			if mark, ok := laneMark(duration, span.Start, span.End, color, title); ok {
				mark.Speaker = span.Speaker
				lane.Segments = append(lane.Segments, mark)
			}
		}
		if len(lane.Segments) > 0 {
			lanes = append(lanes, lane)
		}
	}

	eventOrder := []string{}
	eventGroups := map[string][]AudioSoundEvent{}
	for _, event := range events {
		if !audioReactionEvent(event.Kind) {
			continue
		}
		label := audioEventLabel(event.Kind)
		if _, ok := eventGroups[label]; !ok {
			eventOrder = append(eventOrder, label)
		}
		eventGroups[label] = append(eventGroups[label], event)
	}
	for _, label := range eventOrder {
		lane := AudioLane{Label: label, Color: eventLaneColor(label)}
		spans := make([]laneSpan, 0, len(eventGroups[label]))
		for _, event := range eventGroups[label] {
			spans = append(spans, laneSpan{Start: event.Start, End: event.End})
		}
		for _, span := range binLaneSpans(duration, spans, maxLaneMarks) {
			if mark, ok := laneMark(duration, span.Start, span.End, eventLaneColor(label), label); ok {
				lane.Segments = append(lane.Segments, mark)
			}
		}
		if len(lane.Segments) > 0 {
			lanes = append(lanes, lane)
		}
	}
	if len(sentiment) > 0 {
		lane := AudioLane{Label: "Speech sentiment"}
		spans := make([]laneSpan, 0, len(sentiment))
		for _, window := range sentiment {
			spans = append(spans, laneSpan{Start: window.Start, End: window.End, Score: window.Score, HasScore: true})
		}
		for _, span := range binLaneSpans(duration, spans, maxLaneMarks) {
			if mark, ok := laneMark(duration, span.Start, span.End, sentimentLaneColor(span.Score), "Speech sentiment"); ok {
				lane.Segments = append(lane.Segments, mark)
			}
		}
		if len(lane.Segments) > 0 {
			lanes = append(lanes, lane)
		}
	}
	if len(lanes) == 0 {
		return nil, ""
	}
	note := ""
	hasSentiment := false
	for _, lane := range lanes {
		if lane.Label == "Speech sentiment" {
			hasSentiment = true
		}
	}
	if !hasSentiment {
		note = "Sentiment by minute is not stored for this video."
	}
	return lanes, note
}

// BuildSpeakerStats sums stored turn length per displayed speaker.
// A person id is one row. Otherwise rows that share a display name are one row.
// Bar width is relative to the longest row on this video.
func BuildSpeakerStats(turns []AudioSpeakerTurn, names map[string]string) []AudioSpeakerStat {
	order := make([]string, 0)
	sums := map[string]float64{}
	display := map[string]string{}
	grouped := map[string][]AudioSpeakerTurn{}
	for _, turn := range turns {
		if !(turn.End > turn.Start) {
			continue
		}
		raw := strings.TrimSpace(turn.Speaker)
		if raw == "" {
			raw = "anonymous"
		}
		name := laneSpeakerName(raw, names)
		key := strings.ToLower(name)
		if personID := strings.TrimSpace(turn.Identity.PersonID); personID != "" {
			key = "person:" + personID
		}
		if _, ok := sums[key]; !ok {
			order = append(order, key)
			display[key] = name
		}
		sums[key] += turn.End - turn.Start
		grouped[key] = append(grouped[key], turn)
	}
	type row struct {
		key string
		sec float64
		i   int
	}
	rows := make([]row, 0, len(order))
	maxSeconds := 0.0
	for i, key := range order {
		sec := sums[key]
		if sec > maxSeconds {
			maxSeconds = sec
		}
		rows = append(rows, row{key: key, sec: sec, i: i})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].sec == rows[j].sec {
			return rows[i].i < rows[j].i
		}
		return rows[i].sec > rows[j].sec
	})
	stats := make([]AudioSpeakerStat, 0, len(rows))
	for _, row := range rows {
		if row.sec <= 0 {
			continue
		}
		width := 4
		if maxSeconds > 0 {
			width = int(math.Round(row.sec / maxSeconds * 100))
			if width < 4 {
				width = 4
			}
			if width > 100 {
				width = 100
			}
		}
		stats = append(stats, AudioSpeakerStat{
			Name:  display[row.key],
			Color: speakerGroupColor(grouped[row.key], display[row.key]),
			Talk:  talkLabel(row.sec),
			Width: width,
		})
	}
	return stats
}

func talkLabel(seconds float64) string {
	if seconds < 60 {
		return format.Duration(seconds)
	}
	mins := int(math.Round(seconds / 60))
	if mins < 1 {
		mins = 1
	}
	if mins == 1 {
		return "1 min"
	}
	return fmt.Sprintf("%d min", mins)
}

// BuildEventStats counts stored laughter and applause.
// Speech and music evidence are retained separately for speaker-region selection.
func BuildEventStats(events []AudioSoundEvent) []AudioEventStat {
	counts := map[string]int{}
	for _, event := range events {
		label := audioEventLabel(event.Kind)
		if label != "Laughter" && label != "Applause" {
			continue
		}
		counts[label]++
	}
	out := make([]AudioEventStat, 0, 2)
	for _, label := range []string{"Laughter", "Applause"} {
		if counts[label] == 0 {
			continue
		}
		out = append(out, AudioEventStat{Label: label, Count: counts[label], Color: eventLaneColor(label)})
	}
	return out
}

// BuildAudioTone weights stored speech-score windows by their duration.
// An empty result means this video has no stored windows.
func BuildAudioTone(windows []AudioSentimentWindow) AudioTone {
	var pos, neu, neg float64
	for _, window := range windows {
		span := window.End - window.Start
		if span <= 0 {
			continue
		}
		switch {
		case window.Score > 0.05:
			pos += span
		case window.Score < -0.05:
			neg += span
		default:
			neu += span
		}
	}
	total := pos + neu + neg
	if total <= 0 {
		return AudioTone{}
	}
	parts := splitPercents(pos, neu, neg)
	return AudioTone{
		Ready:    true,
		Label:    toneLabel(pos, neu, neg),
		Positive: parts[0],
		Neutral:  parts[1],
		Negative: parts[2],
	}
}

func toneLabel(pos, neu, neg float64) string {
	total := pos + neu + neg
	switch {
	case pos >= neu && pos >= neg && pos*2 >= total:
		return "Mostly positive"
	case neg >= pos && neg >= neu && neg*2 >= total:
		return "Mostly negative"
	case neu >= pos && neu >= neg && neu*2 >= total:
		return "Mostly neutral"
	default:
		return "Mixed"
	}
}

func splitPercents(parts ...float64) []int {
	total := 0.0
	for _, part := range parts {
		if part > 0 {
			total += part
		}
	}
	out := make([]int, len(parts))
	if total <= 0 {
		return out
	}
	sum := 0
	largest := 0
	for i, part := range parts {
		if part < 0 {
			part = 0
		}
		out[i] = int(math.Round(part / total * 100))
		sum += out[i]
		if out[i] > out[largest] {
			largest = i
		}
	}
	if len(out) > 0 && sum != 100 {
		out[largest] += 100 - sum
		if out[largest] < 0 {
			out[largest] = 0
		}
	}
	return out
}

// BuildAudioMoments ranks stored laughter and applause runs, then the
// highest and lowest stored speech-score windows. Gaps under 2 seconds
// stay in the same run. It does not invent a per-minute series.
func BuildAudioMoments(events []AudioSoundEvent, windows []AudioSentimentWindow) []AudioMoment {
	moments := make([]AudioMoment, 0, 8)
	seen := map[string]bool{}
	add := func(moment AudioMoment) {
		if len(moments) >= 8 {
			return
		}
		key := fmt.Sprintf("%s|%.3f|%s", moment.Title, moment.Start, moment.When)
		if seen[key] {
			return
		}
		seen[key] = true
		moments = append(moments, moment)
	}
	sound := append(
		clusterMoments(events, "laughter", "Laughter", "Laughter run", eventLaneColor("Laughter")),
		clusterMoments(events, "applause", "Applause", "Applause run", eventLaneColor("Applause"))...,
	)
	if len(sound) > 6 {
		sound = sound[:6]
	}
	for _, moment := range sound {
		add(moment)
	}
	if high, ok := extremeWindow(windows, true); ok {
		add(high)
	}
	if low, ok := extremeWindow(windows, false); ok {
		add(low)
	}
	return moments
}

type audioCluster struct {
	start float64
	end   float64
	peak  float64
	n     int
}

func clusterMoments(events []AudioSoundEvent, kind, one, many, color string) []AudioMoment {
	items := make([]AudioSoundEvent, 0)
	for _, event := range events {
		if strings.EqualFold(strings.TrimSpace(event.Kind), kind) {
			items = append(items, event)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Start < items[j].Start })
	clusters := make([]audioCluster, 0)
	for _, event := range items {
		end := event.End
		if end < event.Start {
			end = event.Start
		}
		if len(clusters) == 0 || event.Start-clusters[len(clusters)-1].end >= 2 {
			clusters = append(clusters, audioCluster{start: event.Start, end: end, peak: event.ScorePeak, n: 1})
			continue
		}
		last := &clusters[len(clusters)-1]
		if end > last.end {
			last.end = end
		}
		if event.ScorePeak > last.peak {
			last.peak = event.ScorePeak
		}
		last.n++
	}
	sort.SliceStable(clusters, func(i, j int) bool {
		if clusters[i].peak == clusters[j].peak {
			return clusters[i].start < clusters[j].start
		}
		return clusters[i].peak > clusters[j].peak
	})
	if len(clusters) > 4 {
		clusters = clusters[:4]
	}
	out := make([]AudioMoment, 0, len(clusters))
	for _, cluster := range clusters {
		title := one
		if cluster.n >= 2 {
			title = many
		}
		out = append(out, AudioMoment{
			Title:  title,
			When:   momentWhen(cluster.start, cluster.end),
			Detail: clusterDetail(cluster),
			Start:  cluster.start,
			Color:  color,
		})
	}
	return out
}

func clusterDetail(cluster audioCluster) string {
	peak := fmt.Sprintf("peak %.2f", cluster.peak)
	if cluster.n <= 1 {
		return peak
	}
	span := cluster.end - cluster.start
	if span < 0 {
		span = 0
	}
	spanText := fmt.Sprintf("%.0fs", span)
	if span >= 60 {
		spanText = format.Duration(span)
	}
	return fmt.Sprintf("%d in %s, %s", cluster.n, spanText, peak)
}

func momentWhen(start, end float64) string {
	if end-start >= 1 {
		return format.Duration(start) + " to " + format.Duration(end)
	}
	return format.Duration(start)
}

func extremeWindow(windows []AudioSentimentWindow, high bool) (AudioMoment, bool) {
	found := false
	var best AudioSentimentWindow
	for _, window := range windows {
		if !(window.End > window.Start) {
			continue
		}
		if !found {
			best = window
			found = true
			continue
		}
		if high && window.Score > best.Score {
			best = window
		}
		if !high && window.Score < best.Score {
			best = window
		}
	}
	if !found {
		return AudioMoment{}, false
	}
	if high && !(best.Score > 0.05) {
		return AudioMoment{}, false
	}
	if !high && !(best.Score < -0.05) {
		return AudioMoment{}, false
	}
	title := "Lowest stored speech score"
	color := "#f07178"
	if high {
		title = "Highest stored speech score"
		color = "#3dd68c"
	}
	return AudioMoment{
		Title:  title,
		When:   momentWhen(best.Start, best.End),
		Detail: fmt.Sprintf("score %.2f", best.Score),
		Start:  best.Start,
		Color:  color,
	}, true
}

// AudioRuler is five real time labels across the video duration.
func AudioRuler(duration float64) []string {
	if duration <= 0 {
		return nil
	}
	ticks := make([]string, 5)
	for i := 0; i < 5; i++ {
		ticks[i] = format.Duration(duration * float64(i) / 4)
	}
	return ticks
}

// speakerGroupColor keeps a stored person color when any turn in the group has one.
// Otherwise one display name shares one swatch.
func speakerGroupColor(turns []AudioSpeakerTurn, display string) string {
	for _, turn := range turns {
		if color := components.SafeSpeakerColor(turn.Color); color != "" {
			return color
		}
	}
	return components.SpeakerSwatch(display)
}

// audioLabelStyle paints a lane name with a safe person or event swatch.
func audioLabelStyle(color string) string {
	return components.SpeakerColorStyle(color)
}

func laneSpeakerName(key string, names map[string]string) string {
	if names != nil {
		if name := strings.TrimSpace(names[key]); name != "" {
			return name
		}
	}
	return audioSpeakerLabel(key)
}

func eventLaneColor(label string) string {
	switch label {
	case "Laughter":
		return "#f5c16c"
	case "Applause":
		return "#7dcea0"
	default:
		return "rgba(255,255,255,.7)"
	}
}

func sentimentLaneColor(score float64) string {
	switch {
	case score > 0.05:
		return "#3dd68c"
	case score < -0.05:
		return "#f07178"
	default:
		return "rgba(255,255,255,.45)"
	}
}

type laneSpan struct {
	Speaker  string
	Start    float64
	End      float64
	Score    float64
	HasScore bool
}

// binLaneSpans merges spans into at most max buckets across the duration.
// Spans that already fit are returned unchanged. A bucket keeps the real
// start and end of the speech inside it, not the whole bucket.
func binLaneSpans(duration float64, spans []laneSpan, max int) []laneSpan {
	if max < 1 || duration <= 0 || len(spans) <= max {
		return spans
	}
	width := duration / float64(max)
	type acc struct {
		start, end, score float64
		speaker           string
		ok, hasScore      bool
	}
	bins := make([]acc, max)
	for _, span := range spans {
		if !(span.End > span.Start) {
			continue
		}
		i0 := int(span.Start / width)
		i1 := int((span.End - 1e-6) / width)
		if i0 < 0 {
			i0 = 0
		}
		if i1 >= max {
			i1 = max - 1
		}
		if i0 >= max {
			i0 = max - 1
		}
		for i := i0; i <= i1; i++ {
			pieceStart := span.Start
			pieceEnd := span.End
			bucketStart := float64(i) * width
			bucketEnd := bucketStart + width
			if pieceStart < bucketStart {
				pieceStart = bucketStart
			}
			if pieceEnd > bucketEnd {
				pieceEnd = bucketEnd
			}
			if !(pieceEnd > pieceStart) {
				continue
			}
			if !bins[i].ok || pieceStart < bins[i].start {
				bins[i].start = pieceStart
				// A binned mark keeps the original cluster at its seek start.
				bins[i].speaker = span.Speaker
			}
			if !bins[i].ok || pieceEnd > bins[i].end {
				bins[i].end = pieceEnd
			}
			if span.HasScore && (!bins[i].hasScore || absFloat(span.Score) > absFloat(bins[i].score)) {
				bins[i].score = span.Score
				bins[i].hasScore = true
			}
			bins[i].ok = true
		}
	}
	out := make([]laneSpan, 0, max)
	for _, bin := range bins {
		if !bin.ok {
			continue
		}
		out = append(out, laneSpan{Start: bin.start, End: bin.end, Score: bin.score, HasScore: bin.hasScore, Speaker: bin.speaker})
	}
	return out
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func laneMark(duration, start, end float64, color, label string) (AudioLaneMark, bool) {
	if duration <= 0 || !(end > start) {
		return AudioLaneMark{}, false
	}
	if end <= 0 || start >= duration {
		return AudioLaneMark{}, false
	}
	if start < 0 {
		start = 0
	}
	if end > duration {
		end = duration
	}
	if !(end > start) {
		return AudioLaneMark{}, false
	}
	left := start / duration * 100
	width := (end - start) / duration * 100
	if left > 100 {
		return AudioLaneMark{}, false
	}
	title := label + " " + format.Duration(start) + " – " + format.Duration(end)
	style := fmt.Sprintf("left:%.2f%%;width:%.2f%%;min-width:2px;background:%s", left, width, color)
	return AudioLaneMark{Start: start, Title: title, Style: style}, true
}

func audioAnalysisSignals(view AudioAnalysisView) string {
	page := view.Page
	if page < 1 {
		page = 1
	}
	b, err := json.Marshal(map[string]any{
		"audioSpeaker":              view.SelectedSpeaker,
		"audioPage":                 page,
		"audioVisibilitySpeaker":    "",
		"audioVisibilityHidden":     false,
		"audioVisibilityError":      "",
		"audioVisibilitySource":     view.VisibilitySourceFingerprint,
		"audioVisibilityTurnHash":   view.VisibilityTurnHash,
		"audioHiddenOpen":           view.HiddenOpen,
		"speakerVisibilitySaving":   false,
		"identityDirty":             false,
		"identitySpeaker":           view.IdentitySpeaker,
		"identityDisplayName":       view.IdentityDisplayName,
		"identityCreatorID":         view.IdentityCreatorID,
		"identityPersonID":          view.IdentityPersonID,
		"identityPersonColor":       view.IdentityPersonColor,
		"identityWikiTree":          view.IdentityWikiTree,
		"identityWikiSlug":          view.IdentityWikiSlug,
		"identityWikiSelection":     view.IdentityWikiSelection,
		"identityWikiQuery":         "",
		"identitySourceFingerprint": view.SourceFingerprint,
		"identityTurnHash":          view.TurnHash,
		"speakerIdentityError":      view.IdentityError,
		"voiceProfileError":         view.VoiceProfileError,
		"voiceProfileNotice":        "",
		"voiceMatchQueued":          view.MatchQueued,
		"voiceEligibility":          view.IdentityEligibility,
		"voiceEligibilityDirty":     false,
	})
	if err != nil {
		return `{"audioSpeaker":"","audioPage":1}`
	}
	return string(b)
}

func audioSpeakerVisibilityAction(videoID, speaker, sourceFingerprint, turnHash string, hidden bool) string {
	quotedSpeaker, err := json.Marshal(speaker)
	if err != nil {
		quotedSpeaker = []byte(`""`)
	}
	quotedSource, _ := json.Marshal(sourceFingerprint)
	quotedTurnHash, _ := json.Marshal(turnHash)
	return fmt.Sprintf("$audioVisibilitySpeaker = %s; $audioVisibilitySource = %s; $audioVisibilityTurnHash = %s; $audioVisibilityHidden = %t; $speakerVisibilitySaving = true; @post('/api/videos/%s/speaker-visibility?render=1')",
		quotedSpeaker, quotedSource, quotedTurnHash, hidden, url.PathEscape(videoID))
}

func audioIdentityWikiSelection(tree, slug string) string { return tree + "|" + slug }

// audioAnalysisJobCanChange reports an ml job that can still update this panel.
// Terminal and missing results do not.
func audioAnalysisJobCanChange(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "queued", "processing", "retry_wait", "waiting_model", "waiting_assets":
		return true
	default:
		return false
	}
}

// audioAnalysisShouldPoll is true while diarize, audio-event, or voice-reference
// work can still change. A settled page must not keep a timer.
func audioAnalysisShouldPoll(view AudioAnalysisView) bool {
	if view.IngestOpen || view.MatchQueued || audioAnalysisJobCanChange(view.SpeakerStatus) || audioAnalysisJobCanChange(view.AudioStatus) {
		return true
	}
	for _, profile := range view.VoiceProfiles {
		if profile.PendingReferences > 0 {
			return true
		}
	}
	return false
}

func audioAnalysisPollAttrs(view AudioAnalysisView) templ.Attributes {
	if !audioAnalysisShouldPoll(view) {
		return nil
	}
	return templ.Attributes{
		"data-audio-live":                "1",
		"data-on-interval__duration.20s": audioAnalysisRefresh(view.VideoID),
	}
}

func audioAnalysisRefresh(videoID string) string {
	return fmt.Sprintf("if (!document.hidden && $videoPanelTab == 'audio' && !$identityDirty && !$voiceEligibilityDirty) { $voiceMatchQueued = false; $voiceProfileNotice = ''; @get('/api/videos/%s/audio-analysis?render=1&speaker=' + encodeURIComponent($audioSpeaker) + '&page=' + $audioPage + '&identity_speaker=' + encodeURIComponent($identitySpeaker) + '&hidden_open=' + ($audioHiddenOpen ? '1' : '0')) }", url.PathEscape(videoID))
}

func audioAnalysisFilter(videoID string) string {
	return fmt.Sprintf("if (!$identityDirty && !$voiceEligibilityDirty) { $audioPage = 1; @get('/api/videos/%s/audio-analysis?render=1&speaker=' + encodeURIComponent($audioSpeaker) + '&page=1&identity_speaker=' + encodeURIComponent($identitySpeaker) + '&hidden_open=' + ($audioHiddenOpen ? '1' : '0')) }", url.PathEscape(videoID))
}

func audioAnalysisPage(videoID string, page int) string {
	if page < 1 {
		page = 1
	}
	return fmt.Sprintf("if (!$identityDirty && !$voiceEligibilityDirty) { $audioPage = %d; @get('/api/videos/%s/audio-analysis?render=1&speaker=' + encodeURIComponent($audioSpeaker) + '&page=%d&identity_speaker=' + encodeURIComponent($identitySpeaker)) }", page, url.PathEscape(videoID), page)
}

func audioIdentitySelect(videoID string) string {
	return fmt.Sprintf("$identityDirty = false; $voiceEligibilityDirty = false; $identityWikiQuery = ''; $identityEditorOpen = false; $identityDetailsOpen = false; @get('/api/videos/%s/audio-analysis?render=1&speaker=' + encodeURIComponent($audioSpeaker) + '&page=' + $audioPage + '&identity_speaker=' + encodeURIComponent($identitySpeaker) + '&identity_switch=1')", url.PathEscape(videoID))
}

func audioIdentityOpen(videoID, speaker string) string {
	quoted := strconv.Quote(speaker)
	return fmt.Sprintf("if (!$identityDirty) { $identitySpeaker = %s; $audioSpeaker = %s; $audioPage = 1; $voiceEligibilityDirty = false; $identityEditorOpen = true; $identityDetailsOpen = false; $identityWikiQuery = ''; @get('/api/videos/%s/audio-analysis?render=1&speaker=' + encodeURIComponent($audioSpeaker) + '&page=1&identity_speaker=' + encodeURIComponent($identitySpeaker) + '&identity_switch=1') }", quoted, quoted, url.PathEscape(videoID))
}

func audioIdentityWikiSearch(videoID string) string {
	return fmt.Sprintf("$identityDirty = true; @get('/api/videos/%s/speaker-identity-wiki-options?render=1&q=' + encodeURIComponent($identityWikiQuery) + '&selected_tree=' + encodeURIComponent($identityWikiTree) + '&selected_slug=' + encodeURIComponent($identityWikiSlug))", url.PathEscape(videoID))
}

func speakerIdentityDialogLoad(videoID string) string {
	return fmt.Sprintf("@get('/api/videos/%s/speaker-identity-dialog?render=1&speaker=' + encodeURIComponent($speakerIdentityKey) + '&ticket=' + encodeURIComponent($speakerIdentityTicket))", url.PathEscape(videoID))
}

func speakerIdentityDialogSave(videoID string) string {
	return fmt.Sprintf("@post('/api/videos/%s/speaker-identities?render=1&dialog=1', {payload: {speaker: $identitySpeaker, display_name: $identityDisplayName, person_id: $identityPersonID, voice_eligibility: $voiceEligibility, person_color: $identityPersonColor, wiki_tree: $identityWikiTree, wiki_slug: $identityWikiSlug, source_fingerprint: $identitySourceFingerprint, turn_hash: $identityTurnHash}})", url.PathEscape(videoID))
}

func speakerIdentityDialogCreate(videoID string) string {
	return fmt.Sprintf("@post('/api/videos/%s/speaker-identities/people?render=1', {payload: {name: $identityNewPerson, voice_eligibility: $identityPersonID === '' && $voiceEligibilityDirty ? $voiceEligibility : 'skip', speaker: $identitySpeaker, display_name: $identityDisplayName, person_color: $identityPersonColor, wiki_tree: $identityWikiTree, wiki_slug: $identityWikiSlug, source_fingerprint: $identitySourceFingerprint, turn_hash: $identityTurnHash}})", url.PathEscape(videoID))
}

func speakerIdentityDialogCreateKey(videoID string) string {
	return "if (evt.key === 'Enter') { evt.preventDefault(); " + speakerIdentityDialogCreate(videoID) + " }"
}

func speakerIdentityDialogWikiSearch(videoID string) string {
	return fmt.Sprintf("$identityDirty = true; @get('/api/videos/%s/speaker-identity-wiki-options?render=1&surface=dialog&q=' + encodeURIComponent($identityWikiQuery) + '&selected_tree=' + encodeURIComponent($identityWikiTree) + '&selected_slug=' + encodeURIComponent($identityWikiSlug))", url.PathEscape(videoID))
}

func speakerIdentityDialogPersonChange(videoID string) string {
	return fmt.Sprintf("$identityDirty = true; $voiceEligibility = ''; $voiceEligibilityDirty = false; const opt = evt.target.selectedOptions && evt.target.selectedOptions[0]; const rawTree = (opt && opt.dataset.wikiTree) || ''; const rawSlug = (opt && opt.dataset.wikiSlug) || ''; const color = (opt && opt.dataset.color) || ''; const tree = (rawTree && rawSlug) ? rawTree : ''; const slug = (rawTree && rawSlug) ? rawSlug : ''; $identityWikiTree = tree; $identityWikiSlug = slug; $identityWikiSelection = (tree && slug) ? (tree + '|' + slug) : '|'; $identityPersonColor = color; @get('/api/videos/%s/speaker-identity-wiki-options?render=1&surface=dialog&person_id=' + encodeURIComponent($identityPersonID) + '&selected_tree=' + encodeURIComponent($identityWikiTree) + '&selected_slug=' + encodeURIComponent($identityWikiSlug))", url.PathEscape(videoID))
}

func speakerIdentityAnalysisRefresh(videoID string) string {
	return fmt.Sprintf("if ($videoPanelTab == 'audio' && $speakerIdentityRev != $speakerIdentitySeen) { $speakerIdentitySeen = $speakerIdentityRev; @get('/api/videos/%s/audio-analysis?render=1', {filterSignals:{exclude:/.*/}}) }", url.PathEscape(videoID))
}

func audioIdentityPersonChange(videoID string) string {
	return fmt.Sprintf("$identityDirty = true; $voiceEligibility = ''; $voiceEligibilityDirty = false; const opt = evt.target.selectedOptions && evt.target.selectedOptions[0]; const rawTree = (opt && opt.dataset.wikiTree) || ''; const rawSlug = (opt && opt.dataset.wikiSlug) || ''; const color = (opt && opt.dataset.color) || ''; const tree = (rawTree && rawSlug) ? rawTree : ''; const slug = (rawTree && rawSlug) ? rawSlug : ''; $identityWikiTree = tree; $identityWikiSlug = slug; $identityWikiSelection = (tree && slug) ? (tree + '|' + slug) : '|'; $identityPersonColor = color; @get('/api/videos/%s/speaker-identity-wiki-options?render=1&person_id=' + encodeURIComponent($identityPersonID) + '&selected_tree=' + encodeURIComponent($identityWikiTree) + '&selected_slug=' + encodeURIComponent($identityWikiSlug))", url.PathEscape(videoID))
}

func audioIdentitySave(videoID string) string {
	return fmt.Sprintf("@post('/api/videos/%s/speaker-identities?render=1', {payload: {speaker: $identitySpeaker, display_name: $identityDisplayName, person_id: $identityPersonID, voice_eligibility: $voiceEligibility, person_color: $identityPersonColor, wiki_tree: $identityWikiTree, wiki_slug: $identityWikiSlug, source_fingerprint: $identitySourceFingerprint, turn_hash: $identityTurnHash}})", url.PathEscape(videoID))
}

func audioIdentityUnlink(videoID, speaker string) string {
	return fmt.Sprintf("@post('/api/videos/%s/speaker-identities/unlink?render=1', {payload: {speaker_label: %s}})", url.PathEscape(videoID), strconv.Quote(speaker))
}

func speakerChipLinked(badge components.SpeakerBadge) bool {
	if strings.TrimSpace(badge.PersonID) != "" || badge.IsVoiceMatch {
		return true
	}
	if strings.TrimSpace(badge.CreatorURL) != "" || strings.TrimSpace(badge.WikiURL) != "" {
		return true
	}
	name := strings.TrimSpace(badge.DisplayName)
	return name != "" && !strings.EqualFold(name, strings.TrimSpace(badge.Speaker))
}

func speakerChip(view AudioAnalysisView, label string, badge components.SpeakerBadge) components.SpeakerBadge {
	if view.CanEdit && speakerChipLinked(badge) {
		badge.UnlinkAction = audioIdentityUnlink(view.VideoID, label)
	}
	return badge
}

func audioVoiceEnroll(videoID string) string {
	return fmt.Sprintf("@post('/api/videos/%s/voice-profile/enroll?render=1')", url.PathEscape(videoID))
}

func audioVoiceProfileToggle(videoID string, enabled bool) string {
	return fmt.Sprintf("$voiceEnabled = %t; @post('/api/videos/%s/voice-profile/enabled?render=1')", enabled, url.PathEscape(videoID))
}

func audioVoiceMatch(videoID string) string {
	// The panel does not learn about voice_match rows, and this click does not
	// re-render it. Watch from the click for at most 30 minutes. A settled page
	// has no interval until this runs, and a hidden document does not fetch.
	id := strconv.Quote(videoID)
	path := url.PathEscape(videoID)
	return fmt.Sprintf("$voiceMatchQueued = true; @post('/api/videos/%s/voice-match?render=1'); (() => { const id = %s; const watch = window.__rewindAudioWatch || (window.__rewindAudioWatch = {}); const stop = () => { clearInterval(watch[id]); delete watch[id]; }; if (watch[id]) clearInterval(watch[id]); const until = Date.now() + 30 * 60 * 1000; watch[id] = setInterval(() => { const root = document.getElementById('video-audio-analysis'); if (!root || root.dataset.videoId !== id || Date.now() > until) { stop(); return; } if (document.hidden || $videoPanelTab != 'audio' || $identityDirty || $voiceEligibilityDirty || root.dataset.audioLive === '1') return; $voiceMatchQueued = false; $voiceProfileNotice = ''; @get('/api/videos/%s/audio-analysis?render=1&speaker=' + encodeURIComponent($audioSpeaker) + '&page=' + $audioPage + '&identity_speaker=' + encodeURIComponent($identitySpeaker)); }, 20000); if (!watch['c:' + id]) { watch['c:' + id] = true; const page = window.RewindPage; if (page && page.scope && page.scope.cleanup) page.scope.cleanup(stop); } })()", path, id, path)
}

func audioAnalysisStatusLabel(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "succeeded":
		return "READY"
	case "missing":
		return "MISSING"
	case "stale":
		return "STALE"
	case "invalid":
		return "INVALID"
	case "unverified":
		return "UNVERIFIED"
	case "queued":
		return "QUEUED"
	case "processing":
		return "RUNNING"
	case "retry_wait":
		return "RETRYING"
	case "waiting_model", "waiting_assets":
		return "WAITING"
	case "failed":
		return "FAILED"
	default:
		if status == "" {
			return "UNKNOWN"
		}
		return strings.ToUpper(status)
	}
}

func audioAnalysisStatusClass(status string) string {
	base := "inline-flex border px-2 py-0.5 font-mono text-xs "
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "succeeded":
		return base + "border-emerald-300/30 text-emerald-200"
	case "stale", "unverified":
		return base + "border-amber-300/40 text-amber-200"
	case "invalid", "failed":
		return base + "border-red-300/40 text-red-200"
	case "queued", "processing", "retry_wait", "waiting_model", "waiting_assets":
		return base + "border-cyan-300/40 text-cyan-100"
	default:
		return base + "border-white/20 text-white/60"
	}
}

func audioAnalysisIssue(status, detail, missing string) string {
	if strings.TrimSpace(detail) != "" {
		return detail
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "missing":
		return missing
	case "stale":
		return "Stored results do not match the current source or analysis settings."
	case "unverified":
		return "The source identity could not be verified; current results are unknown."
	case "invalid":
		return "The stored analysis is invalid and cannot be displayed as current."
	case "queued":
		return "Queued. It runs on its own."
	case "processing":
		return "Running."
	case "retry_wait":
		return "Waiting to retry."
	case "waiting_model":
		return "Waiting for the analysis model."
	case "waiting_assets":
		return "Waiting for the video file."
	case "failed":
		return "The last attempt failed."
	default:
		return "Analysis status is unavailable."
	}
}

func audioAnalysisHasIssue(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "missing", "stale", "invalid", "unverified", "failed", "queued", "processing", "retry_wait", "waiting_model", "waiting_assets":
		return true
	default:
		return false
	}
}

func audioSpeakerLabel(label string) string {
	if strings.EqualFold(strings.TrimSpace(label), "anonymous") {
		return "Anonymous"
	}
	return label
}

func (view AudioAnalysisView) speakerLabel(speaker string) string {
	if identity, ok := view.Identities[speaker]; ok {
		if displayName := strings.TrimSpace(identity.DisplayName); displayName != "" {
			return displayName
		}
	}
	return audioSpeakerLabel(speaker)
}

func audioScore(value float64) string {
	return fmt.Sprintf("%.0f%%", value*100)
}

func audioEventLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "laughter":
		return "Laughter"
	case "applause":
		return "Applause"
	case "speech":
		return "Speech"
	case "music":
		return "Music"
	default:
		return kind
	}
}

func audioDetectorLabel(digest string) string {
	if strings.TrimSpace(digest) == "" {
		return ""
	}
	// YAMNet is the only supported audio-event detector; do not expose its content digest as a model name.
	return "YAMNet"
}

// Speech/music intervals guide processing; the reaction UI shows laughter/applause.
func audioReactionEvent(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "laughter", "applause":
		return true
	default:
		return false
	}
}

func audioReactionEvents(events []AudioSoundEvent) []AudioSoundEvent {
	var reactions []AudioSoundEvent
	for _, event := range events {
		if audioReactionEvent(event.Kind) {
			reactions = append(reactions, event)
		}
	}
	return reactions
}
