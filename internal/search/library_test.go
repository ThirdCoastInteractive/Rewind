package search

import (
	"reflect"
	"testing"
)

func TestParseLibrary(t *testing.T) {
	for _, tt := range []struct {
		query, general string
		fields         []FieldClause
	}{
		{`redbar interview`, `redbar interview`, nil},
		{`intranscript:Redbar is watching`, ``, []FieldClause{{"transcript", "Redbar is watching"}}},
		{`intitle:"interview" intranscript:"Redbar is watching"`, ``, []FieldClause{{"title", "interview"}, {"transcript", "Redbar is watching"}}},
		{`comedy intitle:"interview" redbar`, `comedy redbar`, []FieldClause{{"title", "interview"}}},
		{`INURL:https://youtube.com/watch?v=abc incontext:stand up comedy`, ``, []FieldClause{{"url", "https://youtube.com/watch?v=abc"}, {"context", "stand up comedy"}}},
		{`"intranscript:literal text"`, `"intranscript:literal text"`, nil},
		{`intitle:"" intranscript:`, ``, []FieldClause{{"title", ""}, {"transcript", ""}}},
		{`intitle:"unfinished`, ``, []FieldClause{{"title", "unfinished"}}},
		{`intitle:one intitle:two`, ``, []FieldClause{{"title", "one"}, {"title", "two"}}},
		{`unknown:word`, `unknown:word`, nil},
	} {
		t.Run(tt.query, func(t *testing.T) {
			got := ParseLibrary(tt.query)
			if got.General.Raw != tt.general || !reflect.DeepEqual(got.Fields, tt.fields) {
				t.Fatalf("got general=%q fields=%+v", got.General.Raw, got.Fields)
			}
		})
	}
}

func TestLibraryInput(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"Joe—Rogan / interview!", "joe & rogan & interview:*"},
		{"“rock and roll” -live", "(rock <-> and <-> roll) & !(live:*)"},
		{"summer_highlights ...", "summer & highlights:*"},
		{"don’t", "(don <-> t)"},
		{"'|&*", ""},
		{"-only", ""},
	} {
		q := ParseLibrary(tc.input)
		if q.General.TSQuery != tc.want || (q.InputHint() != "") != (tc.want == "") {
			t.Errorf("%q compiled to %q, hint %q", tc.input, q.General.TSQuery, q.InputHint())
		}
	}
	q := ParseLibrary(`intitle: “summer break” live -"inurl:test video"`)
	if len(q.Fields) != 1 || q.Fields[0].Text != "summer break" || q.General.TSQuery != "live & !((inurl <-> test <-> video))" {
		t.Fatalf("quoted field or exclusion lost: %+v", q)
	}
	if ParseLibrary("intranscript:").InputHint() == "" || ParseLibrary("inurl:_%").InputHint() != "" {
		t.Fatal("field validation must preserve literal URL punctuation")
	}
}

func TestLibraryMatchRanges(t *testing.T) {
	contraction := ParseLibrary("don’t").General
	if !contraction.Match("Don't quit") || contraction.Match("Don has tea") {
		t.Fatal("contraction must match adjacent words")
	}
	q := ParseLibrary(`“música live” -review summ`)
	text := "MÚSICA, live! Preview review summer summary"
	var words []string
	for _, r := range q.General.MatchRanges(text) {
		words = append(words, text[r[0]:r[1]])
	}
	if !reflect.DeepEqual(words, []string{"MÚSICA", "live", "summer", "summary"}) {
		t.Fatalf("highlighted %v", words)
	}
}
