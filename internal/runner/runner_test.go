package runner

import "testing"

func TestNextSpan(t *testing.T) {
	tests := []struct {
		name             string
		covered          [][2]float64
		duration         float64
		start, end, lead float64
		ok               bool
	}{
		{name: "first", duration: 1000, start: 0, end: 300, lead: 0, ok: true},
		{name: "second", covered: [][2]float64{{0, 300}}, duration: 1000, start: 300, end: 600, lead: 15, ok: true},
		{name: "gap at 300", covered: [][2]float64{{600, 900}, {0, 300}}, duration: 1000, start: 300, end: 600, lead: 15, ok: true},
		{name: "covered", covered: [][2]float64{{0, 1000}}, duration: 1000, ok: false},
		{name: "tail within a second", covered: [][2]float64{{0, 999}}, duration: 1000, ok: false},
		{name: "one second bridge", covered: [][2]float64{{0, 300}, {301, 600}}, duration: 1000, start: 600, end: 900, lead: 15, ok: true},
		{name: "remainder", covered: [][2]float64{{0, 900}}, duration: 1000, start: 900, end: 1000, lead: 15, ok: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end, lead, ok := NextSpan(tt.covered, tt.duration)
			if ok != tt.ok || start != tt.start || end != tt.end || lead != tt.lead {
				t.Fatalf("NextSpan() = (%v, %v, %v, %v), want (%v, %v, %v, %v)", start, end, lead, ok, tt.start, tt.end, tt.lead, tt.ok)
			}
		})
	}
}

func TestKeepOwn(t *testing.T) {
	got := KeepOwn([]Cue{
		{Start: 290, End: 298, Text: "lead"},
		{Start: 300, End: 310, Text: "keep"},
		{Start: 600, End: 610, Text: "next"},
	}, 300, 600)
	if len(got) != 1 || got[0].Text != "keep" {
		t.Fatalf("KeepOwn() = %+v, want the in-span cue", got)
	}
	if got := KeepOwn(nil, 0, 300); len(got) != 0 {
		t.Fatalf("nil cues len = %d", len(got))
	}
	if got := KeepOwn([]Cue{}, 0, 300); len(got) != 0 {
		t.Fatalf("empty cues len = %d", len(got))
	}
}

func TestJoin(t *testing.T) {
	got := Join([]string{"  hello ", "", "world  "})
	if got != "hello world" {
		t.Fatalf("Join() = %q", got)
	}
}

func TestNextBatch(t *testing.T) {
	sentences := []Sentence{
		{Start: 0, End: 200, Text: "old"},
		{Start: 200, End: 500, Text: "a"},
		{Start: 500, End: 800, Text: "b"},
		{Start: 800, End: 1100, Text: "c"},
		{Start: 1100, End: 1300, Text: "d"},
	}
	tests := []struct {
		name    string
		covered float64
		want    []string
		end     float64
		ok      bool
	}{
		{name: "cap", covered: 0, want: []string{"old", "a", "b"}, end: 800, ok: true},
		{name: "after covered", covered: 200, want: []string{"a", "b", "c"}, end: 1100, ok: true},
		{name: "done", covered: 1300, ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			batch, end, ok := NextBatch(sentences, tt.covered)
			if ok != tt.ok || end != tt.end || len(batch) != len(tt.want) {
				t.Fatalf("NextBatch() len=%d end=%v ok=%v, want len=%d end=%v ok=%v", len(batch), end, ok, len(tt.want), tt.end, tt.ok)
			}
			for i := range tt.want {
				if batch[i].Text != tt.want[i] {
					t.Fatalf("batch[%d] = %q, want %q", i, batch[i].Text, tt.want[i])
				}
				if batch[i].Start < tt.covered {
					t.Fatalf("batch[%d] starts at %v, covered through %v", i, batch[i].Start, tt.covered)
				}
			}
		})
	}

	short, end, ok := NextBatch([]Sentence{{Start: 0, End: 100, Text: "a"}, {Start: 100, End: 200, Text: "b"}}, 0)
	if !ok || end != 200 || len(short) != 2 {
		t.Fatalf("short transcript = %+v end=%v ok=%v", short, end, ok)
	}
}

