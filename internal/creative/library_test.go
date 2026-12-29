package creative

import "testing"

func TestBrandingSearch(t *testing.T) {
	p := Project{ID: "production", Name: "Up Too Late · Station IDs and bumpers", Revision: 4}
	for _, v := range []struct {
		code, name, role string
		duration         int64
	}{
		{"UTL-01", "Cold open", "Intro", 5e6}, {"UTL-02", "Sign-off", "End card", 20e6}, {"UTL-04", "Hook first", "End card", 20e6},
	} {
		i := Item{ID: v.code, Name: v.code + " · " + v.name, Kind: "bumper", Status: "draft", Data: map[string]any{
			"show": "Up Too Late", "family": "Up Too Late", "role": v.role, "duration_us": v.duration, "mime": "audio/wav", "favorite": true, "tags": []string{"Malfunctioning Bumper"}, "vocals": "Yes",
		}}
		a := projectAsset(p, i)
		if a.Matches(BrandingQuery{Query: "utl-02 malfunctioning", Role: "end_card", Vocals: "Yes", Favorite: true, MinUS: 20e6, MaxUS: 20e6}) != (v.code == "UTL-02") {
			t.Fatal(a)
		}
		if !a.Matches(BrandingQuery{Query: "up too late"}) || a.Matches(BrandingQuery{Status: "approved"}) || a.AudioMode != "cue" || a.Render != nil || a.Version != 4 || a.Code != v.code {
			t.Fatal(a)
		}
	}
}
