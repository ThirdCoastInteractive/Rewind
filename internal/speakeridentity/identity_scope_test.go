package speakeridentity

import (
	"os"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/analysistimeline"
)

func TestSpeakerLabelNameDoesNotCrossVideos(t *testing.T) {
	turnsA := []analysistimeline.Turn{{Start: 0, End: 4, Speaker: "speaker_3"}, {Start: 4, End: 8, Speaker: "speaker_4"}}
	turnsB := []analysistimeline.Turn{
		{Start: 0, End: 2, Speaker: "speaker_3"},
		{Start: 2, End: 4, Speaker: "speaker_4"},
		{Start: 4, End: 6, Speaker: "speaker_7"},
		{Start: 6, End: 9, Speaker: "speaker_1"},
	}
	tags := []speakerTag{
		{VideoID: "video-a", SourceFingerprint: "fp-a", TurnHash: "hash-a", Speaker: "speaker_3", Manual: true, Identity: Identity{Speaker: "speaker_3", DisplayName: "PPP"}},
		{VideoID: "video-a", SourceFingerprint: "fp-a", TurnHash: "hash-a", Speaker: "speaker_4", Manual: true, Identity: Identity{Speaker: "speaker_4", DisplayName: "Warski"}},
		{VideoID: "video-b", SourceFingerprint: "fp-b", TurnHash: "hash-b", Speaker: "speaker_7", Manual: true, Identity: Identity{Speaker: "speaker_7", DisplayName: "PPP"}},
		{VideoID: "video-b", SourceFingerprint: "fp-b", TurnHash: "hash-b", Speaker: "speaker_4", Manual: true, Identity: Identity{Speaker: "speaker_4", DisplayName: "DSP"}},
		{VideoID: "video-b", SourceFingerprint: "fp-b", TurnHash: "hash-b", Speaker: "speaker_1", Manual: true, Identity: Identity{Speaker: "speaker_1", DisplayName: "DSP"}},
		{VideoID: "video-a", SourceFingerprint: "fp-b", TurnHash: "hash-b", Speaker: "speaker_3", Manual: true, Identity: Identity{Speaker: "speaker_3", DisplayName: "PPP"}},
		{VideoID: "video-b", SourceFingerprint: "fp-a", TurnHash: "hash-a", Speaker: "speaker_3", Manual: true, Identity: Identity{Speaker: "speaker_3", DisplayName: "PPP"}},
		{VideoID: "video-b", SourceFingerprint: "fp-b", TurnHash: "hash-old", Speaker: "speaker_3", Manual: true, Identity: Identity{Speaker: "speaker_3", DisplayName: "PPP"}},
		{VideoID: "video-a", SourceFingerprint: "fp-a", TurnHash: "hash-a", Speaker: "speaker_3", Identity: Identity{Speaker: "speaker_3", DisplayName: "PPP", IsAuto: true}},
	}
	got := identitiesForVideo("video-b", "fp-b", "hash-b", turnsB, tags)
	if _, ok := got["speaker_3"]; ok {
		t.Fatalf("untagged speaker_3 on video B borrowed %q from another video's speaker_3", got["speaker_3"].DisplayName)
	}
	if got["speaker_7"].DisplayName != "PPP" || got["speaker_4"].DisplayName != "DSP" || got["speaker_1"].DisplayName != "DSP" {
		t.Fatalf("video B local tags = %#v", got)
	}
	if label := (State{Identities: got, Turns: turnsB}).Label("speaker_3"); label.DisplayName != "speaker_3" || label.IsAuto {
		t.Fatalf("untagged label = %#v, want the raw diarization label", label)
	}
	videoA := identitiesForVideo("video-a", "fp-a", "hash-a", turnsA, tags)
	if videoA["speaker_3"].DisplayName != "PPP" || videoA["speaker_3"].IsAuto {
		t.Fatalf("video A manual tag = %#v", videoA["speaker_3"])
	}

	withAuto := append(tags, speakerTag{
		VideoID: "video-b", SourceFingerprint: "fp-b", TurnHash: "hash-b", Speaker: "speaker_3",
		Identity: Identity{Speaker: "speaker_3", DisplayName: "Andy Warski", IsAuto: true, MatchScore: 0.9},
	})
	matched := identitiesForVideo("video-b", "fp-b", "hash-b", turnsB, withAuto)
	if matched["speaker_3"].DisplayName != "Andy Warski" || !matched["speaker_3"].IsAuto {
		t.Fatalf("same-video voice auto-match = %#v", matched["speaker_3"])
	}
	blocked := append(withAuto, speakerTag{
		VideoID: "video-b", SourceFingerprint: "fp-b", TurnHash: "hash-b", Speaker: "speaker_3",
		Manual: true, Cleared: true, Identity: Identity{Speaker: "speaker_3"},
	})
	if _, ok := identitiesForVideo("video-b", "fp-b", "hash-b", turnsB, blocked)["speaker_3"]; ok {
		t.Fatal("cleared manual tag on this video still showed another name")
	}
}

func TestAutoMatchRequiresSpeakerInCurrentTurns(t *testing.T) {
	turns := []analysistimeline.Turn{{Start: 0, End: 2, Speaker: "speaker_0"}}
	tags := []speakerTag{{
		VideoID: "v", SourceFingerprint: "fp", TurnHash: "hash", Speaker: "speaker_9",
		Identity: Identity{Speaker: "speaker_9", IsAuto: true, DisplayName: "Unrelated"},
	}}
	if got := identitiesForVideo("v", "fp", "hash", turns, tags); len(got) != 0 {
		t.Fatalf("auto-match appeared for absent speaker: %#v", got)
	}
}

