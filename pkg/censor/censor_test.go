package censor

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/captions"
)

// on uses the broader vocabulary exercised by the timing and masking fixtures.
func on() Options {
	o := Options{Enabled: true, Moderate: true, Mode: "silence", Mask: "asterisks", PadMS: 0, ToneHz: 1000}
	o.Normalize()
	return o
}

func TestWholeWordsAndCompounds(t *testing.T) {
	o := on()
	hits := []string{
		"fuck", "shit", "bitch", "asshole", "cunt", "dick", "cock", "pussy", "bastard", "motherfucker",
		"FUCK", "fuuuuck", "f**k", "f#ck", "a$$", "a-hole", "fuckin", "fucking", "fuck's", "fucks",
		"shitty", "pussies", "asses", "jackass", "bullshit", "goddamn", "goddamned", "goddamnit",
		"phuck", "wtf", "cum", "hoe", "cocks",
	}
	for _, w := range hits {
		if got := Find([]captions.Cue{{Start: 0, End: 1, Text: w}}, o); len(got) != 1 {
			t.Fatalf("%q did not match", w)
		}
	}
	miss := []string{
		"class", "assassin", "cocktail", "peacock", "bass", "he'll", "classic", "glasses",
		"compass", "passage", "assume", "document", "shiitake", "Dickens", "hello", "scunthorpe",
		"spicy", "cumin", "circumstance", "shoes", "cracker", "title", "glass", "passenger",
		"assessment", "cockatoo", "bassoon", "classes", "assumption",
	}
	for _, w := range miss {
		if got := Find([]captions.Cue{{Start: 0, End: 1, Text: w}}, o); len(got) != 0 {
			t.Fatalf("%q matched (%v)", w, got)
		}
	}
}

func TestMildIsOffUntilAsked(t *testing.T) {
	o := on()
	for _, w := range []string{"hell", "damn", "crap", "bloody", "suck", "sucks", "damned"} {
		if got := Find([]captions.Cue{{Start: 0, End: 1, Text: w}}, o); len(got) != 0 {
			t.Fatalf("mild %q matched while off", w)
		}
	}
	o.Mild = true
	for _, w := range []string{"hell", "damn", "crap", "bloody", "suck", "sucks", "damned"} {
		if got := Find([]captions.Cue{{Start: 0, End: 1, Text: w}}, o); len(got) != 1 {
			t.Fatalf("mild %q missed while on", w)
		}
	}
	if got := Find([]captions.Cue{{Start: 0, End: 1, Text: "he'll"}}, o); len(got) != 0 {
		t.Fatal("he'll matched hell")
	}
}

func TestExclamationsInCaptions(t *testing.T) {
	o := on()
	for _, word := range []string{"shit!", "sh!t!!", "sh!!t!"} {
		start, end := 2.1, 2.4
		cue := RichCue{Text: "Holy " + word, Start: 1, End: 3}
		if hits := WordHits([]RichCue{cue}, o); len(hits) != 1 {
			t.Fatalf("%q text hits: %+v", word, hits)
		}
		cue.Words = []RichWord{{Text: word, Start: &start, End: &end}}
		if hits := WordHits([]RichCue{cue}, o); len(hits) != 1 || !hits[0].Aligned || hits[0].Start != start || hits[0].End != end {
			t.Fatalf("%q timed hits: %+v", word, hits)
		}
	}
	text := "¡Sí! Sh!t!! Fuck!? Class!"
	if masked := MaskText(text, o); masked != "¡Sí! ****!! ****!? Class!" {
		t.Fatalf("masked subtitles: %q", masked)
	}
	if _, changed := CanonicalAlignmentToken("Fuck!", o); changed {
		t.Fatal("ordinary punctuation classified as an obfuscated spelling")
	}
	o.Allow = "shit"
	if masked := MaskText("sh!t!!", o); masked != "sh!t!!" {
		t.Fatalf("allow-listed token changed to %q", masked)
	}
}

func TestSlursMatchAndLookalikesDoNot(t *testing.T) {
	o := on()
	for _, w := range slurList {
		if got := Find([]captions.Cue{{Start: 0, End: 1, Text: w}}, o); len(got) != 1 {
			t.Fatalf("listed word %q missed", w)
		}
	}
	for _, w := range []string{"spicy", "cracker", "raccoon", "japan", "egypt"} {
		if got := Find([]captions.Cue{{Start: 0, End: 1, Text: w}}, o); len(got) != 0 {
			t.Fatalf("%q matched", w)
		}
	}
}

func TestAllowOverridesAndExtraIsWholeToken(t *testing.T) {
	o := on()
	o.Allow = "Dick"
	o.Extra = "phil, a, yo"
	text := "dick said phil hello"
	got := MaskText(text, o)
	if got != "dick said **** hello" {
		t.Fatalf("mask %q", got)
	}
	if MaskText("a yo", o) != "a **" {
		t.Fatalf("short extra: %q", MaskText("a yo", o))
	}
}

