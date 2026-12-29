package voicematch

import (
	"context"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
)

type memoryVideo struct {
	turns  []analysistimeline.Turn
	manual map[string]ManualName
}

type memorySpan struct {
	samples int
	seconds float64
}

type memoryProfile struct {
	id       string
	personID string
	name     string
	version  int
	byVideo  map[string]memorySpan
	vector   []float64
}

type memoryProbe struct {
	vector  []float64
	samples int
	seconds float64
}

// Memory is an in-memory voiceprint catalog for tests and dry runs.
// It uses the same decisions as the database store.
type Memory struct {
	people map[string]string
	shows  map[string]bool
	videos map[string]*memoryVideo
	prints map[string]*memoryProfile
	probes map[string]map[string]memoryProbe
	labels map[string]map[string]string
}

// NewMemory returns an empty catalog.
func NewMemory() *Memory {
	return &Memory{
		people: map[string]string{},
		shows:  map[string]bool{},
		videos: map[string]*memoryVideo{},
		prints: map[string]*memoryProfile{},
		probes: map[string]map[string]memoryProbe{},
		labels: map[string]map[string]string{},
	}
}

// PutPerson records one person. The id is the profile key.
func (m *Memory) PutPerson(id, name string) {
	m.people[strings.ToLower(strings.TrimSpace(id))] = strings.TrimSpace(name)
}

// PutShowCreator records an id that must not receive a voice profile.
func (m *Memory) PutShowCreator(id string) {
	m.shows[strings.ToLower(strings.TrimSpace(id))] = true
}

// PutVideo stores one video's diarized turns and human labels.
// manual is keyed by speaker label. A manual name is never rewritten by enroll or relabel.
func (m *Memory) PutVideo(id string, turns []analysistimeline.Turn, manual map[string]ManualName) {
	copied := append([]analysistimeline.Turn(nil), turns...)
	labels := map[string]ManualName{}
	for speaker, label := range manual {
		labels[strings.TrimSpace(speaker)] = label
	}
	m.videos[strings.ToLower(strings.TrimSpace(id))] = &memoryVideo{turns: copied, manual: labels}
}

// PutProfileEmbedding stores the person's centroid. The profile must already exist.
func (m *Memory) PutProfileEmbedding(personID string, vector []float64) error {
	if !validVector(vector) {
		return ErrInvalidInput
	}
	profile := m.prints[strings.ToLower(strings.TrimSpace(personID))]
	if profile == nil {
		return ErrNoProfile
	}
	profile.vector = append([]float64(nil), vector...)
	return nil
}

// PutSpeakerEmbedding stores one speaker's embedding on one video.
// Sample count and speech seconds are the resemblyzer enrollment minimums.
func (m *Memory) PutSpeakerEmbedding(videoID, speaker string, vector []float64, samples int, seconds float64) error {
	if !validVector(vector) || samples < 0 || mathIsBad(seconds) || seconds < 0 {
		return ErrInvalidInput
	}
	videoID = strings.ToLower(strings.TrimSpace(videoID))
	speaker = strings.TrimSpace(speaker)
	if m.probes[videoID] == nil {
		m.probes[videoID] = map[string]memoryProbe{}
	}
	m.probes[videoID][speaker] = memoryProbe{
		vector:  append([]float64(nil), vector...),
		samples: samples,
		seconds: seconds,
	}
	return nil
}

func mathIsBad(v float64) bool {
	return v != v || v > 1e308 || v < -1e308
}

