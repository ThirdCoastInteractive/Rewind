package speakeridentity

import (
	"encoding/json"
	"github.com/jackc/pgx/v5/pgtype"
	"testing"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
)

func TestTemporalDisagreementAndLaterManualEdit(t *testing.T) {
	id := pgtype.UUID{Valid: true}
	id.Bytes[0] = 1
	var rs []timedVoice
	for i := 0; i < 6; i++ {
		rs = append(rs, timedVoice{Start: float64(i * 4), End: float64(i*4 + 3), Labels: []string{"host"}, Score: .92, Margin: .14})
	}
	raw, _ := json.Marshal(rs)
	row := &db.ListCurrentVoiceRegionsRow{PersonID: id, Name: "Second", Regions: raw}
	for _, blocked := range []bool{false, true} {
		s := State{Identities: map[string]Identity{"host": {DisplayName: "First", PersonID: "other"}}, Turns: []analysistimeline.Turn{{Start: 0, End: 30, Speaker: "host"}}}
		if blocked {
			row.Blocked = []string{"host"}
		}
		got, err := project(s, []*db.ListCurrentVoiceRegionsRow{row})
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			if len(got.Turns) != 1 || got.Label("host").DisplayName != "First" {
				t.Fatal("later edit lost")
			}
		} else if len(got.Turns) != 12 || got.Label(got.Turns[0].Speaker).DisplayName != "Second" || got.Label("host").PersonID != "" {
			t.Fatal("conflicting tag leaked into uncertain gaps")
		}
	}
}
func TestInvalidatedPairCannotImpersonateBoth(t *testing.T) {
	raw := []byte(`[{"labels":["x","y"],"start":1,"end":4,"score":0.91,"words":[{"at":2,"text":"go"}]}]`)
	s := State{Identities: map[string]Identity{}, Turns: []analysistimeline.Turn{{Start: 0, End: 5, Speaker: "x"}, {Start: 1, End: 4, Speaker: "y"}}}
	got, err := project(s, []*db.ListCurrentVoiceRegionsRow{{PersonID: pgtype.UUID{Valid: true}, Name: "A", Regions: raw}})
	if err != nil || len(got.Turns) != 2 || len(got.Identities) != 0 {
		t.Fatal("orphaned separated voice used")
	}
}