func TestDecide(t *testing.T) {
	tests := []struct {
		name string
		in   Decision
		want Loads
	}{
		{
			name: "all three",
			in:   Decision{FreeMB: 23000, SpeakerWavReady: true, TranscriptDone: true, ContextBatchLeft: true},
			want: Loads{LoadWhisper: true, LoadNemotron: true, LoadContext: true},
		},
		{
			name: "context waits",
			in:   Decision{FreeMB: 8000, SpeakerWavReady: true, TranscriptDone: true, ContextBatchLeft: true},
			want: Loads{LoadWhisper: true, LoadNemotron: true, WaitContext: true},
		},
		{
			name: "transcript not done",
			in:   Decision{FreeMB: 23000, SpeakerWavReady: true, ContextBatchLeft: true},
			want: Loads{LoadWhisper: true, LoadNemotron: true},
		},
		{
			name: "whisper loaded",
			in:   Decision{FreeMB: 20480, WhisperLoaded: true, SpeakerWavReady: true, TranscriptDone: true, ContextBatchLeft: true},
			want: Loads{LoadNemotron: true, LoadContext: true},
		},
		{
			name: "wav not ready",
			in:   Decision{FreeMB: 23000, TranscriptDone: true, ContextBatchLeft: true},
			want: Loads{LoadWhisper: true, LoadContext: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Decide(tt.in)
			if got != tt.want {
				t.Fatalf("Decide() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestStep(t *testing.T) {
	tests := []struct {
		name string
		in   Work
		want string
	}{
		{
			name: "whisper first",
			in:   Work{MissingSpan: true, SpeakerWavReady: true, NemotronIdle: true, TranscriptDone: true, ContextBatchLeft: true, ShortLeft: true},
			want: "whisper",
		},
		{
			name: "nemotron",
			in:   Work{SpeakerWavReady: true, NemotronIdle: true, ContextBatchLeft: true},
			want: "nemotron",
		},
		{
			name: "context after transcript",
			in:   Work{TranscriptDone: true, ContextBatchLeft: true},
			want: "context",
		},
		{
			name: "context before transcript",
			in:   Work{ContextBatchLeft: true, ShortLeft: true},
			want: "",
		},
		{
			name: "short is context",
			in:   Work{TranscriptDone: true, ShortLeft: true},
			want: "context",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Step(tt.in); got != tt.want {
				t.Fatalf("Step() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPick(t *testing.T) {
	open := []Video{
		{ID: "a", List: "open", StartedAt: 1},
		{ID: "b", List: "open", StartedAt: 5},
		{ID: "a", List: "sweep", StartedAt: 9},
	}
	got, ok := Pick(open, true)
	if !ok || got.ID != "b" || got.List != "open" {
		t.Fatalf("Pick() = %+v %v, want newer open", got, ok)
	}

	paused := []Video{
		{ID: "a", List: "open", StartedAt: 5, Paused: true},
		{ID: "b", List: "sweep", StartedAt: 9},
	}
	if _, ok := Pick(paused, false); ok {
		t.Fatal("paused open and sweep with sweep off was runnable")
	}
	got, ok = Pick(paused, true)
	if !ok || got.ID != "b" || got.List != "sweep" {
		t.Fatalf("Pick() = %+v %v, want sweep", got, ok)
	}
}

func TestAttempt(t *testing.T) {
	if Attempt(3) != Failed {
		t.Fatalf("Attempt(3) = %q", Attempt(3))
	}
	if Attempt(2) != Running {
		t.Fatalf("Attempt(2) = %q", Attempt(2))
	}
}

func TestMatch(t *testing.T) {
	tests := []struct {
		name   string
		cands  []Candidate
		manual bool
		wantID string
		wantOK bool
	}{
		{
			name: "host over guest",
			cands: []Candidate{
				{PersonID: "guest", Score: 0.99, Margin: 0.40},
				{PersonID: "host", Score: 0.85, Margin: 0.10, Host: true},
			},
			wantID: "host",
			wantOK: true,
		},
		{
			name:   "manual",
			manual: true,
			cands:  []Candidate{{PersonID: "host", Score: 0.99, Margin: 0.40, Host: true}},
		},
		{
			name: "below bars",
			cands: []Candidate{
				{PersonID: "guest", Score: 0.99, Margin: 0.09},
				{PersonID: "host", Score: 0.84, Margin: 0.40, Host: true},
			},
		},
		{
			name: "best guest",
			cands: []Candidate{
				{PersonID: "a", Score: 0.90, Margin: 0.20},
				{PersonID: "b", Score: 0.95, Margin: 0.11},
				{PersonID: "host", Score: 0.99, Margin: 0.09, Host: true},
			},
			wantID: "b",
			wantOK: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, ok := Match(tt.cands, tt.manual)
			if ok != tt.wantOK || id != tt.wantID {
				t.Fatalf("Match() = %q %v, want %q %v", id, ok, tt.wantID, tt.wantOK)
			}
		})
	}
}