// Enroll records one person's profile when the speaker span meets the live minimums.
func (m *Memory) Enroll(_ context.Context, in EnrollRequest) (EnrollResult, error) {
	personID := strings.ToLower(strings.TrimSpace(in.PersonID))
	videoID := strings.ToLower(strings.TrimSpace(in.VideoID))
	speaker := strings.TrimSpace(in.Speaker)
	if m.shows[personID] {
		return EnrollResult{}, ErrShowCreator
	}
	name, personFound := m.people[personID]
	video := m.videos[videoID]
	var turns []analysistimeline.Turn
	var manual *ManualName
	if video != nil {
		turns = video.turns
		if label, ok := video.manual[speaker]; ok {
			manual = &label
		}
	}
	samples, seconds, _ := MeasureSpeaker(turns, speaker)
	if in.SampleSpans != nil || in.AssembleFragments {
		if manual == nil || !sameID(manual.PersonID, personID) {
			return EnrollResult{}, ErrIneligible
		}
		if m.prints[personID] == nil {
			return EnrollResult{}, ErrNoProfile
		}
		curated, err := measureSelection(turns, speaker, in.SampleSpans, in.AssembleFragments)
		if err != nil {
			return EnrollResult{}, err
		}
		samples, seconds = len(in.SampleSpans), curated
	}
	status, err := DecideEnroll(EnrollFacts{
		ShowCreator:    m.shows[personID],
		PersonFound:    personFound,
		VideoFound:     video != nil,
		TurnsAvailable: video != nil,
		SpeakerFound:   samples > 0,
		Manual:         manual,
		PersonID:       personID,
		SampleCount:    samples,
		SpeechSeconds:  seconds,
		DryRun:         in.DryRun,
	})
	if err != nil {
		return EnrollResult{}, err
	}
	result := enrollResult(status, in.DryRun, personID, name, samples, seconds)
	if in.SampleSpans != nil || in.AssembleFragments {
		result.MinimumSpeechSeconds = MinimumEnrollmentSpeechSeconds
	}
	if status == StatusPartial {
		return result, nil
	}
	existing := m.prints[personID]
	version := 1
	videos := []string{videoID}
	if existing != nil {
		version = existing.version
		videos = existing.videoIDs()
		if !containsID(videos, videoID) {
			version++
			videos = append(videos, videoID)
		}
		result.VoiceprintID = existing.id
	}
	result.Version = version
	result.Videos = sortedIDs(videos)
	if status != StatusEnrolled {
		return result, nil
	}
	if existing == nil {
		existing = &memoryProfile{
			id:       uuid.NewString(),
			personID: personID,
			name:     name,
			byVideo:  map[string]memorySpan{},
		}
		m.prints[personID] = existing
	}
	existing.version = version
	existing.name = name
	if existing.byVideo == nil {
		existing.byVideo = map[string]memorySpan{}
	}
	existing.byVideo[videoID] = memorySpan{samples: samples, seconds: seconds}
	result.VoiceprintID = existing.id
	result.Videos = existing.videoIDs()
	return result, nil
}

