package filters

import (
	"encoding/json"
	"testing"
)

func TestApplyAddRemoveMoveSetPreset(t *testing.T) {
	stack := []FilterStackEntry{{Type: "brightness", Params: map[string]any{"value": 0.0}}}
	added, err := Apply(stack, Op{Name: "add", Type: "volume", Params: json.RawMessage(`{"gain":"2"}`)})
	if err != nil || len(added) != 2 || added[1].Type != "volume" || added[1].Params["gain"] != "2" {
		t.Fatalf("add: %#v %v", added, err)
	}
	if len(stack) != 1 {
		t.Fatal("add mutated the input stack")
	}

	index := 1
	removed, err := Apply(added, Op{Name: "remove", Index: &index})
	if err != nil || len(removed) != 1 || removed[0].Type != "brightness" {
		t.Fatalf("remove: %#v %v", removed, err)
	}

	two, err := Apply(removed, Op{Name: "add", Type: "contrast", Params: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	moved, err := Apply(two, Op{Name: "move", Index: &zero, Dir: 1})
	if err != nil || moved[0].Type != "contrast" || moved[1].Type != "brightness" {
		t.Fatalf("move: %#v %v", moved, err)
	}

	set, err := Apply(moved, Op{Name: "set", Index: &index, Key: "value", Value: json.RawMessage(`0.4`)})
	if err != nil || set[1].Params["value"] != 0.4 {
		t.Fatalf("set: %#v %v", set, err)
	}
	if moved[1].Params["value"] != 0.0 {
		t.Fatal("set mutated the previous params map")
	}

	preset, err := Apply(set, Op{Name: "preset", Index: &zero, Params: json.RawMessage(`{"value":"1","_preset":"punch"}`)})
	if err != nil || preset[0].Params["_preset"] != "punch" || preset[0].Params["value"] != "1" {
		t.Fatalf("preset: %#v %v", preset, err)
	}
}

func TestApplyRejectsBadOps(t *testing.T) {
	stack := []FilterStackEntry{{Type: "brightness", Params: map[string]any{"value": 1.0}}}
	zero := 0
	cases := []Op{
		{Name: "add", Type: "Bad Type"},
		{Name: "remove", Index: nil},
		{Name: "move", Index: &zero, Dir: 2},
		{Name: "set", Index: &zero, Key: "value;drop", Value: json.RawMessage(`1`)},
		{Name: "set", Index: &zero, Key: "value"},
		{Name: "nope"},
	}
	for _, op := range cases {
		if _, err := Apply(stack, op); err == nil {
			t.Fatalf("expected %q to fail", op.Name)
		}
	}
	if got, err := Apply(stack, Op{}); err != nil || len(got) != 1 {
		t.Fatalf("empty op: %#v %v", got, err)
	}
}
