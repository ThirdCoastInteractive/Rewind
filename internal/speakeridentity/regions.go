package speakeridentity

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
)

// LoadForTranscript projects temporary acoustic evidence onto a copy. The
// identity editor and enrollment pipeline always operate on original turns.
func LoadForTranscript(ctx context.Context, q *db.Queries, id pgtype.UUID) (State, error) {
	s, err := Load(ctx, q, id)
	if err != nil || s.TurnHash == "" {
		return s, err
	}
	rows, err := q.ListCurrentVoiceRegions(ctx, &db.ListCurrentVoiceRegionsParams{VideoID: id, SourceFingerprint: s.SourceFingerprint, TurnHash: s.TurnHash})
	if err != nil {
		return State{}, err
	}
	reads, err := q.LoadOverlapReadings(ctx, &db.LoadOverlapReadingsParams{VideoID: id, SourceFingerprint: s.SourceFingerprint, TurnHash: s.TurnHash})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return State{}, err
	}
	if len(reads) > 0 {
		var streams []timedVoice
		if err = json.Unmarshal(reads, &streams); err != nil {
			return State{}, err
		}
		for _, r := range streams {
			if len(r.Words) > 0 && (len(r.Labels) == 2 || len(r.Labels) == 3) && r.Anonymous {
				key := "overlap_" + strconv.FormatFloat(r.Start, 'f', -1, 64) + "_" + r.Profile
				s.Anonymous = append(s.Anonymous, analysistimeline.Turn{Start: r.Start, End: r.End, Speaker: key, Separated: r.Words})
			}
		}
	}
	return project(s, rows)
}

type timedVoice struct {
	Anonymous bool                             `json:"anonymous"`
	Profile   string                           `json:"profile"`
	Labels    []string                         `json:"labels"`
	Start     float64                          `json:"start"`
	End       float64                          `json:"end"`
	Score     float64                          `json:"score"`
	Margin    float64                          `json:"margin"`
	Words     []analysistimeline.SeparatedWord `json:"words"`
	person    string
}

func project(s State, rows []*db.ListCurrentVoiceRegionsRow) (State, error) {
	if len(rows) == 0 {
		return s, nil
	}
	groups := map[float64][]timedVoice{}
	votes := map[string]map[string]int{}
	people := map[string]Identity{}
	for _, row := range rows {
		var evidence []timedVoice
		if err := json.Unmarshal(row.Regions, &evidence); err != nil {
			return State{}, err
		}
		key := row.PersonID.String()
		who := Identity{DisplayName: row.Name, PersonID: key, IsAuto: true, MatchScore: 1, MatchMargin: 2}
		if row.CreatorID.Valid {
			who.CreatorID = row.CreatorID.String()
		}
		for _, r := range evidence {
			if len(r.Labels) < 1 || len(r.Labels) > 3 || slices.ContainsFunc(r.Labels, func(l string) bool { return slices.Contains(row.Blocked, l) }) {
				continue
			}
			r.person = key
			groups[r.Start] = append(groups[r.Start], r)
			if len(r.Labels) == 1 {
				label := r.Labels[0]
				if votes[label] == nil {
					votes[label] = map[string]int{}
				}
				votes[label][key]++
			}
			who.MatchScore = min(who.MatchScore, r.Score)
			who.MatchMargin = min(who.MatchMargin, r.Margin)
		}
		people[key] = who
	}
	// An isolated outlier cannot discard a tag. On a repeatedly mixed or
	// contradicted track never propagate a name through unsupported fragments.
	for label, counts := range votes {
		id, known := s.Identities[label]
		if !known {
			continue
		}
		for k, n := range counts {
			if k != id.PersonID && n >= 6 && (id.PersonID != "" || id.IsAuto) && !strings.EqualFold(id.DisplayName, people[k].DisplayName) {
				delete(s.Identities, label)
				break
			}
		}
	}
	type cut struct{ a, b float64 }
	masks := map[string][]cut{}
	var out []analysistimeline.Turn
	keys := map[string]string{}
	for label, id := range s.Identities {
		if id.PersonID != "" && (keys[id.PersonID] == "" || label < keys[id.PersonID]) {
			keys[id.PersonID] = label
		}
	}
	for i, row := range rows {
		k := row.PersonID.String()
		if keys[k] == "" {
			keys[k] = "voice_" + strconv.Itoa(i+1)
		}
	}
	for _, g := range groups {
		first := g[0]
		// If eligibility, a rejection, or a manual edit invalidates one stream,
		// discard the entire group so the remaining stream cannot inherit both.
		if len(g) != len(first.Labels) {
			continue
		}
		if len(g) == 1 {
			l := first.Labels[0]
			if old, ok := s.Identities[l]; ok && (!old.IsAuto || old.PersonID == first.person) {
				continue
			}
			if votes[l][first.person] < 3 {
				continue
			}
		}
		for _, l := range first.Labels {
			masks[l] = append(masks[l], cut{first.Start, first.End})
		}
		for _, r := range g {
			label := keys[r.person]
			if _, ok := s.Identities[label]; !ok {
				who := people[r.person]
				who.Speaker = label
				s.Identities[label] = who
			}
			out = append(out, analysistimeline.Turn{Start: r.Start, End: r.End, Speaker: label, Separated: r.Words})
		}
	}
	for _, rs := range masks {
		sort.Slice(rs, func(i, j int) bool { return rs[i].a < rs[j].a })
	}
	for _, t := range s.Turns {
		rs := masks[t.Speaker]
		j := sort.Search(len(rs), func(i int) bool { return rs[i].b > t.Start })
		for _, r := range rs[j:] {
			if r.a >= t.End {
				break
			}
			if r.a > t.Start {
				left := t
				left.End = r.a
				out = append(out, left)
			}
			t.Start = max(t.Start, r.b)
		}
		if t.End > t.Start {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Start == out[j].Start {
			return out[i].Speaker < out[j].Speaker
		}
		return out[i].Start < out[j].Start
	})
	s.Turns = out
	return s, nil
}
