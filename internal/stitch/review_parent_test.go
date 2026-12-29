package stitch

import (
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestReviewParentAfterDrop(t *testing.T) {
	id := parentTestID(1)
	active := db.EditorialReviewProjectRow{ParentProjectID: id, ParentValid: true}
	dropped := db.EditorialReviewProjectRow{ParentProjectID: id, ParentDropped: true}
	unavailable := db.EditorialReviewProjectRow{ParentProjectID: id}
	for _, tc := range []struct {
		name     string
		parent   db.EditorialReviewProjectRow
		portrait bool
		nested   bool
		status   string
	}{
		{"no parent", db.EditorialReviewProjectRow{}, true, false, ""},
		{"active", active, true, false, ""},
		{"dropped long form, independent Short", dropped, true, false, "warning"},
		{"dropped long form, nested export", dropped, true, true, "failed"},
		{"dropped parent of landscape project", dropped, false, false, "failed"},
		{"missing, inaccessible or otherwise archived", unavailable, true, false, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := ReviewReport{Portrait: tc.portrait, Ready: true}
			d := Document{Segments: []Segment{{Type: "video"}}}
			if tc.nested {
				d.Segments = append(d.Segments, Segment{Type: "stitch"})
			}
			v.verifyParent(&tc.parent, d)
			if v.Ready != (tc.status != "failed") {
				t.Fatalf("unexpected readiness: %+v", v)
			}
			if tc.status == "" {
				if len(v.Checks) != 0 {
					t.Fatal(v.Checks)
				}
			} else if len(v.Checks) != 1 || v.Checks[0].Code != "parent" || v.Checks[0].Status != tc.status {
				t.Fatal(v.Checks)
			}
		})
	}
}
