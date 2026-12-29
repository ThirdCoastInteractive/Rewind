package templates

import (
	"encoding/base64"
	"strconv"
	"strings"
)

// PersonBatchMergeSnapshot records the name and revision shown for a participant.
type PersonBatchMergeSnapshot struct {
	ID       string
	Name     string
	Revision int32
}

// PersonBatchMergeSummary describes the records that a reviewed batch merge affects.
type PersonBatchMergeSummary struct {
	KeeperID, KeeperName                                                                       string
	SourceIDs                                                                                  []string
	SourceNames                                                                                []string
	Snapshots                                                                                  []PersonBatchMergeSnapshot
	DryRun                                                                                     bool
	Aliases, Shows, Identities, FaceAssignments, VoiceReferences, WikiPages, AffectedVideos    int64
	ProfileConflicts, ReferenceConflicts, MatchConflicts, ProposalConflicts, CampaignConflicts int64
}

// PersonBatchMergeView contains only people visible in the current directory context.
type PersonBatchMergeView struct {
	People      []PersonDirectory
	SelectedIDs []string
	KeeperID    string
	Summary     *PersonBatchMergeSummary
	Error       string
	Notice      string
}

func batchMergeSelected(ids []string, id string) bool {
	for _, selected := range ids {
		if selected == id {
			return true
		}
	}
	return false
}

func batchMergeSourceNames(names []string) string { return strings.Join(names, ", ") }

func batchMergeInitial(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "?"
	}
	return strings.ToUpper(string([]rune(name)[0]))
}

func batchMergeSnapshotValue(snapshot PersonBatchMergeSnapshot) string {
	return snapshot.ID + ":" + strconv.FormatInt(int64(snapshot.Revision), 10) + ":" + base64.RawURLEncoding.EncodeToString([]byte(snapshot.Name))
}
