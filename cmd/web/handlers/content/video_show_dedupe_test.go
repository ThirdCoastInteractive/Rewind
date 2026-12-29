package content

import (
	"slices"
	"testing"
)

func TestDedupeShowPicks(t *testing.T) {
	tests := []struct {
		name       string
		picks      []showPick
		selected   string
		suggestion string
		want       []showPick
	}{
		{
			name: "identical names keep the lowest id",
			picks: []showPick{
				{ID: "b", Name: "Kino Casino"},
				{ID: "a", Name: " kino casino "},
			},
			want: []showPick{{ID: "a", Name: " kino casino "}},
		},
		{
			name: "selected id wins over a lower duplicate",
			picks: []showPick{
				{ID: "a", Name: "Show"},
				{ID: "b", Name: " show "},
			},
			selected: "b",
			want:     []showPick{{ID: "b", Name: " show "}},
		},
		{
			name: "suggestion id wins when nothing is selected",
			picks: []showPick{
				{ID: "a", Name: "Show"},
				{ID: "b", Name: "SHOW"},
			},
			suggestion: "b",
			want:       []showPick{{ID: "b", Name: "SHOW"}},
		},
		{
			name: "different names both stay",
			picks: []showPick{
				{ID: "a", Name: "Alpha"},
				{ID: "b", Name: "Beta"},
			},
			want: []showPick{
				{ID: "a", Name: "Alpha"},
				{ID: "b", Name: "Beta"},
			},
		},
		{
			name: "a person is never added",
			picks: []showPick{
				{ID: "a", Name: "Show"},
				{ID: "0", Name: "show", Person: true},
				{ID: "p", Name: "Pat", Person: true},
			},
			selected:   "p",
			suggestion: "0",
			want:       []showPick{{ID: "a", Name: "Show"}},
		},
		{
			name: "a channel is never added",
			picks: []showPick{
				{ID: "show", Name: "Kino Casino", Show: true, ChannelCount: 9},
				{ID: "ch", Name: "Kino Casino", Channel: true, ChannelCount: 1},
				{ID: "solo", Name: "Upload", Channel: true, ChannelCount: 1},
			},
			want: []showPick{{ID: "show", Name: "Kino Casino", Show: true, ChannelCount: 9}},
		},
		{
			name: "roster show beats a lower duplicate id",
			picks: []showPick{
				{ID: "462c5cd0-e8bf-42b4-9af8-a870885d51ae", Name: "Kino Casino", ChannelCount: 1},
				{ID: "77dd420f-36ba-4a80-84d6-3cda5047ffae", Name: "Kino Casino", ChannelCount: 9, Show: true},
			},
			want: []showPick{{ID: "77dd420f-36ba-4a80-84d6-3cda5047ffae", Name: "Kino Casino", ChannelCount: 9, Show: true}},
		},
		{
			name: "blank names do not collapse unrelated rows",
			picks: []showPick{
				{ID: "1", Name: ""},
				{ID: "2", Name: "   "},
				{ID: "7", Name: "Alpha"},
				{ID: "6", Name: " alpha "},
				{ID: "4", Name: "Beta"},
			},
			want: []showPick{
				{ID: "1", Name: ""},
				{ID: "2", Name: "   "},
				{ID: "6", Name: " alpha "},
				{ID: "4", Name: "Beta"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := dedupeShowPicks(tt.picks, tt.selected, tt.suggestion)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("dedupeShowPicks() = %#v, want %#v", got, tt.want)
			}
			for _, pick := range got {
				if pick.Person {
					t.Fatalf("person row added: %#v", pick)
				}
			}
		})
	}
}
