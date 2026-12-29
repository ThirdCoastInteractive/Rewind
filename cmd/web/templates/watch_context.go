package templates

import (
	"encoding/json"
	"fmt"
	"sort"

	"thirdcoast.systems/rewind/internal/db"
)

func contextListStatus(rows []*db.ListContextWindowsForVideoRow) string {
	var windows, shorts int
	for _, row := range rows {
		if row == nil {
			continue
		}
		if row.Kind == "short" {
			shorts++
			continue
		}
		windows++
	}
	if shorts == 0 {
		return fmt.Sprintf("%d context windows", windows)
	}
	return fmt.Sprintf("%d context windows · %d shorts", windows, shorts)
}

func contextShortBelongsTo(sh, parent *db.ListContextWindowsForVideoRow) bool {
	return sh != nil && parent != nil && sh.Kind == "short" && sh.ParentID.Valid && sh.ParentID.Bytes == parent.ID.Bytes
}

type clipJudgmentCard struct {
	Type         string
	Standalone   float64
	LaughSeconds float64
}

func clipJudgmentCardFor(judgments, features []byte) clipJudgmentCard {
	var card clipJudgmentCard
	var result struct {
		Answers map[string]struct {
			Score  float64 `json:"score"`
			Choice string  `json:"choice"`
		} `json:"answers"`
	}
	var audio struct {
		LaughSeconds float64 `json:"laugh_seconds"`
	}
	_ = json.Unmarshal(judgments, &result)
	_ = json.Unmarshal(features, &audio)
	card.Type = result.Answers["primary_type"].Choice
	card.Standalone = result.Answers["standalone"].Score
	card.LaughSeconds = audio.LaughSeconds
	return card
}

func contextShortsForParent(rows []*db.ListContextWindowsForVideoRow, parent *db.ListContextWindowsForVideoRow) []*db.ListContextWindowsForVideoRow {
	shorts := make([]*db.ListContextWindowsForVideoRow, 0)
	for _, row := range rows {
		if contextShortBelongsTo(row, parent) {
			shorts = append(shorts, row)
		}
	}
	sort.SliceStable(shorts, func(i, j int) bool {
		if shorts[i].ClipJudgmentRank != shorts[j].ClipJudgmentRank {
			return shorts[i].ClipJudgmentRank > shorts[j].ClipJudgmentRank
		}
		return shorts[i].StartTs < shorts[j].StartTs
	})
	return shorts
}