func TestLoadOnlyReadsThisVideoVersion(t *testing.T) {
	body := goFunc(t, "identity.go", "func Load(")
	for _, name := range []string{"GetSpeakerTurns", "ListVideoSpeakerIdentities", "ListValidVoiceAutoMatches"} {
		if !strings.Contains(body, "q."+name+"(") {
			t.Fatalf("Load no longer reads %s", name)
		}
	}
	if strings.Count(body, "VideoID: videoID") < 2 || !strings.Contains(body, "SourceFingerprint: current.SourceFingerprint") || !strings.Contains(body, "TurnHash: current.TurnHash") {
		t.Fatal("Load queries are not bound to this video's current diarization")
	}
	rest := body
	for _, name := range []string{"GetSpeakerTurns", "ListVideoSpeakerIdentities", "ListValidVoiceAutoMatches"} {
		rest = strings.ReplaceAll(rest, "q."+name+"(", "")
	}
	if strings.Contains(rest, "q.") {
		t.Fatal("Load calls a query other than this video's turns, identities, and voice auto-matches")
	}
	if strings.Contains(body, "video_speaker_identities") {
		t.Fatal("Load embeds its own identity SQL")
	}
}

func TestSpeakerIdentityQueriesStayOnThisVideo(t *testing.T) {
	manualSrc := sqlQuery(t, "../db/sql/queries/speaker_identity_queries.sql", "ListVideoSpeakerIdentities")
	manualExec := sqlConst(t, "../db/speaker_identity_queries.sql_gen.go", "listVideoSpeakerIdentities")
	for _, query := range []string{manualSrc, manualExec} {
		if strings.Count(query, "video_speaker_identities") != 1 {
			t.Fatalf("manual identity lookup reads another video's tags:\n%s", query)
		}
		if strings.Contains(query, "updated_at") {
			t.Fatalf("manual identity lookup picks a latest tag:\n%s", query)
		}
	}
	if !strings.Contains(manualSrc, "i.video_id = sqlc.arg(video_id)") || !strings.Contains(manualSrc, "i.source_fingerprint = sqlc.arg(source_fingerprint)") || !strings.Contains(manualSrc, "i.turn_hash = sqlc.arg(turn_hash)") {
		t.Fatal("ListVideoSpeakerIdentities source is not scoped to video, source fingerprint, and turn hash")
	}
	if !strings.Contains(manualExec, "i.video_id = $1") || !strings.Contains(manualExec, "i.source_fingerprint = $2") || !strings.Contains(manualExec, "i.turn_hash = $3") {
		t.Fatal("executed ListVideoSpeakerIdentities is not scoped to video, source fingerprint, and turn hash")
	}

	autoSrc := sqlQuery(t, "../db/sql/queries/voice_profile_queries.sql", "ListValidVoiceAutoMatches")
	autoExec := sqlConst(t, "../db/voice_profile_queries.sql_gen.go", "listValidVoiceAutoMatches")
	for _, query := range []string{autoSrc, autoExec} {
		if strings.Contains(strings.ReplaceAll(query, "manual.speaker = m.speaker", ""), "speaker = m.speaker") {
			t.Fatalf("voice auto-match display name is joined by the target speaker label:\n%s", query)
		}
		if strings.Contains(query, "source_identity.speaker = m.speaker") {
			t.Fatalf("voice auto-match copies a name from another video's speaker label:\n%s", query)
		}
	}
	if !strings.Contains(autoSrc, "m.video_id = sqlc.arg(video_id)") || !strings.Contains(autoSrc, "m.source_fingerprint = sqlc.arg(source_fingerprint)") || !strings.Contains(autoSrc, "m.turn_hash = sqlc.arg(turn_hash)") {
		t.Fatal("ListValidVoiceAutoMatches source is not limited to this video's auto-match rows")
	}
	if !strings.Contains(autoExec, "m.video_id = $1") || !strings.Contains(autoExec, "m.source_fingerprint = $2") || !strings.Contains(autoExec, "m.turn_hash = $3") {
		t.Fatal("executed ListValidVoiceAutoMatches is not limited to this video's auto-match rows")
	}
	if !strings.Contains(autoExec, "source_identity.video_id = source_ref.video_id") || !strings.Contains(autoExec, "source_identity.speaker = source_ref.speaker") {
		t.Fatal("voice auto-match name is not tied to the enrolled reference's own speaker row")
	}
}

func goFunc(t *testing.T, path, signature string) string {
	t.Helper()
	text := string(readTestFile(t, path))
	start := strings.Index(text, signature)
	if start < 0 {
		t.Fatalf("%s missing %s", path, signature)
	}
	rest := text[start:]
	next := strings.Index(rest[len(signature):], "\nfunc ")
	if next < 0 {
		return rest
	}
	return rest[:len(signature)+next]
}

func sqlQuery(t *testing.T, path, name string) string {
	t.Helper()
	text := string(readTestFile(t, path))
	marker := "-- name: " + name + " "
	start := strings.Index(text, marker)
	if start < 0 {
		t.Fatalf("%s missing %s", path, name)
	}
	rest := text[start+len(marker):]
	if nl := strings.Index(rest, "\n"); nl >= 0 {
		rest = rest[nl+1:]
	}
	if next := strings.Index(rest, "\n-- name: "); next >= 0 {
		rest = rest[:next]
	}
	return rest
}

func sqlConst(t *testing.T, path, name string) string {
	t.Helper()
	text := string(readTestFile(t, path))
	marker := "const " + name + " = `"
	start := strings.Index(text, marker)
	if start < 0 {
		t.Fatalf("%s missing const %s", path, name)
	}
	rest := text[start+len(marker):]
	end := strings.Index(rest, "`")
	if end < 0 {
		t.Fatalf("%s const %s is not closed", path, name)
	}
	return rest[:end]
}

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