func TestMaskStyles(t *testing.T) {
	o := on()
	if got := MaskText("what the fuck", o); got != "what the ****" {
		t.Fatalf("asterisks %q", got)
	}
	o.Mask = "bleep"
	if got := MaskText("what the fuck", o); got != "what the [bleep]" {
		t.Fatalf("bleep %q", got)
	}
	if got := MaskText("classic cocktail", o); got != "classic cocktail" {
		t.Fatalf("clean %q", got)
	}
	if got := MaskText("fuck", o); got == "" {
		t.Fatal("empty mask")
	}
	off := Options{}
	if MaskText("fuck", off) != "fuck" {
		t.Fatal("disabled mask changed text")
	}
}

func TestPhraseTimingAndWindow(t *testing.T) {
	o := on()
	got := Find([]captions.Cue{{Start: 10, End: 13, Text: "aa fuck bb"}}, o)
	if len(got) != 1 {
		t.Fatalf("spans %#v", got)
	}
	if math.Abs(got[0].Start-10.9) > 0.02 || math.Abs(got[0].End-12.1) > 0.02 {
		t.Fatalf("timing %#v", got[0])
	}
	one := Find([]captions.Cue{{Start: 5, End: 6, Text: "fuck"}}, o)
	if len(one) != 1 || math.Abs(one[0].Start-5) > 0.001 || math.Abs(one[0].End-6) > 0.001 {
		t.Fatalf("single %#v", one)
	}
	zero := Find([]captions.Cue{{Start: 10, End: 10, Text: "fuck"}}, o)
	if len(zero) != 1 || zero[0].End-zero[0].Start < 0.1 {
		t.Fatalf("zero %#v", zero)
	}
	local := Window(one, 4, 3)
	if len(local) != 1 || math.Abs(local[0].Start-1) > 0.001 || math.Abs(local[0].End-2) > 0.001 {
		t.Fatalf("window %#v", local)
	}
	if Window(one, 100, 1) != nil {
		t.Fatal("outside window")
	}
}

func TestMergeAndAudioCap(t *testing.T) {
	o := on()
	o.PadMS = 0
	got := Find([]captions.Cue{
		{Start: 1.00, End: 1.10, Text: "fuck"},
		{Start: 1.12, End: 1.20, Text: "shit"},
	}, o)
	if len(got) != 1 || got[0].End < 1.2 {
		t.Fatalf("merge %#v", got)
	}
	far := make([]Span, 241)
	for i := range far {
		far[i] = Span{Start: float64(i) * 10, End: float64(i)*10 + 0.2, Word: "x"}
	}
	audio := ForAudio(far)
	if len(audio) != len(far) {
		t.Fatalf("distant spans merged: %d", len(audio))
	}
}

func TestVariantTag(t *testing.T) {
	if (Options{}).Tag() != "" {
		t.Fatal("disabled tag")
	}
	o := on()
	tag := o.Tag()
	if len(tag) != 10 || !strings.HasPrefix(tag, "~c") {
		t.Fatalf("tag %q", tag)
	}
	again := o
	again.Normalize()
	if again.Tag() != tag {
		t.Fatal("tag unstable")
	}
	tone := o
	tone.Mode = "tone"
	if tone.Tag() == tag {
		t.Fatal("mode did not change tag")
	}
	if VariantName("full", Options{}) != "full" {
		t.Fatal("disabled variant")
	}
	if got := VariantName("full", o); got != "full"+tag {
		t.Fatalf("variant %q", got)
	}
	id := "crop:11111111-2222-3333-4444-555555555555"
	if BaseVariant(id) != id {
		t.Fatalf("crop id stripped: %q", BaseVariant(id))
	}
	if BaseVariant("full"+tag) != "full" {
		t.Fatal("full tag")
	}
	if BaseVariant("crop:abc"+tag) != "crop:abc" {
		t.Fatal("crop tag")
	}
}

