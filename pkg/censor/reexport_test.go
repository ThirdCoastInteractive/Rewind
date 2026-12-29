package censor

import "testing"

func TestNeedsReexportReasons(t *testing.T) {
	okRaw := []byte(`{"status":"ok","enabled":true,"words_flagged":1,"spans":[{"kind":"word","word":"fuck","start":1,"end":1.2}]}`)
	cases := []struct {
		name   string
		raw    []byte
		needs  bool
		reason string
	}{
		{name: "missing", raw: nil, needs: true, reason: "unknown"},
		{name: "empty", raw: []byte("  "), needs: true, reason: "unknown"},
		{name: "null", raw: []byte("null"), needs: true, reason: "unknown"},
		{name: "unparsable", raw: []byte("{"), needs: true, reason: "unknown"},
		{name: "disabled", raw: []byte(`{"status":"disabled","enabled":false}`), needs: true, reason: "disabled"},
		{name: "cue_fallback", raw: []byte(`{"status":"cue_fallback","words_flagged":1,"spans":[{"kind":"cue","word":"fuck"}]}`), needs: true, reason: "cue_fallback"},
		{name: "cue count", raw: []byte(`{"status":"ok","words_cue_fallback":1,"spans":[{"kind":"word"}]}`), needs: true, reason: "cue_fallback"},
		{name: "cue span", raw: []byte(`{"status":"ok","spans":[{"kind":"cue","word":"fuck"}]}`), needs: true, reason: "cue_fallback"},
		{name: "skipped", raw: []byte(`{"status":"skipped","words_skipped":1}`), needs: true, reason: "skipped"},
		{name: "partial", raw: []byte(`{"status":"partial"}`), needs: true, reason: "partial"},
		{name: "failed", raw: []byte(`{"status":"failed"}`), needs: true, reason: "failed"},
		{name: "failed words", raw: []byte(`{"status":"ok","failed_words":["fuck"]}`), needs: true, reason: "failed"},
		{name: "gap words", raw: []byte(`{"status":"ok","enabled":true,"words_flagged":1,"words_aligned":1,"fallback_words":["fucking"],"spans":[{"kind":"word"}]}`), needs: true, reason: "incomplete"},
		{name: "short alignment", raw: []byte(`{"status":"ok","enabled":true,"words_flagged":96,"words_aligned":92,"spans":[{"kind":"word"}]}`), needs: true, reason: "incomplete"},
		{name: "stored incomplete", raw: []byte(`{"status":"incomplete","words_flagged":1,"words_aligned":1,"spans":[{"kind":"word"}]}`), needs: true, reason: "incomplete"},
		{name: "failed beats gap", raw: []byte(`{"status":"ok","failed_words":["x"],"fallback_words":["y"]}`), needs: true, reason: "failed"},
		{name: "missing span", raw: []byte(`{"status":"ok","words_flagged":2,"spans":[{"kind":"word"}]}`), needs: true, reason: "missing_span"},
		{name: "enabled missing span", raw: []byte(`{"enabled":true,"words_flagged":1,"spans":[]}`), needs: true, reason: "missing_span"},
		{name: "ok", raw: okRaw, needs: false, reason: ""},
	}
	var reasons []string
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			needs, reason := NeedsReexport(tc.raw)
			if needs != tc.needs || reason != tc.reason {
				t.Fatalf("needs %v reason %q", needs, reason)
			}
		})
		if tc.name == "missing" || tc.name == "disabled" || tc.name == "cue_fallback" {
			reasons = append(reasons, tc.reason)
		}
	}
	if len(reasons) != 3 || reasons[0] == reasons[1] || reasons[0] == reasons[2] || reasons[1] == reasons[2] {
		t.Fatalf("reasons %v", reasons)
	}
}
