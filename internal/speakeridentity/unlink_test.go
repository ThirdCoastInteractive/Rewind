package speakeridentity

import (
	"strings"
	"testing"
)

func TestUnlinkThenGetVideoSpeakersShowsLabelUnassigned(t *testing.T) {
	const videoA = "11111111-1111-1111-1111-111111111111"
	const videoB = "22222222-2222-2222-2222-222222222222"
	rows := []SpeakerLink{
		{VideoID: videoA, Speaker: "speaker_2", PersonID: "sam", PersonName: "Sam", Kind: LinkMapping},
		{VideoID: videoA, Speaker: "speaker_2", PersonID: "sam", PersonName: "Sam", Kind: LinkProposal},
		{VideoID: videoA, Speaker: "speaker_2", PersonID: "sam", PersonName: "Sam", Kind: LinkAuto},
		{VideoID: videoA, Speaker: "speaker_0", PersonID: "ppp", PersonName: "PPP", Kind: LinkMapping},
		{VideoID: videoB, Speaker: "speaker_2", PersonID: "sam", PersonName: "Sam", Kind: LinkMapping},
		{VideoID: videoB, Speaker: "speaker_2", PersonID: "sam", PersonName: "Sam", Kind: LinkProposal},
	}
	labelsA := []string{"speaker_0", "speaker_2"}
	labelsB := []string{"speaker_2"}

	kept, dry := ApplyUnlink(rows, videoA, "speaker_2", true)
	if dry.Wrote || dry.MappingsDeleted != 1 || dry.ProposalsDeleted != 1 || dry.AutoMatchesDeleted != 1 {
		t.Fatalf("dry run plan %+v", dry)
	}
	if dry.PersonID != "sam" || dry.Person != "Sam" {
		t.Fatalf("dry run person %+v", dry)
	}
	if speakers := GetVideoSpeakers(kept, videoA, labelsA); assignment(t, speakers, "speaker_2") != "assigned" {
		t.Fatalf("dry_run changed speaker_2: %+v", speakers)
	}
	if len(kept) != len(rows) {
		t.Fatalf("dry_run dropped rows: %d", len(kept))
	}

	kept, wrote := ApplyUnlink(rows, videoA, "speaker_2", false)
	if !wrote.Wrote || wrote.DryRun {
		t.Fatalf("write plan %+v", wrote)
	}
	// get_video_speakers: this video's speaker_2 is unassigned. speaker_0 stays.
	speakers := GetVideoSpeakers(kept, videoA, labelsA)
	if assignment(t, speakers, "speaker_2") != "unassigned" {
		t.Fatalf("speaker_2 still assigned: %+v", speakers)
	}
	if got := speakerByLabel(speakers, "speaker_2"); got.Assigned || got.PersonID != "" || got.Person != "" {
		t.Fatalf("unassigned label still names someone: %+v", got)
	}
	if assignment(t, speakers, "speaker_0") != "assigned" || speakerByLabel(speakers, "speaker_0").Person != "PPP" {
		t.Fatalf("other label changed: %+v", speakers)
	}
	other := GetVideoSpeakers(kept, videoB, labelsB)
	if assignment(t, other, "speaker_2") != "assigned" || speakerByLabel(other, "speaker_2").Person != "Sam" {
		t.Fatalf("other video changed: %+v", other)
	}
	for _, row := range kept {
		if row.VideoID == videoA && sameSpeakerLabel(row.Speaker, "speaker_2") {
			t.Fatalf("derived row remained on this video: %+v", row)
		}
	}
}

func TestUnlinkSQLStaysOnOneVideo(t *testing.T) {
	for _, query := range []string{
		listSpeakerMappingsSQL, listSpeakerProposalsSQL, listSpeakerAutoMatchesSQL,
		deleteSpeakerMappingSQL, deleteSpeakerProposalSQL, deleteSpeakerAutoMatchSQL,
	} {
		if !strings.Contains(query, "video_id = $1") || strings.Contains(query, "video_id !=") {
			t.Fatalf("query is not limited to one video:\n%s", query)
		}
	}
	for _, query := range []string{deleteSpeakerMappingSQL, deleteSpeakerProposalSQL, deleteSpeakerAutoMatchSQL} {
		if !strings.Contains(query, "speaker") || !strings.Contains(query, "$2") {
			t.Fatalf("delete is not limited to one label:\n%s", query)
		}
		if !strings.HasPrefix(strings.TrimSpace(query), "DELETE FROM") {
			t.Fatalf("not a delete:\n%s", query)
		}
	}
}

func assignment(t *testing.T, speakers []VideoSpeaker, label string) string {
	t.Helper()
	got := speakerByLabel(speakers, label)
	if got.Speaker == "" {
		t.Fatalf("get_video_speakers missing %s: %+v", label, speakers)
	}
	return got.Assignment
}

func speakerByLabel(speakers []VideoSpeaker, label string) VideoSpeaker {
	for _, speaker := range speakers {
		if sameSpeakerLabel(speaker.Speaker, label) {
			return speaker
		}
	}
	return VideoSpeaker{}
}