// List returns voiceprints, optionally for one person. An empty list is fine.
func (m *Memory) List(_ context.Context, personID string) ([]Voiceprint, error) {
	personID = strings.ToLower(strings.TrimSpace(personID))
	out := []Voiceprint{}
	for id, profile := range m.prints {
		if personID != "" && id != personID {
			continue
		}
		out = append(out, profile.view())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].PersonID < out[j].PersonID
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Relabel scores one speaker on one video. It never writes another video and
// never replaces a manual name.
func (m *Memory) Relabel(_ context.Context, in RelabelRequest) (RelabelResult, error) {
	personID := strings.ToLower(strings.TrimSpace(in.PersonID))
	videoID := strings.ToLower(strings.TrimSpace(in.VideoID))
	speaker := strings.TrimSpace(in.Speaker)
	personFound := personID == ""
	if personID != "" {
		_, personFound = m.people[personID]
		if m.shows[personID] {
			personFound = false
		}
	}
	video := m.videos[videoID]
	_, seconds, spans := 0, 0.0, []SpeechTurn{}
	manual := false
	if video != nil {
		_, seconds, spans = MeasureSpeaker(video.turns, speaker)
		_, manual = video.manual[speaker]
		_ = seconds
	}
	ready, reason, scores := m.scoreSpeaker(videoID, speaker)
	result, err := DecideRelabel(RelabelFacts{
		VideoFound:     video != nil,
		PersonFound:    personFound,
		SpeakerFound:   len(spans) > 0,
		Manual:         manual,
		EmbeddingReady: ready,
		PartialReason:  reason,
		PersonID:       personID,
		VideoID:        videoID,
		Speaker:        speaker,
		DryRun:         in.DryRun,
		Turns:          spans,
		Scores:         scores,
	})
	if err != nil {
		return RelabelResult{}, err
	}
	if result.Stored {
		if m.labels[videoID] == nil {
			m.labels[videoID] = map[string]string{}
		}
		m.labels[videoID][speaker] = personID
	}
	return result, nil
}

func (m *Memory) scoreSpeaker(videoID, speaker string) (bool, string, []personScore) {
	probe, ok := m.probes[videoID][speaker]
	if !ok || !validVector(probe.vector) {
		return false, embeddingMissing, nil
	}
	if probe.samples < minimumSamples || probe.seconds < minimumSpeechSeconds {
		return false, embeddingTooShort, nil
	}
	var scores []personScore
	for personID, profile := range m.prints {
		if profile.samples() < minimumSamples || profile.seconds() < minimumSpeechSeconds {
			continue
		}
		// A profile enrolled only on this video cannot match itself.
		if _, onlyHere := profile.byVideo[videoID]; onlyHere && len(profile.byVideo) == 1 {
			continue
		}
		if !validVector(profile.vector) {
			continue
		}
		score, good := cosine(probe.vector, profile.vector)
		if !good {
			continue
		}
		profileID, err := parseID(profile.id)
		if err != nil {
			continue
		}
		scores = append(scores, personScore{
			personID:  personID,
			name:      profile.name,
			profileID: profileID,
			score:     score,
		})
	}
	return true, "", scores
}

func (m *Memory) assignment(videoID, speaker string) string {
	return m.labels[strings.ToLower(strings.TrimSpace(videoID))][strings.TrimSpace(speaker)]
}

func (m *Memory) manualPerson(videoID, speaker string) (ManualName, bool) {
	video := m.videos[strings.ToLower(strings.TrimSpace(videoID))]
	if video == nil {
		return ManualName{}, false
	}
	label, ok := video.manual[strings.TrimSpace(speaker)]
	return label, ok
}

func (p *memoryProfile) samples() int {
	total := 0
	for _, span := range p.byVideo {
		total += span.samples
	}
	return total
}

func (p *memoryProfile) seconds() float64 {
	total := 0.0
	for _, span := range p.byVideo {
		total += span.seconds
	}
	return total
}

func (p *memoryProfile) videoIDs() []string {
	out := make([]string, 0, len(p.byVideo))
	for id := range p.byVideo {
		out = append(out, id)
	}
	return sortedIDs(out)
}

func (p *memoryProfile) view() Voiceprint {
	return Voiceprint{
		ID:            p.id,
		PersonID:      p.personID,
		Name:          p.name,
		Model:         Model,
		SampleCount:   p.samples(),
		SpeechSeconds: p.seconds(),
		Videos:        p.videoIDs(),
		Version:       p.version,
	}
}

func enrollResult(status string, dryRun bool, personID, name string, samples int, seconds float64) EnrollResult {
	return EnrollResult{
		Status:               status,
		DryRun:               dryRun,
		PersonID:             personID,
		Name:                 name,
		Model:                Model,
		SampleCount:          samples,
		SpeechSeconds:        seconds,
		MinimumSamples:       minimumSamples,
		MinimumSpeechSeconds: minimumSpeechSeconds,
		Videos:               []string{},
	}
}

func containsID(ids []string, id string) bool {
	for _, existing := range ids {
		if existing == id {
			return true
		}
	}
	return false
}

func sortedIDs(ids []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func parseID(s string) (pgtype.UUID, error) {
	parsed, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return pgtype.UUID{}, ErrInvalidInput
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, nil
}

func idString(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}
