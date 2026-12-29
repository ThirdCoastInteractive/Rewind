package voicematch

import (
	"encoding/json"
	"github.com/jackc/pgx/v5/pgtype"
	"strings"
	"testing"
)

func TestMetadataEvidenceKeepsGlobalAcousticGates(t *testing.T) {
	host := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	guest := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	scores := []candidateScore{{profileID: host, personID: host, score: .90}, {profileID: guest, personID: guest, score: .99}}
	decision := describeDecision("speaker_0", scores, map[string]bool{host.String(): true})
	if decision.Reason != "ambiguous" || decision.Margin == nil || *decision.Margin >= minimumMargin || len(decision.LinkedCandidates) != 1 || decision.LinkedCandidates[0].ProfileID != host.String() {
		t.Fatalf("wrong evidence %+v", decision)
	}
	if _, ok := preferHostMatch(scores[:1], scores); ok {
		t.Fatal("host metadata erased stronger competing voice")
	}
	scores[0].score = .86
	match, ok := preferHostMatch(scores[:1], scores)
	if !ok || match.profileID != guest || match.score != .99 {
		t.Fatal("clear guest did not win")
	}
	scores[1].score = .84
	scores = scores[1:]
	if d := describeDecision("speaker_1", scores, map[string]bool{guest.String(): true}); d.Reason != "below_score_threshold" {
		t.Fatalf("metadata lowered score gate: %+v", d)
	}
}
func TestVoiceDecisionEvidenceIsBoundedAndContainsNoVectors(t *testing.T) {
	var evidence DecisionEvidence
	for n := 0; n < 80; n++ {
		evidence.add(SpeakerDecision{Speaker: "speaker", Reason: "no_usable_target_embedding"})
	}
	if len(evidence.Decisions) != maxDecisionSpeakers || !evidence.Truncated {
		t.Fatalf("unbounded decisions %+v", evidence)
	}
	scores := []candidateScore{}
	metadata := map[string]bool{}
	for n := 0; n < 30; n++ {
		id := pgtype.UUID{Bytes: [16]byte{byte(n + 1)}, Valid: true}
		scores = append(scores, candidateScore{profileID: id, personID: id, score: 1 - float64(n)/100})
		metadata[id.String()] = true
	}
	decision := describeDecision("speaker", scores, metadata)
	if len(decision.Candidates) != maxDecisionCandidates || len(decision.LinkedCandidates) != maxDecisionCandidates {
		t.Fatal("unbounded candidates")
	}
	raw, _ := json.Marshal(decision)
	if strings.Contains(string(raw), "vector") {
		t.Fatal("voice vectors leaked into decision evidence")
	}
}