func TestLoadCuesSkipsPhraseCollapse(t *testing.T) {
	raw := []byte(`[{"start":1.5,"end":1.8,"text":"fuck"},{"start":2,"end":3,"text":"hello there"}]`)
	cues, err := LoadCues(raw)
	if err != nil || len(cues) != 2 || cues[0].Text != "fuck" || cues[0].End-cues[0].Start > 0.4 {
		t.Fatalf("cues %#v %v", cues, err)
	}
	if _, err := LoadCues([]byte(`{"cues":[{"start":1,"end":2,"text":"shit"}]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestPadOutOfRangeNormalizesTo50AndZeroStays(t *testing.T) {
	var zero Options
	zero.Normalize()
	if zero.PadMS != 0 {
		t.Fatalf("zero pad %v", zero.PadMS)
	}
	explicit := Options{PadMS: 0}
	explicit.Normalize()
	if explicit.PadMS != 0 {
		t.Fatalf("explicit zero became %v", explicit.PadMS)
	}
	for _, raw := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1, 501} {
		o := Options{PadMS: raw}
		o.Normalize()
		if o.PadMS != 50 {
			t.Fatalf("%v became %v", raw, o.PadMS)
		}
	}
	kept := Options{PadMS: 500}
	kept.Normalize()
	if kept.PadMS != 500 {
		t.Fatalf("500 became %v", kept.PadMS)
	}
	if err := on().Valid(); err != nil {
		t.Fatal(err)
	}
	bad := on()
	bad.Mode = "nope"
	if err := bad.Valid(); err == nil {
		t.Fatal("accepted mode nope")
	}
	if err := (Options{Enabled: false, Mode: "nope"}).Valid(); err != nil {
		t.Fatal(err)
	}
}

func TestFromRuntimePadOutOfRangeIs50(t *testing.T) {
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Defaults())
	if got := FromRuntime(ctx); got.Enabled || got.PadMS != 50 {
		t.Fatalf("defaults %#v", got)
	}
	snap := runtimecfg.Defaults()
	snap["censor.enabled"] = true
	snap["censor.fallback"] = "skip"
	snap["censor.pad_ms"] = 9000
	got := FromRuntime(runtimecfg.WithSnapshot(context.Background(), snap))
	if !got.Enabled || got.PadMS != 50 || got.Mode != "silence" {
		t.Fatalf("%#v", got)
	}
	snap["censor.pad_ms"] = 0
	got = FromRuntime(runtimecfg.WithSnapshot(context.Background(), snap))
	if got.PadMS != 0 {
		t.Fatalf("explicit zero %v", got.PadMS)
	}
}

func TestCensorGoDropsFallbackIdentifier(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "censor.go"))
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`(?i)\bfallback\b`).Match(raw) {
		t.Fatal("censor.go still names fallback")
	}
}

func TestResolveKeepsDisabledDefaultEmpty(t *testing.T) {
	if got := Resolve(nil, Options{}); got.Enabled || got.Tag() != "" {
		t.Fatalf("%#v", got)
	}
	fb := on()
	got := Resolve(nil, fb)
	if !got.Enabled || got.Tag() == "" {
		t.Fatal("enabled default dropped")
	}
	off := Options{Enabled: false, Mode: "tone"}
	if Resolve(&off, fb).Enabled {
		t.Fatal("explicit off lost")
	}
}

func TestCanonicalAlignmentTokenForObfuscatedBlockedToken(t *testing.T) {
	opts := Options{Enabled: true, Moderate: true, Mode: "tone", Mask: "asterisks"}
	if got, ok := CanonicalAlignmentToken("f*ck", opts); !ok || got != "fuck" {
		t.Fatalf("canonical token = %q, %v; want fuck, true", got, ok)
	}
	if got, ok := CanonicalAlignmentToken("f*ck", Options{}); ok || got != "f*ck" {
		t.Fatalf("disabled canonicalization = %q, %v", got, ok)
	}
	allowed := opts
	allowed.Allow = "fuck"
	if got, ok := CanonicalAlignmentToken("f*ck", allowed); ok || got != "f*ck" {
		t.Fatalf("allowlisted token canonicalized = %q, %v", got, ok)
	}
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"f**k", "fuck"},
		{"f*cking", "fucking"},
		{"f*cked", "fucked"},
		{"f*cker", "fucker"},
		{"a**hole", "asshole"},
		{"sh!t", "shit"},
		{"b!tch", "bitch"},
		{"@sshole", "asshole"},
		{"$hit", "shit"},
		{"sh1t", "shit"},
		{"mother-fucker", "motherfucker"},
		{"bull-shit", "bullshit"},
		{"f-u-c-k", "fuck"},
	} {
		if got, ok := CanonicalAlignmentToken(tc.raw, opts); !ok || got != tc.want {
			t.Errorf("CanonicalAlignmentToken(%q) = %q, %v; want %q, true", tc.raw, got, ok, tc.want)
		}
	}
	if got, ok := CanonicalAlignmentToken("big-ass", opts); ok || got != "big-ass" {
		t.Fatalf("non-compound blocked token canonicalized = %q, %v", got, ok)
	}
}

func TestFindUsesStoredWordTimingsWhenAvailable(t *testing.T) {
	o := on()
	o.PadMS = 0
	cue := captions.Cue{
		Start: 10,
		End:   15,
		Text:  "we waited then fuck yeah",
		Words: []captions.Word{
			{Text: "we", Start: 10.1, End: 10.3},
			{Text: "waited", Start: 10.4, End: 10.9},
			{Text: "then", Start: 13.8, End: 14.0},
			{Text: "fuck", Start: 14.2, End: 14.5},
			{Text: "yeah", Start: 14.6, End: 14.9},
		},
	}
	spans := Find([]captions.Cue{cue}, o)
	if len(spans) != 1 || spans[0].Kind != "word" || spans[0].Start != 14.2 || spans[0].End != 14.5 {
		t.Fatalf("Find ignored stored word times: %#v", spans)
	}
}
