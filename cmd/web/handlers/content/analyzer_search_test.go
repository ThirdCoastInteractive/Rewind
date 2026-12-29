package content

import (
	"net/url"
	"testing"
)

func TestSearchLayersFromQuery_EmptyValues(t *testing.T) {
	layers, from, to, formats, availability := SearchLayersFromQuery(nil)
	if layers != nil || from != "" || to != "" || formats != nil || availability != nil {
		t.Fatalf("nil query: layers=%v from=%q to=%q formats=%v availability=%v", layers, from, to, formats, availability)
	}
	layers, from, to, formats, availability = SearchLayersFromQuery(url.Values{})
	if len(layers) != 0 || from != "" || to != "" || formats != nil || availability != nil {
		t.Fatalf("empty values: layers=%v from=%q to=%q formats=%v availability=%v", layers, from, to, formats, availability)
	}
	q := url.Values{"scope": {""}, "q": {"  "}, "group": {""}, "format": {""}, "availability": {" "}}
	layers, _, _, formats, availability = SearchLayersFromQuery(q)
	if len(layers) != 0 || formats != nil || availability != nil {
		t.Fatalf("blank fields invented a layer or filter: %+v formats=%v availability=%v", layers, formats, availability)
	}
}

func TestSearchLayersFromQuery_OneLayer(t *testing.T) {
	q := mustAnalyzerQuery(t, "scope=spoken&q=hello&group=0")
	layers, from, to, formats, availability := SearchLayersFromQuery(q)
	if from != "" || to != "" || formats != nil || availability != nil {
		t.Fatalf("unexpected filters: from=%q to=%q formats=%v availability=%v", from, to, formats, availability)
	}
	if len(layers) != 1 {
		t.Fatalf("layers = %d, want 1 (%+v)", len(layers), layers)
	}
	got := layers[0]
	if got.Group != 0 || got.Scope != "spoken" || got.Query != "hello" || got.Exclude {
		t.Fatalf("layer = %+v", got)
	}
}

func TestSearchLayersFromQuery_TwoGroupsORExcludeSecond(t *testing.T) {
	// exclude=1 is the second row's index. Different groups are the OR split.
	q := mustAnalyzerQuery(t, "group=0&scope=spoken&q=hello&group=1&scope=chat&q=world&exclude=1")
	layers, _, _, _, _ := SearchLayersFromQuery(q)
	if len(layers) != 2 {
		t.Fatalf("layers = %d, want 2 (%+v)", len(layers), layers)
	}
	if layers[0].Group == layers[1].Group {
		t.Fatalf("groups should differ so search can OR them: %+v", layers)
	}
	if layers[0].Group != 0 || layers[0].Scope != "spoken" || layers[0].Query != "hello" || layers[0].Exclude {
		t.Fatalf("first layer = %+v", layers[0])
	}
	if layers[1].Group != 1 || layers[1].Scope != "chat" || layers[1].Query != "world" || !layers[1].Exclude {
		t.Fatalf("exclude=1 should mark the second layer: %+v", layers[1])
	}
}

func TestSearchLayersFromQuery_NameIsNotALayer(t *testing.T) {
	for _, raw := range []string{
		"name=TheQuartering",
		"name=hello",
		"name=spoken&uploader=world",
		"name=q%3Dhello",
	} {
		layers, _, _, _, _ := SearchLayersFromQuery(mustAnalyzerQuery(t, raw))
		if len(layers) != 0 {
			t.Fatalf("%s invented layers: %+v", raw, layers)
		}
	}
	layers, _, _, _, _ := SearchLayersFromQuery(mustAnalyzerQuery(t, "name=TheQuartering&scope=title&q=hello&group=0"))
	if len(layers) != 1 || layers[0].Query != "hello" {
		t.Fatalf("name must not add a layer beside the real query: %+v", layers)
	}
}

func TestSearchLayersFromQuery_AddLayerAndFilters(t *testing.T) {
	q := mustAnalyzerQuery(t, "name=TheQuartering&add=1")
	layers, _, _, _, _ := SearchLayersFromQuery(q)
	if len(layers) != 1 || layers[0].Query != "" || layers[0].Scope != "spoken" || layers[0].Group != 0 || layers[0].Exclude {
		t.Fatalf("add=1 with only a name = %+v", layers)
	}

	q = mustAnalyzerQuery(t, "group=2&scope=tags&q=alpha&add=1&from=2020-01-01&to=2020-12-31&format=short&format=nope&format=video&format=video&availability=deleted&availability=public&availability=nope")
	layers, from, to, formats, availability := SearchLayersFromQuery(q)
	if len(layers) != 2 {
		t.Fatalf("layers = %+v", layers)
	}
	if layers[0].Group != 2 || layers[0].Scope != "tags" || layers[0].Query != "alpha" {
		t.Fatalf("kept layer = %+v", layers[0])
	}
	if layers[1].Group != 2 || layers[1].Scope != "spoken" || layers[1].Query != "" || layers[1].Exclude {
		t.Fatalf("added layer = %+v", layers[1])
	}
	if from != "2020-01-01" || to != "2020-12-31" {
		t.Fatalf("dates from=%q to=%q", from, to)
	}
	if stringsJoin(formats) != "short,video" || stringsJoin(availability) != "deleted,public" {
		t.Fatalf("filters formats=%v availability=%v", formats, availability)
	}
}

func TestSearchLayersFromQuery_ExcludeIndexes(t *testing.T) {
	q := mustAnalyzerQuery(t, "group=0&scope=spoken&q=a&group=0&scope=title&q=b&exclude=0&exclude=1")
	layers, _, _, _, _ := SearchLayersFromQuery(q)
	if len(layers) != 2 || !layers[0].Exclude || !layers[1].Exclude {
		t.Fatalf("both indexes should exclude: %+v", layers)
	}
}

func mustAnalyzerQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	q, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func stringsJoin(values []string) string {
	out := ""
	for i, v := range values {
		if i > 0 {
			out += ","
		}
		out += v
	}
	return out
}
