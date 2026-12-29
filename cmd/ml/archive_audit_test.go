package main

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestArchiveAuditDetectsIncompleteWhisperPass(t *testing.T) {
	tr := &db.VideoTranscript{Source: "whisper", Text: "spoken", Cues: []byte(`[{"start":0,"end":3600,"text":"spoken","words":[{"text":"spoken","start":2,"end":3}]}]`)}
	for _, tc := range []struct{ coverage, want string }{
		{"[[0,3600]]", "3600.000"},
		{"[[0,2580],[2700,4358]]", "2580.000"},
		{"[[0,4358]]", ""},
		{"[[0,4357.5]]", ""},
		{"malformed", ""},
		{"", "3600.000"},
	} {
		tr.Coverage = []byte(tc.coverage)
		p, k := archiveCaptionRepair(tr, 4358)
		if tc.want == "" {
			if p != "" || k != "" {
				t.Errorf("%s scheduled %s %s", tc.coverage, p, k)
			}
		} else if p == "" || p == transcription.ReplacePromptVersion || k != auditGap+"4358:"+tc.want {
			t.Errorf("%s got %q %q", tc.coverage, p, k)
		}
	}
}

func TestArchiveAuditOnlyReplacesCollapsedImports(t *testing.T) {
	const sliver = `[{"start":3,"end":7,"text":"test"},{"start":501,"end":502,"text":"second"}]`
	for _, tc := range []struct {
		source, cues string
		replace      bool
	}{
		{"yt_manual", sliver, true},
		{"yt_auto", `[{"start":0,"end":10000,"text":"test"}]`, true},
		{"upload", sliver, false},
		{"unknown", sliver, false},
		{"yt_manual", `[{"start":0,"end":10000,"text":"test","edited":true}]`, false},
		{"yt_manual", `[{"start":0,"end":10000,"text":"test","words":[{"text":"test"}]}]`, false},
		{"yt_manual", `[{"start":0,"end":10000,"text":"[no audio]"}]`, false},
		{"yt_auto", `[{"start":0,"end":3,"text":"a"},{"start":5,"end":7,"text":"b"},{"start":8,"end":9,"text":"c"}]`, false},
	} {
		tr := &db.VideoTranscript{Source: tc.source, Cues: []byte(tc.cues), UpdatedAt: pgtype.Timestamptz{Valid: true, Time: time.Unix(12, 0)}}
		p, k := archiveCaptionRepair(tr, 18000)
		if (p == transcription.ReplacePromptVersion && strings.HasPrefix(k, auditTrack)) != tc.replace {
			t.Errorf("%s %s got %q %q", tc.source, tc.cues, p, k)
		}
		if _, k := archiveCaptionRepair(tr, 120); k != "" {
			t.Errorf("short recording would be overwritten")
		}
	}
}

func TestArchiveAuditLeavesStoppedJobsAlone(t *testing.T) {
	for _, status := range []string{"paused", "cancelled", "processing", "queued", "retry_wait", "waiting_assets", "waiting_model"} {
		jobs := []*db.MlJob{{Kind: plugin.KindTranscribe, Status: status}}
		if !auditBlocked(jobs, plugin.KindTranscribe) || auditBlocked(jobs, plugin.KindContext) {
			t.Error(status)
		}
	}
	if auditBlocked([]*db.MlJob{{Kind: plugin.KindTranscribe, Status: "succeeded"}}, plugin.KindTranscribe) {
		t.Fatal("historical success blocked a real gap")
	}
}

func TestArchiveAuditStaleContextAfterTail(t *testing.T) {
	stamp := func(n int64) pgtype.Timestamptz { return pgtype.Timestamptz{Valid: true, Time: time.Unix(n, 0)} }
	end := 4358.
	jobs := []*db.MlJob{{Kind: plugin.KindTranscribe, Status: "succeeded", RangeEnd: &end, UpdatedAt: stamp(2)}}
	sets := []*db.ContextWindowSet{{Status: "succeeded", UpdatedAt: stamp(1)}}
	if !archiveContextStale(jobs, sets) {
		t.Fatal("stretched pre-repair windows masked the new transcript")
	}
	jobs[0].RepairTranscript = true
	if archiveContextStale(jobs, sets) {
		t.Fatal("passage repair has its own handoff")
	}
	jobs[0].RepairTranscript = false
	sets[0].UpdatedAt = stamp(3)
	if archiveContextStale(jobs, sets) {
		t.Fatal("repeated repair after fresh publication")
	}
}
