package modelruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"time"
	_ "time/tzdata"
)

type Preferences struct {
	Quality        string   `json:"quality"`
	Schedule       string   `json:"schedule"`
	Priority       string   `json:"priority"`
	ReserveMB      int      `json:"reserve_mb"`
	Bandwidth      int      `json:"bandwidth_mbps"`
	Context        int      `json:"context"`
	Tasks          []string `json:"tasks"`
	AllowAlternate bool     `json:"allow_alternate"`
	NumGPU         int      `json:"num_gpu"`
	CacheType      string   `json:"cache_type"`
	CPUMoE         int      `json:"cpu_moe"`
	FlashAttn      string   `json:"flash_attn"`
	Start          int      `json:"overnight_start"`
	End            int      `json:"overnight_end"`
	Timezone       string   `json:"timezone"`
}

var RoleSettings = map[string]string{"assistant": "agent.model", "context": "ml.context_model", "judgment": "clip_judgment.model", "writing": "agent.writing_model", "thumbnail": "agent.thumbnail_model", "review": "agent.review_model", "discovery": "agent.discovery_model", "transcription": "whisper.model", "audio": "audio_events.model", "vision": "vision.clip_model", "speakers": "diarize.model"}

func DecodePreferences(b []byte) Preferences {
	p := Preferences{Quality: "balanced", Schedule: "always", Priority: "balanced", ReserveMB: 4096, Context: 16384, Tasks: []string{"assistant", "transcription", "context"}, AllowAlternate: true, NumGPU: -1, CacheType: "f16", FlashAttn: "auto", Start: 0, End: 7, Timezone: "UTC"}
	if v := runtimecfg.Int(context.Background(), "agent.context_tokens"); v >= 4096 {
		p.Context = v
	}
	if v := runtimecfg.Int(context.Background(), "gpu.reserve_mb"); v >= 0 {
		p.ReserveMB = v
	}
	_ = json.Unmarshal(b, &p)
	return p
}
func WorkspacePreferences(ctx context.Context, dbc *db.DatabaseConnection) Preferences {
	if dbc != nil {
		if s, err := dbc.Queries(ctx).ModelWorkspaceState(ctx); err == nil {
			return DecodePreferences(s.Settings)
		}
	}
	return DecodePreferences(nil)
}
func (p *Preferences) Apply(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(p); err != nil {
		return err
	}
	one := func(v string, choices ...string) bool { return slices.Contains(choices, v) }
	if !one(p.Quality, "balanced", "quality", "responsive", "minimal", "manual", "fast") || !one(p.Schedule, "always", "idle", "manual", "overnight") || !one(p.Priority, "balanced", "streaming", "editing", "background", "custom") || !one(p.CacheType, "f16", "q8_0", "q4_0") || !one(p.FlashAttn, "auto", "on", "off") {
		return errors.New("choose a supported processing preset and cache format")
	}
	if p.ReserveMB < 0 || p.ReserveMB > 65536 || p.Context < 4096 || p.Context > 131072 || p.NumGPU < -1 || p.NumGPU > 256 || p.CPUMoE < 0 || p.CPUMoE > 256 || p.Bandwidth < 0 || p.Bandwidth > 10000 || p.Start < 0 || p.Start > 23 || p.End < 0 || p.End > 23 || p.Schedule == "overnight" && p.Start == p.End {
		return errors.New("processing value outside allowed range")
	}
	if p.CacheType != "f16" && p.FlashAttn == "off" {
		return errors.New("quantized cache requires flash attention")
	}
	if _, err := time.LoadLocation(p.Timezone); err != nil || p.Timezone == "" || p.Timezone == "Local" {
		return errors.New("use an IANA time zone")
	}
	for _, k := range p.Tasks {
		if RoleSettings[k] == "" {
			return errors.New("unknown processing task")
		}
	}
	return nil
}
func WaitingReason(now time.Time, s *db.ModelWorkspaceStateRow, p Preferences) string {
	if p.Schedule == "manual" {
		return "Automatic processing is paused. Requested jobs can still run."
	}
	if p.Schedule == "overnight" {
		z, e := time.LoadLocation(p.Timezone)
		if e != nil {
			return "Check the overnight time zone."
		}
		h := now.In(z).Hour()
		if p.Start < p.End && (h < p.Start || h >= p.End) || p.Start > p.End && h >= p.End && h < p.Start {
			return "Waiting for the overnight window in " + p.Timezone + "."
		}
	}
	if (p.Schedule == "idle" || p.Priority == "streaming") && s.Recording {
		return "Waiting for recording to finish."
	}
	if (p.Schedule == "idle" || p.Priority == "editing") && (s.Editing || s.Encoding != nil && *s.Encoding) {
		return "Waiting for editing and exports to finish."
	}
	return ""
}
func BackgroundWait(ctx context.Context, q *db.Queries) string {
	s, e := q.ModelWorkspaceState(ctx)
	if e != nil || s.Revision == 0 {
		return ""
	}
	return WaitingReason(time.Now(), s, DecodePreferences(s.Settings))
}
